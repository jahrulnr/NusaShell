package appplugin

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Account states an account view reports: the password is the last piece a
// pending account waits for, and a stored password over incomplete settings
// is a draft that still needs setup — the shape a migrated 1.0.0 install
// lands in when its old config was only partially filled.
const (
	AccountNeedsPassword = "needs_password"
	AccountNeedsSetup    = "needs_setup"
	AccountReady         = "ready"
)

// AccountView is one account of an account-scoped plugin. RuntimeName is
// the MCP server name the account projects to — assigned whenever the
// account is ready, enabled or not.
type AccountView struct {
	ID          string       `json:"id"`
	State       string       `json:"state"`
	RuntimeName string       `json:"runtimeName,omitempty"`
	Config      []ConfigView `json:"config"`
}

// AccountPage is one page of accounts plus the offset of the next one.
type AccountPage struct {
	Data       []AccountView `json:"data"`
	NextOffset *int          `json:"nextOffset,omitempty"`
}

// AccountInput is the account write body. Set carries declared
// non-sensitive keys only — the password travels on its own field so it
// can stay out of every config path. A nil Password keeps the stored one
// on edit; an empty one is rejected.
type AccountInput struct {
	ID       string            `json:"id,omitempty"`
	Set      map[string]string `json:"set"`
	Password *string           `json:"password,omitempty"`
}

// accountScoped reports whether the plugin's honoured nusashell block
// opted into named accounts. The marker is read only through App(), so a
// non-builtin package can never claim it.
func accountScoped(p *aggregate.Plugin) bool {
	app := p.App()
	return app != nil && app.AccountScoped
}

// accountTarget resolves the plugin an account call targets and refuses
// plugins that do not take accounts.
func (a *App) accountTarget(ctx context.Context, id valueobject.PluginID) (*aggregate.Plugin, *valueobject.PluginApp, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	app := p.App()
	if app == nil || !app.AccountScoped {
		return nil, nil, apperror.New(400, "plugin "+id.String()+" does not take accounts", nil)
	}
	return p, app, nil
}

// accountRuntimeName is the MCP server name one account projects to. The
// account id is already a validated slug, so the result is stable and
// filesystem- and env-safe.
func accountRuntimeName(p *aggregate.Plugin, alias string) string {
	return sanitizeMCPName(p.ID().Name() + "_" + alias)
}

// ListAccounts pages an account-scoped plugin's accounts. limit and offset
// are validated here; a limit of 0 answers every row for internal callers —
// the HTTP route never passes it.
func (a *App) ListAccounts(ctx context.Context, id valueobject.PluginID, query string, limit, offset int) (AccountPage, error) {
	if a.accounts == nil {
		return AccountPage{}, apperror.New(500, "plugin account store is unavailable", nil)
	}
	if limit < 0 || offset < 0 {
		return AccountPage{}, apperror.New(400, "limit and offset must not be negative", nil)
	}
	p, _, err := a.accountTarget(ctx, id)
	if err != nil {
		return AccountPage{}, err
	}
	fetch := limit
	if fetch > 0 {
		fetch++
	}
	rows, err := a.accounts.ListAccounts(ctx, id, query, fetch, offset)
	if err != nil {
		return AccountPage{}, err
	}
	page := AccountPage{Data: []AccountView{}}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
		next := offset + limit
		page.NextOffset = &next
	}
	for _, account := range rows {
		view, err := a.accountView(ctx, p, account)
		if err != nil {
			return AccountPage{}, err
		}
		page.Data = append(page.Data, view)
	}
	return page, nil
}

// accountView resolves whether the account's vault key opens, then projects
// the row. Read paths use it; writes already know readiness and call
// projectAccount directly so the vault is never re-read after commit.
func (a *App) accountView(ctx context.Context, p *aggregate.Plugin, account valueobject.PluginAccount) (AccountView, error) {
	passwordSet := false
	if account.PasswordRef != "" && a.secrets != nil {
		value, err := a.secrets.Get(ctx, account.PasswordRef)
		switch {
		case err == nil && value != "":
			passwordSet = true
		case err == nil:
			// An empty stored value reads as no password.
		case apperror.As(err).StatusCode() == 404:
			// A dangling reference is needs_password, not an error.
		default:
			return AccountView{}, err
		}
	}
	return projectAccount(p, account, passwordSet), nil
}

// projectAccount builds the view from stored state and whether the vault
// holds a usable password. A password over incomplete settings is
// needs_setup — stored, but not launchable; only a complete set with a
// password is ready. The missing-config calc only needs the password's
// presence, so it sees an inert marker — never the value.
func projectAccount(p *aggregate.Plugin, account valueobject.PluginAccount, passwordSet bool) AccountView {
	view := AccountView{ID: account.ID, State: AccountNeedsPassword, Config: []ConfigView{}}
	manifest := p.Manifest()
	checkValues := effectiveConfig(manifest, account.Config)
	if passwordSet {
		checkValues["password"] = "set"
		if len(missingAccountSettings(p, checkValues)) > 0 {
			view.State = AccountNeedsSetup
		} else {
			view.State = AccountReady
			view.RuntimeName = accountRuntimeName(p, account.ID)
		}
	}
	missing := map[string]bool{}
	for _, key := range p.MissingConfig(checkValues) {
		missing[key] = true
	}
	for _, entry := range manifest.Components.UserConfig {
		row := ConfigView{Key: entry.Key, Title: entry.Title, Description: entry.Description, Type: entry.NormalizedType(), Sensitive: entry.Sensitive, Required: entry.Required}
		if entry.Sensitive {
			// The vault holds only the password; any other sensitive key
			// can never be set on an account.
			row.Set = passwordSet && entry.Key == "password"
		} else {
			row.Default = entry.Default
			if value, ok := account.Config[entry.Key]; ok {
				row.Set = true
				row.Value = value
			}
		}
		row.Missing = missing[row.Key]
		view.Config = append(view.Config, row)
	}
	return view
}

// SaveAccount creates or edits one account. The merge, presets, required
// settings, connectivity check, vault stage, and row commit all run under
// accountsMu so two writes cannot interleave; the runtime reload runs after
// the lock is released.
func (a *App) SaveAccount(ctx context.Context, id valueobject.PluginID, alias string, input AccountInput, create bool) (AccountView, error) {
	if a.accounts == nil {
		return AccountView{}, apperror.New(500, "plugin account store is unavailable", nil)
	}
	if err := valueobject.ValidatePluginAccountID(alias); err != nil {
		return AccountView{}, apperror.New(400, err.Error(), err)
	}
	p, app, err := a.accountTarget(ctx, id)
	if err != nil {
		return AccountView{}, err
	}
	manifest := p.Manifest()
	declared := map[string]valueobject.PluginUserConfig{}
	for _, entry := range manifest.Components.UserConfig {
		declared[entry.Key] = entry
	}
	if input.Password != nil && *input.Password == "" {
		return AccountView{}, apperror.New(400, "password must not be empty — omit it to keep the stored one", nil)
	}
	for key := range input.Set {
		entry, ok := declared[key]
		if !ok {
			return AccountView{}, apperror.New(400, "unknown plugin config key "+key, nil)
		}
		if entry.Sensitive {
			return AccountView{}, apperror.New(400, key+" is write-only — send it as the password field, not in set", nil)
		}
	}

	var view AccountView
	var reload bool
	err = func() error {
		a.accountsMu.Lock()
		defer a.accountsMu.Unlock()

		var existing valueobject.PluginAccount
		if create {
			if _, err := a.accounts.GetAccount(ctx, id, alias); err == nil {
				return apperror.New(409, "plugin account "+alias+" already exists", nil)
			} else if apperror.As(err).StatusCode() != 404 {
				return err
			}
		} else {
			var err error
			existing, err = a.accounts.GetAccount(ctx, id, alias)
			if err != nil {
				return err
			}
		}

		merged := valueobject.PluginConfigValues{}
		maps.Copy(merged, existing.Config)
		maps.Copy(merged, input.Set)
		if err := deriveAccountPresets(merged, app.Presets); err != nil {
			return err
		}
		effective := effectiveConfig(manifest, merged)
		if missing := missingAccountSettings(p, effective); len(missing) > 0 {
			return apperror.New(400, "set "+strings.Join(missing, ", ")+" first", nil)
		}
		if err := manifest.CheckConfig(merged); err != nil {
			return apperror.New(400, err.Error(), err)
		}

		// The stored password — when one exists and opens — is the baseline
		// an edit without a new password keeps.
		hadRef := existing.PasswordRef
		var oldPassword string
		oldReady := false
		if hadRef != "" {
			if a.secrets == nil {
				return apperror.New(500, "plugin secret store is unavailable", nil)
			}
			value, err := a.secrets.Get(ctx, hadRef)
			switch {
			case err == nil && value != "":
				oldPassword, oldReady = value, true
			case err == nil:
			case apperror.As(err).StatusCode() == 404:
			default:
				return err
			}
		}

		newPassword := input.Password
		password := oldPassword
		if newPassword != nil {
			password = *newPassword
		}
		// Re-sending the stored password is no change: keep the old key and
		// skip the re-check a rotation would force.
		if newPassword != nil && oldReady && *newPassword == oldPassword {
			newPassword = nil
		}

		// The check runs only when the account becomes ready or a check
		// input actually changed; pending metadata edits never probe.
		checkNeeded := false
		if password != "" {
			if !oldReady {
				checkNeeded = true
			} else {
				oldValues := valueobject.PluginConfigValues{}
				maps.Copy(oldValues, existing.Config)
				oldValues["password"] = oldPassword
				newValues := valueobject.PluginConfigValues{}
				maps.Copy(newValues, merged)
				newValues["password"] = password
				checkNeeded = checkInputsChanged(app, manifest, oldValues, newValues)
			}
		}
		if checkNeeded {
			checkValues := valueobject.PluginConfigValues{}
			maps.Copy(checkValues, merged)
			checkValues["password"] = password
			failure, err := a.runPluginCheck(ctx, p, effectiveConfig(manifest, checkValues))
			if err != nil {
				return err
			}
			if failure != nil {
				return apperror.NewCodedExtra(422, "plugin_check_failed", failure.Text,
					map[string]any{"output": failure.Output}, nil)
			}
		}

		// The vault write lands only after the check passed; the row commit
		// is the point of no return, so a failed commit discards the staged
		// key rather than stranding it.
		var stagedKey string
		if newPassword != nil {
			if a.secrets == nil {
				return apperror.New(500, "plugin secret store is unavailable", nil)
			}
			nonce := make([]byte, 16)
			if _, err := rand.Read(nonce); err != nil {
				return err
			}
			stagedKey = drepo.PluginSecretKey(id, "accounts/"+alias+"/"+hex.EncodeToString(nonce))
			if err := a.secrets.Set(ctx, stagedKey, *newPassword); err != nil {
				return err
			}
		}
		ref := hadRef
		if stagedKey != "" {
			ref = stagedKey
		}
		rowConfig := valueobject.PluginConfigValues{}
		for key, value := range merged {
			if declared[key].Sensitive {
				continue
			}
			rowConfig[key] = value
		}
		saved := valueobject.PluginAccount{ID: alias, Config: rowConfig, PasswordRef: ref}
		if err := a.accounts.SaveAccount(ctx, id, saved, create); err != nil {
			if stagedKey != "" {
				if derr := a.secrets.Delete(context.WithoutCancel(ctx), stagedKey); derr != nil {
					a.log.Warn("staged account secret kept after failed save", "plugin", id.String(), "account", alias, "error", derr)
				}
			}
			return err
		}
		if stagedKey != "" && hadRef != "" {
			if err := a.secrets.Delete(context.WithoutCancel(ctx), hadRef); err != nil && apperror.As(err).StatusCode() != 404 {
				a.log.Warn("replaced account secret kept", "plugin", id.String(), "account", alias, "error", err)
			}
		}

		// The row commit settled readiness: the vault key is live, so the
		// view projects from what was written — no second vault read.
		view = projectAccount(p, saved, password != "")
		// Reload on any committed ready account: p.Enabled may be a stale
		// read racing Enable, and MCPServers checks the live state anyway.
		reload = view.State == AccountReady
		return nil
	}()
	if err != nil {
		return AccountView{}, err
	}
	if reload {
		a.serversChanged(context.WithoutCancel(ctx))
	}
	return view, nil
}

// RemoveAccount deletes one account row, then its vault key — the row is
// the commit point, so a vault failure is logged, never reported as a
// failed removal.
func (a *App) RemoveAccount(ctx context.Context, id valueobject.PluginID, alias string) error {
	if a.accounts == nil {
		return apperror.New(500, "plugin account store is unavailable", nil)
	}
	if err := valueobject.ValidatePluginAccountID(alias); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	if _, _, err := a.accountTarget(ctx, id); err != nil {
		return err
	}
	a.accountsMu.Lock()
	existing, err := a.accounts.GetAccount(ctx, id, alias)
	if err != nil {
		a.accountsMu.Unlock()
		return err
	}
	ref := existing.PasswordRef
	if err := a.accounts.DeleteAccount(ctx, id, alias); err != nil {
		a.accountsMu.Unlock()
		return err
	}
	a.accountsMu.Unlock()
	if ref != "" && a.secrets != nil {
		if err := a.secrets.Delete(context.WithoutCancel(ctx), ref); err != nil && apperror.As(err).StatusCode() != 404 {
			a.log.Warn("account secret kept after removal", "plugin", id.String(), "account", alias, "error", err)
		}
	}
	// A removed account that had a vault key leaves the runtime set —
	// reload unconditionally; MCPServers reads the live enabled state.
	if ref != "" {
		a.serversChanged(context.WithoutCancel(ctx))
	}
	return nil
}

// hasReadyAccount answers whether at least one account's vault key opens
// and its settings are complete — the honest check Enable runs. A vault
// failure other than a missing key is reported, not disguised as "no ready
// account"; a password over incomplete settings is needs_setup, not ready.
func (a *App) hasReadyAccount(ctx context.Context, p *aggregate.Plugin) (bool, error) {
	if a.accounts == nil {
		return false, apperror.New(500, "plugin account store is unavailable", nil)
	}
	accounts, err := a.accounts.ListReadyAccounts(ctx, p.ID())
	if err != nil {
		return false, err
	}
	manifest := p.Manifest()
	for _, account := range accounts {
		if a.secrets == nil {
			return false, apperror.New(500, "plugin secret store is unavailable", nil)
		}
		value, err := a.secrets.Get(ctx, account.PasswordRef)
		if err != nil {
			if apperror.As(err).StatusCode() == 404 {
				continue
			}
			return false, err
		}
		if value == "" {
			continue
		}
		if len(missingAccountSettings(p, effectiveConfig(manifest, account.Config))) > 0 {
			continue
		}
		return true, nil
	}
	return false, nil
}

// deriveAccountPresets fills absent server settings from the provider
// presets the account's address domain matches — explicit values always
// win, and a blocked provider refuses the save.
func deriveAccountPresets(values valueobject.PluginConfigValues, presets *valueobject.PluginPresets) error {
	if presets == nil || presets.Setting == "" {
		return nil
	}
	address := values[presets.Setting]
	_, domain, ok := strings.Cut(address, "@")
	if !ok {
		return nil
	}
	domain = strings.ToLower(domain)
	for _, option := range presets.Options {
		if !slicesContainsFold(option.Domains, domain) {
			continue
		}
		if option.Blocked != "" {
			return apperror.New(400, option.Blocked, nil)
		}
		for key, value := range option.Values {
			if values[key] == "" {
				values[key] = value
			}
		}
		return nil
	}
	return nil
}

func slicesContainsFold(list []string, want string) bool {
	for _, item := range list {
		if strings.EqualFold(item, want) {
			return true
		}
	}
	return false
}

// missingAccountSettings names the non-sensitive settings an account still
// needs: required keys without a value or default, plus whatever a
// switched-on requiredWhen rule demands. The password is deliberately
// absent — a pending account is a valid state, and this same list decides
// needs_setup when a password is already stored.
func missingAccountSettings(p *aggregate.Plugin, effective valueobject.PluginConfigValues) []string {
	manifest := p.Manifest()
	var missing []string
	for _, entry := range manifest.Components.UserConfig {
		if entry.Sensitive || !entry.Required || entry.Default != "" {
			continue
		}
		if effective[entry.Key] == "" {
			missing = append(missing, entry.Key)
		}
	}
	return append(missing, p.App().Missing(effective)...)
}

// accountServers projects one runtime server per ready account of an
// account-scoped plugin. Each account renders its own data directory once;
// a render failure, a dangling vault key, incomplete settings, or an
// unlaunchable server skips that account alone — never its siblings.
func (a *App) accountServers(ctx context.Context, p *aggregate.Plugin) ([]aggregate.MCPServer, error) {
	if a.accounts == nil || a.secrets == nil {
		return nil, nil
	}
	manifest := p.Manifest()
	app := p.App()
	data, err := a.files.DataDir(p.ID())
	if err != nil {
		return nil, err
	}
	accounts, err := a.accounts.ListReadyAccounts(ctx, p.ID())
	if err != nil {
		return nil, err
	}
	type readyAccount struct {
		account  valueobject.PluginAccount
		password string
	}
	var ready []readyAccount
	for _, account := range accounts {
		password, err := a.secrets.Get(ctx, account.PasswordRef)
		if err != nil {
			if apperror.As(err).StatusCode() != 404 {
				a.log.Warn("plugin account secret unreadable", "plugin", p.ID().String(), "account", account.ID, "error", err)
			}
			continue
		}
		if password == "" {
			continue
		}
		// A stored password over incomplete settings is needs_setup — the
		// account waits for its missing fields, no process is offered.
		if len(missingAccountSettings(p, effectiveConfig(manifest, account.Config))) > 0 {
			continue
		}
		ready = append(ready, readyAccount{account: account, password: password})
	}
	if len(ready) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(manifest.Components.MCPServers))
	for name := range manifest.Components.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	program := ""
	if a.programs != nil {
		program = a.programs.CommandPath(p.ID(), app)
	}
	var out []aggregate.MCPServer
	for _, ra := range ready {
		values := effectiveConfig(manifest, ra.account.Config)
		values["password"] = ra.password
		// The rendered files and the launch line are immutable per revision:
		// version, vault ref, and stored settings hash to the directory, so
		// an edit never rewrites files a delayed process still reads, and
		// the env marker makes the runtime's signature see the change.
		configJSON, err := json.Marshal(ra.account.Config)
		if err != nil {
			return nil, err
		}
		revisionBytes := sha256.Sum256([]byte(p.Version() + "\x00" + ra.account.PasswordRef + "\x00" + string(configJSON)))
		revision := hex.EncodeToString(revisionBytes[:16])
		accountData := filepath.Join(data, "accounts", ra.account.ID, revision)
		vars := valueobject.PluginVars{Root: p.Dir(), Data: accountData, Config: values,
			Secret: map[string]bool{"password": true}, Program: program}
		if len(app.Files) > 0 {
			if err := a.renderPluginFiles(ctx, p, accountData, values); err != nil {
				a.log.Warn("plugin account files render failed", "plugin", p.ID().String(), "account", ra.account.ID, "error", err)
				continue
			}
		}
		for _, serverName := range names {
			raw := manifest.Components.MCPServers[serverName]
			launched := raw.Launch(vars, os.Environ())
			if launched.Env == nil {
				launched.Env = map[string]string{}
			}
			launched.Env["NUSASHELL_PLUGIN_ACCOUNT_REVISION"] = revision
			for _, arg := range app.Args(serverName, vars.Config) {
				launched.Args = append(launched.Args, vars.Expand(arg))
			}
			needsProgram := app.Program != nil && vars.Program == "" &&
				strings.Contains(raw.Command, "${NUSASHELL_PROGRAM}")
			unresolved := strings.Contains(launched.Command, "${NUSASHELL_PROGRAM}")
			key := p.ID().String() + "/" + serverName + "/" + ra.account.ID
			if needsProgram || unresolved {
				a.jobsMu.Lock()
				warned := a.programWarn[key]
				a.programWarn[key] = true
				a.jobsMu.Unlock()
				if !warned {
					a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "account", ra.account.ID, "reason", "program not installed")
				}
				continue
			}
			a.jobsMu.Lock()
			delete(a.programWarn, key)
			a.jobsMu.Unlock()
			var transport enum.MCPTransport
			switch launched.NormalizedType() {
			case "stdio":
				transport = enum.MCPStdio
			case "http", "streamable-http":
				transport = enum.MCPHTTP
			case "sse":
				transport = enum.MCPSSE
			default:
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "account", ra.account.ID, "transport", launched.NormalizedType(), "reason", "unknown transport")
				continue
			}
			fullName := p.ID().Name() + "_" + ra.account.ID
			if len(names) > 1 {
				fullName = p.ID().Name() + "_" + serverName + "_" + ra.account.ID
			}
			name := sanitizeMCPName(fullName)
			sum := sha1.Sum([]byte(p.ID().String() + "\x00" + serverName + "\x00" + ra.account.ID))
			serverID := "mcp_plg" + hex.EncodeToString(sum[:])[:20]
			server, err := aggregate.NewMCPServer(serverID, name, a.now())
			if err != nil {
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "account", ra.account.ID, "name", name, "error", err)
				continue
			}
			if transport == enum.MCPStdio {
				err = server.SetStdio(launched.Command, launched.Args, launched.Env)
			} else {
				err = server.SetRemote(transport, launched.URL, launched.Headers)
			}
			if err == nil {
				err = server.SetThreadEnv(launched.ThreadEnv)
			}
			if err != nil {
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "account", ra.account.ID, "name", name, "error", err)
				continue
			}
			server.SetEnabled(true)
			server.Restore(p.UpdatedAt(), p.UpdatedAt())
			out = append(out, *server)
		}
	}
	return out, nil
}

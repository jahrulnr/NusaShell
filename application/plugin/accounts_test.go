package appplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

var accountPluginManifest = `{"name":"mailacct","version":"1.0.0","description":"Mail accounts test",
	"mcpServers":{"mail":{"command":"${NUSASHELL_PROGRAM}","args":["mcp","--config","${CLAUDE_PLUGIN_DATA}/mail.toml"],"env":{"PW":"${user_config.password}"}}},
	"userConfig":{
		"address":{"type":"string","required":true},
		"password":{"type":"string","sensitive":true,"required":true},
		"imap_server":{"type":"string","required":true},
		"username":{"type":"string"},
		"allow_write":{"type":"boolean","default":false},
		"allow_send":{"type":"boolean","default":false},
		"smtp_server":{"type":"string"}},
	"nusashell":{
		"accountScoped":true,
		"program":{"name":"mailprog","title":"Mail Program","version":"1.0.0","base":"https://example.test/v1/",
			"builds":{"linux/amd64":{"file":"mail.tgz","sha256":"` + strings.Repeat("a", 64) + `","size":10,"command":"bin/mailprog"}}},
		"files":{"mail.toml":"mail.toml.tmpl"},
		"argsWhen":[{"server":"mail","setting":"allow_write","args":["--allow-write"]},{"server":"mail","setting":"allow_send","args":["--allow-send"]}],
		"requiredWhen":[{"setting":"allow_send","requires":"smtp_server"}],
		"check":{"server":"mail","settings":["address","password","imap_server"],"args":["check"],
			"failures":[{"match":"LOGIN","text":"bad login"}]},
		"presets":{"setting":"address","options":[
			{"title":"Gmail","domains":["gmail.com"],"values":{"imap_server":"imap.gmail.com","smtp_server":"smtp.gmail.com"}},
			{"title":"Outlook","domains":["outlook.com"],"blocked":"outlook is blocked"}]}}}`

const accountMarketplace = `{"name":"nusashell-recommended","plugins":[
	{"name":"mailacct","source":"./mailacct","version":"1.0.0"}]}`

func accountTestFS() fstest.MapFS {
	return fstest.MapFS{
		".claude-plugin/marketplace.json":     {Data: []byte(accountMarketplace)},
		"mailacct/.claude-plugin/plugin.json": {Data: []byte(accountPluginManifest)},
		"mailacct/mail.toml.tmpl":             {Data: []byte("addr = {{q .address}}\n")},
	}
}

func installMailacct(t *testing.T, app *App) valueobject.PluginID {
	t.Helper()
	v, err := app.InstallFromMarketplace(context.Background(), valueobject.RecommendedMarketplace, "mailacct", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Install kicks the pinned program's download in the background; join
	// it so program state is settled before the test touches it.
	waitProgramJob(t, app, id)
	return id
}

// accountFixture wires the app with a counting checker and a program that
// counts as installed.
func accountFixture(t *testing.T) (*App, *repoplugin.Repository, string, *reposecret.Store, *fakePrograms, *int) {
	t.Helper()
	programs := newFakePrograms()
	checks := 0
	checker := fakeChecker(func(_ context.Context, _ string, _ []string, _ []string) (string, error) {
		checks++
		return "", nil
	})
	app, files, root, secrets := openAppWithPrograms(t, accountTestFS(), programs, checker)
	return app, files, root, secrets, programs, &checks
}

// waitProgramJob joins the background program install installMailacct
// kicked off — the fake installer marks the pinned version present, so
// after this the program reads ready and the map is race-free.
func waitProgramJob(t *testing.T, app *App, id valueobject.PluginID) {
	t.Helper()
	if job := app.programJobSnapshot(id); job != nil {
		<-job.done
	}
}

func saveWorkAccount(t *testing.T, app *App, id valueobject.PluginID, password *string) AccountView {
	t.Helper()
	view, err := app.SaveAccount(context.Background(), id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@gmail.com"}, Password: password}, true)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestAccountPendingCreateSkipsCheckAndRuntime(t *testing.T) {
	ctx := context.Background()
	app, _, root, _, _, checks := accountFixture(t)
	id := installMailacct(t, app)

	// Pending create: presets derive the provider servers, no password means
	// no check, no vault key, no runtime.
	view := saveWorkAccount(t, app, id, nil)
	if view.State != AccountNeedsPassword || view.RuntimeName != "" {
		t.Fatalf("pending view = %+v", view)
	}
	if *checks != 0 {
		t.Fatalf("pending create ran %d checks", *checks)
	}
	row, err := app.accounts.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if row.PasswordRef != "" {
		t.Fatalf("pending account has a vault ref: %q", row.PasswordRef)
	}
	if row.Config["imap_server"] != "imap.gmail.com" || row.Config["smtp_server"] != "smtp.gmail.com" {
		t.Fatalf("presets did not derive: %+v", row.Config)
	}
	if _, err := os.Stat(filepath.Join(root, "plugins", "data", id.String(), "accounts", "work")); !os.IsNotExist(err) {
		t.Fatal("pending account rendered a data dir")
	}

	// The plugin view reports the scoped shape: field definitions only, no
	// singleton servers, no ready account.
	pv, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.AccountScoped || pv.HasReadyAccount {
		t.Fatalf("scoped view = scoped:%v ready:%v", pv.AccountScoped, pv.HasReadyAccount)
	}
	if len(pv.Components.MCPServers) != 0 {
		t.Fatalf("scoped view lists singleton servers: %+v", pv.Components.MCPServers)
	}
	if pv.Program == nil || pv.Program.Servers != nil {
		t.Fatalf("scoped program preview = %+v", pv.Program)
	}
	for _, row := range pv.Config {
		if row.Set || row.Value != "" || row.Missing {
			t.Fatalf("scoped config row carries state: %+v", row)
		}
	}
}

func TestAccountPendingToReadyProjectsRuntime(t *testing.T) {
	ctx := context.Background()
	app, _, root, secrets, _, checks := accountFixture(t)
	id := installMailacct(t, app)
	saveWorkAccount(t, app, id, nil)

	// Adding the password makes the account ready: one check, one vault key.
	pw := "hunter2"
	view, err := app.SaveAccount(ctx, id, "work",
		AccountInput{Set: map[string]string{}, Password: &pw}, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != AccountReady || view.RuntimeName != "mailacct_work" {
		t.Fatalf("ready view = %+v", view)
	}
	if *checks != 1 {
		t.Fatalf("ready transition ran %d checks", *checks)
	}
	row, err := app.accounts.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if row.PasswordRef == "" {
		t.Fatal("ready account has no vault ref")
	}
	if got, err := secrets.Get(ctx, row.PasswordRef); err != nil || got != "hunter2" {
		t.Fatalf("vault value = %q %v", got, err)
	}

	// Enabling now works and projects exactly one per-account server.
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mail *aggregate.MCPServer
	for i := range servers {
		if strings.Contains(servers[i].Name(), "mailacct") {
			mail = &servers[i]
		}
	}
	if mail == nil {
		t.Fatalf("no account server in %+v", servers)
	}
	if mail.Name() != "mailacct_work" {
		t.Fatalf("server name = %q", mail.Name())
	}
	// The config path carries the account's content revision.
	wantData := filepath.Join(root, "plugins", "data", id.String(), "accounts", "work")
	joined := strings.Join(mail.Args(), " ")
	if !strings.Contains(joined, wantData+string(os.PathSeparator)) || !strings.Contains(joined, "mail.toml") {
		t.Fatalf("args lack account config path: %v", mail.Args())
	}
	matches, err := filepath.Glob(filepath.Join(wantData, "*", "mail.toml"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("rendered configs = %v %v", matches, err)
	}
	if !strings.Contains(joined, matches[0]) {
		t.Fatalf("args config %q not in %v", matches[0], mail.Args())
	}
	rendered, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rendered), "hunter2") || !strings.Contains(string(rendered), "me@gmail.com") {
		t.Fatalf("rendered = %q", rendered)
	}

	// The password reaches the process only through env, and the revision
	// marker names the immutable config directory the args point into.
	if mail.Env()["PW"] != "hunter2" {
		t.Fatalf("env PW = %q", mail.Env()["PW"])
	}
	revision := filepath.Base(filepath.Dir(matches[0]))
	if mail.Env()["NUSASHELL_PLUGIN_ACCOUNT_REVISION"] != revision {
		t.Fatalf("revision env = %q, dir = %q", mail.Env()["NUSASHELL_PLUGIN_ACCOUNT_REVISION"], revision)
	}
	if strings.Contains(strings.Join(mail.Args(), " "), "hunter2") {
		t.Fatal("password leaked into args")
	}
}

func TestAccountCheckFailurePersistsNothing(t *testing.T) {
	ctx := context.Background()
	programs := newFakePrograms()
	app, files, _, _ := openAppWithPrograms(t, accountTestFS(), programs,
		fakeChecker(func(_ context.Context, _ string, _ []string, env []string) (string, error) {
			return "imap: LOGIN failed hunter2", errors.New("exit status 1")
		}))
	id := installMailacct(t, app)

	pw := "hunter2"
	_, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@gmail.com", "imap_server": "imap.x"}, Password: &pw}, true)
	if err == nil || apperror.As(err).StatusCode() != 422 || apperror.As(err).Code() != "plugin_check_failed" {
		t.Fatalf("check failure = %v", err)
	}
	if !strings.Contains(err.Error(), "bad login") {
		t.Fatalf("check failure message = %v", err)
	}
	// The vault key and the row are both absent, and the diagnostic output
	// is masked — the password never reaches the client.
	if _, gerr := files.GetAccount(ctx, id, "work"); apperror.As(gerr).StatusCode() != 404 {
		t.Fatalf("row persisted despite failed check: %v", gerr)
	}
	output, _ := apperror.ExtraFields(err)["output"].(string)
	if strings.Contains(output, "hunter2") {
		t.Fatalf("masked output leaked the password: %q", output)
	}
}

func TestAccountTwoAliasesDistinctRuntime(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)

	pwWork, pwPersonal := "pw-work-1", "pw-personal-2"
	if _, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "work@gmail.com", "allow_write": "true"}, Password: &pwWork}, true); err != nil {
		t.Fatal(err)
	}
	// personal's provider is not in the fixture presets, so its servers are
	// explicit — presets must not clobber them either way.
	if _, err := app.SaveAccount(ctx, id, "personal",
		AccountInput{ID: "personal", Set: map[string]string{"address": "me@fastmail.com", "imap_server": "imap.fastmail.com", "smtp_server": "smtp.fastmail.com"}, Password: &pwPersonal}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*aggregate.MCPServer{}
	for i := range servers {
		if strings.HasPrefix(servers[i].Name(), "mailacct_") {
			byName[servers[i].Name()] = &servers[i]
		}
	}
	if len(byName) != 2 {
		t.Fatalf("account servers = %+v", byName)
	}
	work, personal := byName["mailacct_work"], byName["mailacct_personal"]
	if work == nil || personal == nil {
		t.Fatalf("names = %v", byName)
	}
	if work.ID() == personal.ID() {
		t.Fatal("accounts share a runtime id")
	}
	envOf := func(s *aggregate.MCPServer) map[string]string {
		return s.Env()
	}
	if envOf(work)["PW"] != "pw-work-1" || envOf(personal)["PW"] != "pw-personal-2" {
		t.Fatal("accounts share an env password")
	}
	workArgs := strings.Join(work.Args(), " ")
	personalArgs := strings.Join(personal.Args(), " ")
	if !strings.Contains(workArgs, "--allow-write") || strings.Contains(personalArgs, "--allow-write") {
		t.Fatalf("write scope leaked: work=%q personal=%q", workArgs, personalArgs)
	}
	// Removing one account leaves the sibling untouched.
	if err := app.RemoveAccount(ctx, id, "work"); err != nil {
		t.Fatal(err)
	}
	servers, err = app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, s := range servers {
		if strings.HasPrefix(s.Name(), "mailacct_") {
			count++
			if s.Name() != "mailacct_personal" {
				t.Fatalf("sibling changed: %q", s.Name())
			}
		}
	}
	if count != 1 {
		t.Fatalf("servers after remove = %d", count)
	}
}

func TestAccountMetadataEditGetsNewRevision(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)

	pwWork, pwPersonal := "pw-work-1", "pw-personal-2"
	if _, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "work@gmail.com"}, Password: &pwWork}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SaveAccount(ctx, id, "personal",
		AccountInput{ID: "personal", Set: map[string]string{"address": "me@fastmail.com", "imap_server": "imap.fastmail.com", "smtp_server": "smtp.fastmail.com"}, Password: &pwPersonal}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	configArg := func(s *aggregate.MCPServer) string {
		for i, arg := range s.Args() {
			if arg == "--config" && i+1 < len(s.Args()) {
				return s.Args()[i+1]
			}
		}
		return ""
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*aggregate.MCPServer{}
	for i := range servers {
		if strings.HasPrefix(servers[i].Name(), "mailacct_") {
			byName[servers[i].Name()] = &servers[i]
		}
	}
	workPath1, personalPath1 := configArg(byName["mailacct_work"]), configArg(byName["mailacct_personal"])
	if workPath1 == "" || personalPath1 == "" {
		t.Fatalf("config args = %q %q", workPath1, personalPath1)
	}
	oldRendered, err := os.ReadFile(workPath1)
	if err != nil {
		t.Fatal(err)
	}
	personalRendered1, err := os.ReadFile(personalPath1)
	if err != nil {
		t.Fatal(err)
	}
	oldRevision := byName["mailacct_work"].Env()["NUSASHELL_PLUGIN_ACCOUNT_REVISION"]

	// A metadata edit with the same password re-checks and commits a new
	// revision — the runtime must not keep serving the old files.
	if _, err := app.SaveAccount(ctx, id, "work",
		AccountInput{Set: map[string]string{"imap_server": "imap.work.example"}}, false); err != nil {
		t.Fatal(err)
	}
	servers, err = app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName = map[string]*aggregate.MCPServer{}
	for i := range servers {
		if strings.HasPrefix(servers[i].Name(), "mailacct_") {
			byName[servers[i].Name()] = &servers[i]
		}
	}
	workPath2, personalPath2 := configArg(byName["mailacct_work"]), configArg(byName["mailacct_personal"])
	if workPath2 == workPath1 {
		t.Fatalf("metadata edit kept the old config path %q", workPath1)
	}
	if personalPath2 != personalPath1 {
		t.Fatalf("sibling path changed: %q -> %q", personalPath1, personalPath2)
	}
	newRevision := byName["mailacct_work"].Env()["NUSASHELL_PLUGIN_ACCOUNT_REVISION"]
	if newRevision == "" || newRevision == oldRevision {
		t.Fatalf("revision env = %q -> %q", oldRevision, newRevision)
	}
	// The previous revision's files stay exactly as they were — a delayed
	// process holding the old path still reads a consistent config.
	again, err := os.ReadFile(workPath1)
	if err != nil || string(again) != string(oldRendered) {
		t.Fatalf("old revision mutated: %v", err)
	}
	if _, err := os.Stat(workPath2); err != nil {
		t.Fatalf("new revision missing: %v", err)
	}
	// The sibling's rendered config is byte-identical — its revision and
	// credentials were never touched.
	personalRendered2, err := os.ReadFile(personalPath2)
	if err != nil || string(personalRendered2) != string(personalRendered1) {
		t.Fatalf("sibling rendered changed: %v", err)
	}
}

func TestAccountMissingVaultKeyIsNeedsPassword(t *testing.T) {
	ctx := context.Background()
	app, files, _, secrets, _, _ := accountFixture(t)
	id := installMailacct(t, app)
	pw := "hunter2"
	saveWorkAccount(t, app, id, &pw)

	// The vault key vanishes: the account degrades to needs_password and
	// drops out of runtime and enable — without an error.
	row, err := files.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.Delete(ctx, row.PasswordRef); err != nil {
		t.Fatal(err)
	}
	page, err := app.ListAccounts(ctx, id, "", 25, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].State != AccountNeedsPassword || page.Data[0].RuntimeName != "" {
		t.Fatalf("dangling account view = %+v", page.Data)
	}
	pv, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if pv.HasReadyAccount {
		t.Fatal("hasReadyAccount stayed true with a dangling key")
	}
	if _, err := app.Enable(ctx, id); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("enable with dangling key = %v", err)
	}
}

func TestAccountEnableGating(t *testing.T) {
	ctx := context.Background()
	programs := newFakePrograms()
	programs.installErr = errors.New("boom")
	checker := fakeChecker(func(_ context.Context, _ string, _ []string, _ []string) (string, error) {
		return "", nil
	})
	app, _, _, _ := openAppWithPrograms(t, accountTestFS(), programs, checker)
	id := installMailacct(t, app)

	// No accounts at all.
	if _, err := app.Enable(ctx, id); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("enable empty = %v", err)
	}
	// Pending account is not enough.
	saveWorkAccount(t, app, id, nil)
	if _, err := app.Enable(ctx, id); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("enable pending = %v", err)
	}
	// Becoming ready runs the settings check, which needs the pinned
	// program — still missing after the failed install.
	pw := "hunter2"
	if _, err := app.SaveAccount(ctx, id, "work", AccountInput{Set: map[string]string{}, Password: &pw}, false); apperror.As(err).Code() != "plugin_program_missing" {
		t.Fatalf("ready transition without program = %v", err)
	}
	// Install the program; the account can now check in and enable.
	programs.installErr = nil
	if err := app.InstallProgram(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	view, err := app.SaveAccount(ctx, id, "work", AccountInput{Set: map[string]string{}, Password: &pw}, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != AccountReady {
		t.Fatalf("account after program install = %+v", view)
	}
	result, err := app.Enable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !result.View.Enabled || !result.View.AccountScoped || !result.View.HasReadyAccount {
		t.Fatalf("enabled view = %+v", result.View)
	}
}

func TestAccountEditRules(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, checks := accountFixture(t)
	id := installMailacct(t, app)
	pw := "hunter2"
	saveWorkAccount(t, app, id, &pw)
	before := *checks

	// password in set, unknown keys, empty password, bad boolean.
	for name, input := range map[string]AccountInput{
		"password in set": {Set: map[string]string{"password": "x"}},
		"unknown key":     {Set: map[string]string{"ghost": "x"}},
		"sensitive key":   {Set: map[string]string{"imap_server": "i", "address": "a@b.c"}},
		"bad boolean":     {Set: map[string]string{"allow_write": "maybe"}},
	} {
		if name == "sensitive key" {
			continue
		}
		if _, err := app.SaveAccount(ctx, id, "work", input, false); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	empty := ""
	if _, err := app.SaveAccount(ctx, id, "work", AccountInput{Password: &empty}, false); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty password = %v", err)
	}

	// A non-check-input edit keeps the password and skips the probe.
	view, err := app.SaveAccount(ctx, id, "work",
		AccountInput{Set: map[string]string{"allow_write": "true"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != AccountReady {
		t.Fatalf("edit lost readiness: %+v", view)
	}
	if *checks != before {
		t.Fatalf("non-check edit probed: %d -> %d", before, *checks)
	}
	row, err := app.accounts.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if row.Config["allow_write"] != "true" {
		t.Fatalf("edit not stored: %+v", row.Config)
	}

	// A check-input edit with the retained password re-probes.
	if _, err := app.SaveAccount(ctx, id, "work",
		AccountInput{Set: map[string]string{"imap_server": "imap.other.com"}}, false); err != nil {
		t.Fatal(err)
	}
	if *checks != before+1 {
		t.Fatalf("check-input edit skipped probe: %d -> %d", before, *checks)
	}
}

func TestAccountBlockedProviderAndRequired(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)

	// Blocked provider domain refuses before any storage.
	pw := "hunter2"
	_, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@outlook.com"}, Password: &pw}, true)
	if err == nil || !strings.Contains(err.Error(), "outlook is blocked") {
		t.Fatalf("blocked provider = %v", err)
	}
	// Required non-sensitive settings must exist even pending.
	_, err = app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"imap_server": "imap.x"}}, true)
	if err == nil || !strings.Contains(err.Error(), "address") {
		t.Fatalf("missing address = %v", err)
	}
	// allow_send demands smtp even pending — on a domain no preset fills.
	_, err = app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@example.com", "allow_send": "true"}}, true)
	if err == nil || !strings.Contains(err.Error(), "smtp_server") {
		t.Fatalf("missing smtp = %v", err)
	}
	// With smtp supplied the pending save goes through.
	view, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@gmail.com", "allow_send": "true", "smtp_server": "smtp.x"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != AccountNeedsPassword {
		t.Fatalf("pending-with-send = %+v", view)
	}
}

func TestAccountConcurrentSavesKeepBothKeys(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)
	pw := "hunter2"
	if _, err := app.SaveAccount(ctx, id, "work",
		AccountInput{ID: "work", Set: map[string]string{"address": "me@gmail.com"}, Password: &pw}, true); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, set := range []map[string]string{{"username": "u1"}, {"allow_write": "true"}} {
		wg.Add(1)
		go func(i int, set map[string]string) {
			defer wg.Done()
			_, errs[i] = app.SaveAccount(ctx, id, "work", AccountInput{Set: set}, false)
		}(i, set)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	row, err := app.accounts.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if row.Config["username"] != "u1" || row.Config["allow_write"] != "true" {
		t.Fatalf("concurrent edits lost a key: %+v", row.Config)
	}
}

func TestAccountUninstallClearsRowsAndKeys(t *testing.T) {
	ctx := context.Background()
	app, files, _, secrets, _, _ := accountFixture(t)
	id := installMailacct(t, app)
	pw := "hunter2"
	saveWorkAccount(t, app, id, &pw)
	pending := valueobject.PluginAccount{ID: "pending", Config: valueobject.PluginConfigValues{"address": "p@x.y"}}
	if err := files.SaveAccount(ctx, id, pending, true); err != nil {
		t.Fatal(err)
	}
	row, err := files.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	ref := row.PasswordRef

	if err := app.Uninstall(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := files.GetAccount(ctx, id, "work"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("account row survived uninstall: %v", err)
	}
	if _, err := files.GetAccount(ctx, id, "pending"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("pending row survived uninstall: %v", err)
	}
	if _, err := secrets.Get(ctx, ref); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("vault key survived uninstall: %v", err)
	}
}

func TestAccountConfigureRejected(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)
	if _, err := app.Configure(ctx, id, map[string]string{"address": "a@b.c"}, nil); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("configure on scoped plugin = %v", err)
	}
}

func TestAccountListPaginationAndQuery(t *testing.T) {
	ctx := context.Background()
	app, _, _, _, _, _ := accountFixture(t)
	id := installMailacct(t, app)
	for i := range 3 {
		alias := fmt.Sprintf("acct%d", i)
		pw := "pw"
		if _, err := app.SaveAccount(ctx, id, alias,
			AccountInput{ID: alias, Set: map[string]string{"address": fmt.Sprintf("u%d@gmail.com", i), "imap_server": "imap.gmail.com"}, Password: &pw}, true); err != nil {
			t.Fatal(err)
		}
	}
	page, err := app.ListAccounts(ctx, id, "", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 2 || page.NextOffset == nil || *page.NextOffset != 2 {
		t.Fatalf("page1 = %+v", page)
	}
	page2, err := app.ListAccounts(ctx, id, "", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Data) != 1 || page2.NextOffset != nil {
		t.Fatalf("page2 = %+v", page2)
	}
	found, err := app.ListAccounts(ctx, id, "U1@GMAIL", 25, 0)
	if err != nil || len(found.Data) != 1 || found.Data[0].ID != "acct1" {
		t.Fatalf("query = %+v %v", found, err)
	}
	if _, err := app.ListAccounts(ctx, id, "", -1, 0); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("negative limit = %v", err)
	}
	// A non-scoped plugin refuses account calls.
	other := installScopedless(t, app)
	if _, err := app.ListAccounts(ctx, other, "", 25, 0); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("non-scoped list = %v", err)
	}
	if err := valueobject.ValidatePluginAccountID("Bad Alias"); err == nil {
		t.Fatal("bad alias accepted")
	}
	if _, err := app.ListAccounts(ctx, id, "", 25, 0); err != nil {
		t.Fatal(err)
	}
}

// installScopedless installs a plain path plugin for the negative case.
func installScopedless(t *testing.T, app *App) valueobject.PluginID {
	t.Helper()
	dir := writeAppPackage(t, `{"name":"plain","version":"1"}`)
	v, err := app.Install(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A stored password over incomplete settings is needs_setup: the account
// keeps its vault key and settings, projects no runtime, and blocks enable
// until the missing fields arrive — the shape a migrated 1.0.0 partial
// config lands in.
func TestAccountNeedsSetupState(t *testing.T) {
	ctx := context.Background()
	app, files, _, secrets, _, checks := accountFixture(t)
	id := installMailacct(t, app)

	// A ready sibling proves the runtime still projects while draft waits.
	pw := "hunter2"
	saveWorkAccount(t, app, id, &pw)

	// Seed the draft the way migration 0075 leaves a partial old config:
	// a vault key plus whatever settings survived — here imap_server is
	// missing, so the account can never launch as stored.
	ref := drepo.PluginSecretKey(id, "accounts/draft/"+strings.Repeat("a", 32))
	if err := secrets.Set(ctx, ref, "draft-pass"); err != nil {
		t.Fatal(err)
	}
	draft := valueobject.PluginAccount{ID: "draft",
		Config:      valueobject.PluginConfigValues{"address": "me@gmail.com"},
		PasswordRef: ref}
	if err := files.SaveAccount(ctx, id, draft, true); err != nil {
		t.Fatal(err)
	}

	page, err := app.ListAccounts(ctx, id, "", 25, 0)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]AccountView{}
	for _, v := range page.Data {
		byID[v.ID] = v
	}
	if byID["draft"].State != AccountNeedsSetup || byID["draft"].RuntimeName != "" {
		t.Fatalf("draft view = %+v", byID["draft"])
	}
	if byID["work"].State != AccountReady {
		t.Fatalf("sibling view = %+v", byID["work"])
	}
	pv, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.HasReadyAccount {
		t.Fatal("the ready sibling did not count toward hasReadyAccount")
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if strings.Contains(s.Name(), "draft") {
			t.Fatalf("needs_setup account projected a server: %q", s.Name())
		}
	}

	// Completing the settings re-checks against the retained password and
	// the account becomes ready.
	before := *checks
	view, err := app.SaveAccount(ctx, id, "draft",
		AccountInput{Set: map[string]string{"imap_server": "imap.gmail.com"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != AccountReady || view.RuntimeName != "mailacct_draft" {
		t.Fatalf("completed draft = %+v", view)
	}
	if *checks != before+1 {
		t.Fatalf("completion ran %d checks, want %d", *checks-before, 1)
	}
}

// The 0.2.1→accounts upgrade path: a cached Email 1.0.0 singleton install
// is swapped for the embedded account-scoped package at startup. Enabled
// state, the moved config, and the old vault ref all carry over; the
// program is never re-fetched and no check runs.
func TestRefreshMigratedEmail(t *testing.T) {
	ctx := context.Background()
	embedded := emailMigrationFS("1.0.0", false)
	programs := newFakePrograms()
	checks := 0
	checker := fakeChecker(func(_ context.Context, _ string, _ []string, _ []string) (string, error) {
		checks++
		return "", nil
	})
	app, files, _, _ := openAppWithPrograms(t, embedded, programs, checker)

	v, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "email", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitProgramJob(t, app, id)
	installsAfterInstall := programs.installs

	// The released singleton Configure: settings on the plugin row, the
	// password under the key migration 0075 references.
	pw := "app-pass"
	if _, err := app.Configure(ctx, id, map[string]string{
		"address": "me@gmail.com", "imap_server": "imap.gmail.com", "password": pw,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}

	// Migration 0075's move, simulated: the singleton config becomes the
	// "main" account row pointing at the existing vault entry, and the
	// plugin slot is cleared.
	p, err := files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	moved := p.Config()
	p.SetConfig(valueobject.PluginConfigValues{})
	if err := files.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := files.SaveAccount(ctx, id, valueobject.PluginAccount{
		ID: "main", Config: moved, PasswordRef: drepo.PluginSecretKey(id, "password"),
	}, true); err != nil {
		t.Fatal(err)
	}

	// The embedded catalog moves to the account-scoped package.
	embedded[".claude-plugin/marketplace.json"].Data = []byte(emailMigrationMarketplace("1.1.0"))
	embedded["email/.claude-plugin/plugin.json"].Data = []byte(emailMigrationManifest("1.1.0", true))

	checksBefore := checks
	if err := app.RefreshMigratedEmail(ctx); err != nil {
		t.Fatal(err)
	}
	if programs.installs != installsAfterInstall {
		t.Fatalf("refresh fetched the program: installs %d -> %d", installsAfterInstall, programs.installs)
	}
	if checks != checksBefore {
		t.Fatalf("refresh ran a settings check: %d -> %d", checksBefore, checks)
	}

	view, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Version != "1.1.0" || !view.AccountScoped || !view.Enabled || !view.HasReadyAccount {
		t.Fatalf("refreshed view = %+v", view)
	}
	page, err := app.ListAccounts(ctx, id, "", 25, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].ID != "main" || page.Data[0].State != AccountReady || page.Data[0].RuntimeName != "email_main" {
		t.Fatalf("migrated account = %+v", page.Data)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range servers {
		if s.Name() == "email_main" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no email_main server in %+v", servers)
	}

	// A second boot is a no-op — the cached package already matches.
	if err := app.RefreshMigratedEmail(ctx); err != nil {
		t.Fatal(err)
	}
}

// RefreshMigratedEmail leaves every other state alone: a missing plugin, a
// different version, and a non-1.0.0 cache all answer nil without writes.
func TestRefreshMigratedEmailNoops(t *testing.T) {
	ctx := context.Background()
	embedded := emailMigrationFS("1.0.0", false)
	app, files, _, _ := openAppWithPrograms(t, embedded, newFakePrograms(), nil)
	if err := app.RefreshMigratedEmail(ctx); err != nil {
		t.Fatalf("missing plugin = %v", err)
	}

	// Install the old package, then move only the row's version — the
	// refresh must not touch a cache that is not the released 1.0.0.
	v, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "email", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	waitProgramJob(t, app, id)
	p, err := files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p.SetInstalled("9.9.9", time.Unix(2000, 0))
	if err := files.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	embedded[".claude-plugin/marketplace.json"].Data = []byte(emailMigrationMarketplace("1.1.0"))
	embedded["email/.claude-plugin/plugin.json"].Data = []byte(emailMigrationManifest("1.1.0", true))
	if err := app.RefreshMigratedEmail(ctx); err != nil {
		t.Fatalf("other version = %v", err)
	}
	after, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Version != "9.9.9" || after.AccountScoped {
		t.Fatalf("refresh touched a non-1.0.0 cache: %+v", after)
	}
}

// emailMigrationFS is the embedded marketplace the refresh test mutates:
// version and accountScoped switch between the released singleton and the
// account-scoped package.
func emailMigrationFS(version string, scoped bool) fstest.MapFS {
	return fstest.MapFS{
		".claude-plugin/marketplace.json":  {Data: []byte(emailMigrationMarketplace(version))},
		"email/.claude-plugin/plugin.json": {Data: []byte(emailMigrationManifest(version, scoped))},
		"email/himalaya.toml.tmpl":         {Data: []byte("addr = {{q .address}}\n")},
	}
}

func emailMigrationMarketplace(version string) string {
	return `{"name":"nusashell-recommended","plugins":[
		{"name":"email","source":"./email","version":"` + version + `"}]}`
}

func emailMigrationManifest(version string, scoped bool) string {
	block := `"review":"The mail a thread reads is sent to that thread's model.",`
	if scoped {
		block = `"accountScoped":true,` + block
	}
	return `{"name":"email","version":"` + version + `","description":"Mail test",
	"mcpServers":{"email":{"command":"${NUSASHELL_PROGRAM}","args":["mcp","--config","${CLAUDE_PLUGIN_DATA}/himalaya.toml"],"env":{"PW":"${user_config.password}"}}},
	"userConfig":{
		"address":{"type":"string","required":true},
		"password":{"type":"string","sensitive":true,"required":true},
		"imap_server":{"type":"string","required":true},
		"username":{"type":"string"},
		"allow_write":{"type":"boolean","default":false},
		"allow_send":{"type":"boolean","default":false},
		"smtp_server":{"type":"string"}},
	"nusashell":{` + block + `
		"program":{"name":"himalaya","title":"Himalaya","version":"3.0.0","base":"https://example.test/v1/",
			"builds":{"linux/amd64":{"file":"mail.tgz","sha256":"` + strings.Repeat("a", 64) + `","size":10,"command":"bin/himalaya"}}},
		"files":{"himalaya.toml":"himalaya.toml.tmpl"},
		"argsWhen":[{"server":"email","setting":"allow_write","args":["--allow-write"]},{"server":"email","setting":"allow_send","args":["--allow-send"]}],
		"requiredWhen":[{"setting":"allow_send","requires":"smtp_server"}],
		"check":{"server":"email","settings":["address","password","imap_server"],"args":["check"],
			"failures":[{"match":"LOGIN","text":"bad login"}]}}}`
}

func TestAccountViewSerialization(t *testing.T) {
	view := AccountView{ID: "work", State: AccountReady, RuntimeName: "mailacct_work",
		Config: []ConfigView{{Key: "address", Type: "string", Required: true, Set: true, Value: "me@gmail.com"}}}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"id":"work"`, `"state":"ready"`, `"runtimeName":"mailacct_work"`, `"config"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("view json missing %s: %s", want, text)
		}
	}
	if strings.Contains(text, "password") {
		t.Fatalf("view json leaks password field: %s", text)
	}
	page := AccountPage{Data: []AccountView{view}}
	raw, _ = json.Marshal(page)
	if !strings.Contains(string(raw), `"data"`) {
		t.Fatalf("page json = %s", raw)
	}
}

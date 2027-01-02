package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repocombo "github.com/jahrulnr/nusashell/infrastructure/repository/combo"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

const comboUsage = `usage: ` + CLIName + ` combo <command> [flags]

Combos — models that stand in for each other — in local storage. A turn
starts at the model the mode picks and goes on to the next one when it
cannot answer. Every turn chooses again from the start.

  list [--json]                 every combo: id, name, mode, models
  show <id|name> [--json]       one combo in full, with where a model is passed over
  create [flags]                a new combo (--name and one --member are required)
  edit <id|name> [flags]        change fields; only the flags given move
  delete <id|name> --yes        remove a combo

Flags (create/edit):
  --name NAME           what the pickers show
  --description TEXT    one line
  --mode MODE           ordered (default), round_robin, or random
  --member SELECTOR     a model, repeatable, in the order they take over:
                        <provider>/<model>, or agent:<id>[/<model>]
  --effort E            reasoning effort of the --member before it
                        (provider models only)
  --option key=value    session option of the --member before it,
                        repeatable (agents only)

On edit, naming any --member replaces the whole list; --updated-at carries
the RFC3339 version the edit is based on.

A place runs on a combo when it is given the provider "combo" and the
combo's id: ` + CLIName + ` model <thread> combo/<id>, or
` + CLIName + ` config set models.chat.provider combo, then
models.chat.model <id>. Agents run on this computer only, so a thread on
an SSH machine or in a container passes them over.

Custom-option checks (create/edit): a running server is asked what the agent
declares; warnings still write, --require-options refuses instead, and
--no-options-check skips the check. --addr HOST:PORT overrides the configured
server address.
`

// Combo is the `nusashell combo` handler: combo CRUD over local storage, the
// way `fusion` reaches its use case.
func Combo(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, comboUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, comboUsage)
		return 0
	case "list", "show", "create", "edit", "delete":
	default:
		fmt.Fprintf(stderr, "%s: unknown combo command %q\n%s", CLIName, op, comboUsage)
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, CLIName+": "+format+"\n", a...)
		return 2
	}

	fs := flag.NewFlagSet("combo "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, comboUsage) }
	var asJSON, yes, requireOptions, noOptionsCheck bool
	var name, description, mode, addr string
	var updatedAt time.Time
	var members []appcombo.MemberInput
	switch op {
	case "list", "show":
		fs.BoolVar(&asJSON, "json", false, "print the views as JSON")
	case "create", "edit":
		fs.StringVar(&name, "name", "", "the combo's display name")
		fs.StringVar(&description, "description", "", "one-line summary")
		fs.StringVar(&mode, "mode", "", "ordered, round_robin, or random")
		fs.Func("member", "a model that may answer (repeatable, in order)", func(s string) error {
			m, err := comboMember(s)
			members = append(members, m)
			return err
		})
		fs.Func("effort", "reasoning effort of the member before it", func(s string) error {
			if len(members) == 0 {
				return errors.New("--effort follows the --member it is for")
			}
			members[len(members)-1].Effort = s
			return nil
		})
		fs.Func("option", "session option of the member before it, key=value (repeatable)", func(s string) error {
			if len(members) == 0 {
				return errors.New("--option follows the --member it is for")
			}
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" {
				return fmt.Errorf("an option is key=value, not %q", s)
			}
			m := &members[len(members)-1]
			m.Options = append(m.Options, valueobject.ConfigSelection{ID: k, Value: v})
			return nil
		})
		if op == "edit" {
			fs.Func("updated-at", "RFC3339 version the edit is based on", func(s string) (err error) {
				updatedAt, err = time.Parse(time.RFC3339, s)
				return err
			})
		}
		fs.StringVar(&addr, "addr", "", "running server address for custom-option checks")
		fs.BoolVar(&requireOptions, "require-options", false, "refuse the write unless live validation finds no invalid option pick")
		fs.BoolVar(&noOptionsCheck, "no-options-check", false, "skip custom-option validation")
	case "delete":
		fs.BoolVar(&yes, "yes", false, "confirm the deletion")
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	// Usage is checked before storage opens, so a typo never takes the lease.
	need := 1
	if op == "list" || op == "create" {
		need = 0
	}
	switch {
	case len(pos) != need:
		return fail("combo %s takes %d positional argument(s)", op, need)
	case op == "create" && (name == "" || len(members) == 0):
		return fail("combo create needs --name and at least one --member")
	case requireOptions && noOptionsCheck:
		return fail("--require-options and --no-options-check are mutually exclusive")
	case op == "delete" && !yes:
		return fail("combo delete needs --yes")
	}

	app, done, err := openCombos()
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer done()
	if err := runCombo(context.Background(), app, op, slices.Concat(pos, []string{""})[0], stdout, comboEdit{
		asJSON: asJSON,
		check: func(list []appcombo.MemberInput) bool {
			return noOptionsCheck || optionsCheck(stderr, addr, requireOptions, comboOptionsTargets(list)...)
		},
		apply: func(in *appcombo.Input) {
			if visited["name"] {
				in.Name = name
			}
			if visited["description"] {
				in.Description = description
			}
			if visited["mode"] {
				in.Mode = mode
			}
			if visited["member"] {
				in.Members = members
			}
			if !updatedAt.IsZero() {
				in.UpdatedAt = updatedAt
			}
		},
	}); err != nil {
		if !errors.Is(err, errOptionsRefused) {
			printErr(stderr, err)
		}
		return 1
	}
	return 0
}

// errOptionsRefused ends a write whose options the running server refused;
// the check has already said why.
var errOptionsRefused = errors.New("options refused")

// comboEdit is what the flags ask for: how to print, which options to check,
// and the fields to change.
type comboEdit struct {
	asJSON bool
	check  func([]appcombo.MemberInput) bool
	apply  func(*appcombo.Input)
}

func runCombo(ctx context.Context, app *appcombo.App, op, ref string, stdout io.Writer, edit comboEdit) error {
	printJSON := func(v any) error {
		raw, err := json.MarshalIndent(v, "", "  ")
		if err == nil {
			_, err = fmt.Fprintln(stdout, string(raw))
		}
		return err
	}
	views, err := app.List(ctx)
	if err != nil {
		return err
	}
	switch op {
	case "list":
		if edit.asJSON {
			return printJSON(views)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tMODE\tMODELS")
		for _, v := range views {
			names := make([]string, len(v.Members))
			for i, m := range v.Members {
				names[i] = comboSelector(m.MemberInput)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.ID, cliterm.Sanitize(v.Name), v.Mode, cliterm.Sanitize(strings.Join(names, ", ")))
		}
		return tw.Flush()
	case "create":
		var in appcombo.Input
		edit.apply(&in)
		if !edit.check(in.Members) {
			return errOptionsRefused
		}
		v, err := app.Create(ctx, in)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "combo %s created\n", v.ID)
		return nil
	}
	v, err := resolveCombo(views, ref)
	if err != nil {
		return err
	}
	switch op {
	case "show":
		if edit.asJSON {
			return printJSON(v)
		}
		printCombo(stdout, v)
	case "edit":
		// The stored combo is the base, so an omitted flag changes nothing.
		in := appcombo.Input{Name: v.Name, Description: v.Description, Mode: v.Mode, UpdatedAt: v.UpdatedAt}
		for _, m := range v.Members {
			in.Members = append(in.Members, m.MemberInput)
		}
		before := len(in.Members)
		edit.apply(&in)
		if before != len(in.Members) || !slices.EqualFunc(v.Members, in.Members, func(a appcombo.MemberView, b appcombo.MemberInput) bool {
			return comboSelector(a.MemberInput) == comboSelector(b) && slices.Equal(a.Options, b.Options)
		}) {
			if !edit.check(in.Members) {
				return errOptionsRefused
			}
		}
		if _, err := app.Update(ctx, v.ID, in); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "combo %s updated\n", v.ID)
	case "delete":
		if err := app.Delete(ctx, v.ID); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "combo %s deleted; a thread on it stays on the model that answered last\n", v.ID)
	}
	return nil
}

func printCombo(w io.Writer, v appcombo.View) {
	row := func(label, text string) {
		if text != "" {
			fmt.Fprintf(w, "%-14s%s\n", label, cliterm.Sanitize(text))
		}
	}
	row("id:", v.ID)
	row("name:", v.Name)
	row("description:", v.Description)
	row("mode:", v.Mode)
	for i, m := range v.Members {
		text := comboSelector(m.MemberInput)
		if m.Effort != "" && m.Effort != enum.EffortDefault.String() {
			text += "  effort=" + m.Effort
		}
		if len(m.Options) > 0 {
			text += "  " + fusionOptions(m.Options)
		}
		switch {
		case m.Skips.Here != "":
			text += "  (" + m.Skips.Here.String() + ")"
		case m.Skips.Remote != "":
			text += "  (not on SSH or Docker)"
		}
		row(fmt.Sprintf("model %d:", i+1), text)
	}
	row("unusable:", v.Refused.Here)
	row("updated:", v.UpdatedAt.Local().Format("2006-01-02 15:04"))
}

// comboMember reads a member's selector, the form `nusashell model` takes.
func comboMember(sel string) (appcombo.MemberInput, error) {
	bad := fmt.Errorf("a member is <provider>/<model> or agent:<id>[/<model>], not %q", sel)
	if rest, ok := strings.CutPrefix(sel, "agent:"); ok {
		id, model, hasModel := strings.Cut(rest, "/")
		if id == "" || hasModel && model == "" {
			return appcombo.MemberInput{}, bad
		}
		return appcombo.MemberInput{AgentID: id, ModelID: model}, nil
	}
	provider, model, ok := strings.Cut(sel, "/")
	if !ok || provider == "" || model == "" {
		return appcombo.MemberInput{}, bad
	}
	return appcombo.MemberInput{ProviderID: provider, ModelID: model}, nil
}

// comboSelector is a member in the form comboMember reads.
func comboSelector(m appcombo.MemberInput) string {
	if enum.RuntimeOfBinding(m.AgentID, "") != enum.RuntimeAgent {
		return m.ProviderID + "/" + m.ModelID
	}
	return strings.TrimSuffix("agent:"+m.AgentID+"/"+m.ModelID, "/")
}

// comboOptionsTargets names the agents whose options a write sets.
func comboOptionsTargets(members []appcombo.MemberInput) []optionsTarget {
	var out []optionsTarget
	for _, m := range members {
		if len(m.Options) > 0 {
			out = append(out, agentOptionsTarget("agent "+m.AgentID, m.AgentID, m.ModelID, m.Options))
		}
	}
	return out
}

// resolveCombo finds one combo by exact id, then by case-insensitive name.
func resolveCombo(views []appcombo.View, ref string) (appcombo.View, error) {
	if i := slices.IndexFunc(views, func(v appcombo.View) bool { return v.ID == ref }); i >= 0 {
		return views[i], nil
	}
	named := slices.DeleteFunc(slices.Clone(views), func(v appcombo.View) bool { return !strings.EqualFold(v.Name, ref) })
	switch len(named) {
	case 0:
		return appcombo.View{}, fmt.Errorf("no combo named %q", ref)
	case 1:
		return named[0], nil
	}
	return appcombo.View{}, fmt.Errorf("%d combos are named %q; use the id", len(named), ref)
}

// openCombos wires the combo use case over local storage: config, storage
// lease, migrated store, and the provider and agent lists it reads. The
// returned func closes the store before the lease.
func openCombos() (*appcombo.App, func(), error) {
	cfg, _, err := LoadConfig(false)
	if err != nil {
		return nil, nil, err
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		return nil, nil, err
	}
	dir := cfg.Storage.Dir
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		_ = lease.Close()
		return nil, nil, err
	}
	db, err := store.Open(context.Background(), filepath.Join(dir, "nusashell.db"), migration.Files)
	if err != nil {
		_ = secrets.Close()
		_ = lease.Close()
		return nil, nil, err
	}
	combos := repocombo.New(db)
	catalog := appcombo.NewCatalog(combos, repoprovider.NewProviderRepository(filepath.Join(dir, "providers"), secrets),
		repoagent.New(filepath.Join(dir, "agents"), nil))
	usedBy := func(_ context.Context, id string) ([]string, error) { return cfg.Models.ComboRoles(id), nil }
	return appcombo.New(combos, catalog, usedBy), func() {
		_ = db.Close()
		_ = secrets.Close()
		_ = lease.Close()
	}, nil
}

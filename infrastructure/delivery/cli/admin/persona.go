package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	apppersona "github.com/jahrulnr/nusashell/application/persona"
	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repopersona "github.com/jahrulnr/nusashell/infrastructure/repository/persona"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

const personaUsage = `usage: ` + CLIName + ` persona <command> [flags]

Personas — how a room's assistant approaches its work — in local storage.
No server needs to run; the same rules the WebUI's editor follows apply.

  list [--json]                   every persona: id, name, source, model, updated
  show <id|name> [--json]         one persona in full
  create [flags]                  a new persona (--name is required)
  edit <id|name> [flags]          change fields; only the flags given move
  delete <id|name> --yes          remove an owner-made persona
  reset <id|name>                 a built-in persona back to how it ships

Content flags (create/edit):
  --name --icon --description --instructions --instructions-file PATH
  --agent ID | --provider ID --model ID    the suggested model, one side only
  --effort E --upstream U                  provider-model picks
  --agent-option key=value                 agent session option (repeatable)
  --updated-at RFC3339                     version an edit is based on

Custom-option checks (create/edit): a running server is asked what the agent
declares; warnings still write, --require-options refuses instead, and
--no-options-check skips the check. --addr HOST:PORT overrides the configured
server address.

<id|name> resolves by exact id, then case-insensitive name.
`

// Persona is the `nusashell persona` handler: the persona use case over
// local storage, the way `password` reaches auth — config, storage lease,
// migrated store, no server.
func Persona(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = stdin // persona prompts for nothing; the signature matches the mux
	if len(args) == 0 {
		fmt.Fprint(stderr, personaUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, personaUsage)
		return 0
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "create", "edit", "delete", "reset":
	default:
		fmt.Fprintf(stderr, "%s: unknown persona command %q\n", CLIName, op)
		fmt.Fprint(stderr, personaUsage)
		return 2
	}

	fs := flag.NewFlagSet("persona "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, personaUsage) }
	var asJSON, yes *bool
	var name, icon, description, instructions, instructionsFile *string
	var agent, provider, model, effort, upstream, updatedAt, addr *string
	var requireOptions, noOptionsCheck, learnedStyle, noLearnedStyle *bool
	var options valueobject.ConfigSelections
	switch op {
	case "list", "show":
		asJSON = fs.Bool("json", false, "print the views as JSON")
	case "create", "edit":
		name = fs.String("name", "", "the persona's display name")
		icon = fs.String("icon", "", "icon glyph")
		description = fs.String("description", "", "one-line summary")
		instructions = fs.String("instructions", "", "standing instructions")
		instructionsFile = fs.String("instructions-file", "", "read the instructions from PATH")
		agent = fs.String("agent", "", "suggest this agent instead of a provider model")
		provider = fs.String("provider", "", "suggest this provider")
		model = fs.String("model", "", "suggest this model")
		effort = fs.String("effort", "", "reasoning effort for a provider model")
		upstream = fs.String("upstream", "", "aggregator upstream for a provider model")
		updatedAt = fs.String("updated-at", "", "RFC3339 version the edit is based on")
		addr = fs.String("addr", "", "running server address for custom-option checks")
		requireOptions = fs.Bool("require-options", false, "refuse the write unless live validation finds no invalid option pick")
		noOptionsCheck = fs.Bool("no-options-check", false, "skip custom-option validation")
		learnedStyle = fs.Bool("learned-style", false, "receive the learned style block")
		noLearnedStyle = fs.Bool("no-learned-style", false, "stop receiving the learned style block")
		fs.Func("agent-option", "agent session option pick key=value (repeatable)", func(s string) error {
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" {
				return fmt.Errorf("agent option wants key=value, not %q", s)
			}
			options = append(options, valueobject.ConfigSelection{ID: k, Value: v})
			return nil
		})
	case "delete":
		yes = fs.Bool("yes", false, "confirm the deletion")
	case "reset":
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	need := map[string]int{"list": 0, "show": 1, "create": 0, "edit": 1, "delete": 1, "reset": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: persona %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, personaUsage)
		return 2
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	// Everything below validates usage before storage opens, so a typo
	// never takes the lease.
	var instrText string
	if op == "create" || op == "edit" {
		if visited["instructions"] && visited["instructions-file"] {
			fmt.Fprintln(stderr, CLIName+": --instructions and --instructions-file are mutually exclusive")
			return 2
		}
		switch {
		case visited["instructions-file"]:
			raw, err := os.ReadFile(*instructionsFile)
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			instrText = string(raw)
		case visited["instructions"]:
			instrText = *instructions
		}
		if op == "create" && !visited["name"] {
			fmt.Fprintln(stderr, CLIName+": persona create needs --name")
			return 2
		}
		if *requireOptions && *noOptionsCheck {
			fmt.Fprintln(stderr, CLIName+": --require-options and --no-options-check are mutually exclusive")
			return 2
		}
		if *learnedStyle && *noLearnedStyle {
			fmt.Fprintln(stderr, CLIName+": --learned-style and --no-learned-style are mutually exclusive")
			return 2
		}
	}
	var updatedAtTime time.Time
	if visited["updated-at"] {
		t, err := time.Parse(time.RFC3339, *updatedAt)
		if err != nil {
			fmt.Fprintf(stderr, "%s: --updated-at wants RFC3339, not %q\n", CLIName, *updatedAt)
			return 2
		}
		updatedAtTime = t
	}
	if op == "delete" && !*yes {
		fmt.Fprintln(stderr, CLIName+": persona delete needs --yes")
		return 2
	}

	app, done, code := openPersonas(stderr)
	if code != 0 {
		return code
	}
	defer done()
	ctx := context.Background()

	switch op {
	case "list":
		views, err := app.List(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			return printPersonaJSON(stdout, stderr, views)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSOURCE\tMODEL\tUPDATED")
		for _, v := range views {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.ID, cliterm.Sanitize(v.Name), personaSource(v),
				cliterm.Sanitize(personaModel(v)), personaUpdated(v))
		}
		_ = tw.Flush()
		return 0
	case "show":
		v, err := resolvePersona(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			return printPersonaJSON(stdout, stderr, v)
		}
		fmt.Fprintf(stdout, "id:          %s\n", v.ID)
		fmt.Fprintf(stdout, "name:        %s\n", cliterm.Sanitize(v.Name))
		fmt.Fprintf(stdout, "icon:        %s\n", v.Icon)
		fmt.Fprintf(stdout, "description: %s\n", cliterm.Sanitize(v.Description))
		fmt.Fprintf(stdout, "source:      %s\n", personaSource(v))
		fmt.Fprintf(stdout, "model:       %s\n", cliterm.Sanitize(personaModel(v)))
		if v.Effort != "" {
			fmt.Fprintf(stdout, "effort:      %s\n", v.Effort)
		}
		if v.Upstream != "" {
			fmt.Fprintf(stdout, "upstream:    %s\n", cliterm.Sanitize(v.Upstream))
		}
		if len(v.AgentOptions) > 0 {
			pairs := make([]string, len(v.AgentOptions))
			for i, o := range v.AgentOptions {
				pairs[i] = o.ID + "=" + o.Value
			}
			fmt.Fprintf(stdout, "agent options: %s\n", cliterm.Sanitize(strings.Join(pairs, " ")))
		}
		fmt.Fprintf(stdout, "updated:     %s\n", personaUpdated(v))
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, cliterm.Sanitize(v.Instructions))
		if v.Instructions != "" && !strings.HasSuffix(v.Instructions, "\n") {
			fmt.Fprintln(stdout)
		}
		return 0
	case "create":
		in := apppersona.Input{
			Name: *name, Icon: *icon, Description: *description, Instructions: instrText,
			AgentID: *agent, ProviderID: *provider, ModelID: *model,
			Effort: *effort, Upstream: *upstream, AgentOptions: options,
			LearnedStyle: *learnedStyle,
		}
		if !*noOptionsCheck && !optionsCheck(stderr, *addr, *requireOptions, personaOptionsTargets(in, true)...) {
			return 1
		}
		v, err := app.Create(ctx, in)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "persona %s created\n", v.ID)
		return 0
	case "edit":
		v, err := resolvePersona(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		// The stored view is the base: an omitted flag never clears a
		// field, and UpdatedAt carries the version this edit read so a
		// persona moved elsewhere answers 409.
		in := apppersona.Input{
			Name: v.Name, Icon: v.Icon, Description: v.Description, Instructions: v.Instructions,
			AgentID: v.AgentID, ProviderID: v.ProviderID, ModelID: v.ModelID,
			Effort: v.Effort, Upstream: v.Upstream,
			AgentOptions: v.AgentOptions, LearnedStyle: v.LearnedStyle, UpdatedAt: v.UpdatedAt,
		}
		for f := range visited {
			switch f {
			case "name":
				in.Name = *name
			case "icon":
				in.Icon = *icon
			case "description":
				in.Description = *description
			case "instructions", "instructions-file":
				in.Instructions = instrText
			case "agent":
				in.AgentID = *agent
			case "provider":
				in.ProviderID = *provider
			case "model":
				in.ModelID = *model
			case "effort":
				in.Effort = *effort
			case "upstream":
				in.Upstream = *upstream
			case "agent-option":
				in.AgentOptions = options
			case "updated-at":
				in.UpdatedAt = updatedAtTime
			case "learned-style":
				in.LearnedStyle = true
			case "no-learned-style":
				in.LearnedStyle = false
			}
		}
		if !*noOptionsCheck && !optionsCheck(stderr, *addr, *requireOptions,
			personaOptionsTargets(in, visited["agent-option"] || visited["agent"] || visited["model"])...) {
			return 1
		}
		updated, err := app.Update(ctx, v.ID, in)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "persona %s updated\n", updated.ID)
		return 0
	case "delete":
		v, err := resolvePersona(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if err := app.Delete(ctx, v.ID); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "persona %s deleted\n", v.ID)
		return 0
	case "reset":
		v, err := resolvePersona(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		r, err := app.Reset(ctx, v.ID)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "persona %s reset\n", r.ID)
		return 0
	}
	return 2
}

// openPersonas wires the persona use case over local storage — the same
// slice password.go opens for auth: config, storage lease, migrated
// store. The returned func closes the store before the lease.
func openPersonas(stderr io.Writer) (*apppersona.App, func(), int) {
	cfg, _, err := LoadConfig(false)
	if err != nil {
		printErr(stderr, err)
		return nil, nil, 1
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		printErr(stderr, err)
		return nil, nil, 1
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(cfg.Storage.Dir, "nusashell.db"), migration.Files)
	if err != nil {
		_ = lease.Close()
		printErr(stderr, err)
		return nil, nil, 1
	}
	// The agent catalog store is read-only here — a create's model check
	// never writes one — so it opens without the secret store.
	agentCatalogs := repoagent.New(filepath.Join(cfg.Storage.Dir, "agents"), nil)
	return apppersona.New(repopersona.New(db), agentCatalogs), func() {
		_ = db.Close()
		_ = lease.Close()
	}, 0
}

// personaOptionsTargets names the agent binding whose options this write
// sets. An edit that leaves the agent binding and its option list untouched
// does not revalidate stored picks — its contract is that omitted flags do
// not move.
func personaOptionsTargets(in apppersona.Input, setting bool) []optionsTarget {
	if !setting {
		return nil
	}
	id := strings.TrimSpace(in.AgentID)
	if id == "" {
		return nil
	}
	// A bracketed agent model id carries no session picks anymore — the
	// runtime resolves split and member ids itself (#285 design B) — so the
	// only options to validate are the explicit list.
	return []optionsTarget{agentOptionsTarget("agent "+id, id, strings.TrimSpace(in.ModelID), in.AgentOptions)}
}

// resolvePersona finds one persona by exact id, then by case-insensitive
// name over the stored list — there is no Get on the app's read side.
func resolvePersona(ctx context.Context, app *apppersona.App, ref string) (apppersona.View, error) {
	views, err := app.List(ctx)
	if err != nil {
		return apppersona.View{}, err
	}
	var byName []apppersona.View
	for _, v := range views {
		if v.ID == ref {
			return v, nil
		}
		if strings.EqualFold(v.Name, ref) {
			byName = append(byName, v)
		}
	}
	switch len(byName) {
	case 0:
		return apppersona.View{}, fmt.Errorf("no persona named %q", ref)
	case 1:
		return byName[0], nil
	}
	ids := make([]string, len(byName))
	for i, v := range byName {
		ids[i] = v.ID
	}
	return apppersona.View{}, fmt.Errorf("persona name %q matches more than one: %s", ref, strings.Join(ids, ", "))
}

func printPersonaJSON(stdout, stderr io.Writer, v any) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// personaSource is the list's SOURCE column: shipped built-ins read
// "builtin", a rewritten one "builtin (modified)", an owner-made "own".
func personaSource(v apppersona.View) string {
	switch {
	case !v.Builtin:
		return "own"
	case v.Modified:
		return "builtin (modified)"
	default:
		return "builtin"
	}
}

// personaModel renders the suggested binding the way `model` names one:
// agent:<id>[/<reported model>] or <provider>/<model>; — when none.
func personaModel(v apppersona.View) string {
	if enum.RuntimeOfBinding(v.AgentID, "") == enum.RuntimeAgent {
		if v.ModelID != "" {
			return "agent:" + v.AgentID + "/" + v.ModelID
		}
		return "agent:" + v.AgentID
	}
	var parts []string
	if v.ProviderID != "" {
		parts = append(parts, v.ProviderID)
	}
	if v.ModelID != "" {
		parts = append(parts, v.ModelID)
	}
	if len(parts) > 0 {
		return strings.Join(parts, "/")
	}
	return "—"
}

func personaUpdated(v apppersona.View) string {
	if v.UpdatedAt.IsZero() {
		return "—"
	}
	return v.UpdatedAt.Local().Format("2006-01-02 15:04")
}

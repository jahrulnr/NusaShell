package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	appfusion "github.com/jahrulnr/nusashell/application/fusion"
	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

const fusionUsage = `usage: ` + CLIName + ` fusion <command> [flags]

Fusions — a lead and one sidekick paired in a thread — in local storage.
These commands manage the definitions only: no room is created, linked,
or deleted here, and rooms pick a fusion separately. Pairing is one
level deep by design — a sidekick thread cannot lead a fusion
(ErrSideLeads).

  list [--json]                 every fusion: id, name, lead, sidekick, critic, updated
  show <id|name> [--json]       one fusion in full
  create [flags]                a new fusion (--name is required)
  edit <id|name> [flags]        change fields; only the flags given move
  delete <id|name> --yes        remove a fusion definition

Side flags (create/edit), the same set for --lead- and --sidekick-:
  --agent ID        the side runs this agent
  --provider ID     the side runs this provider
  --model ID        the side's model — the agent's reported model, or the
                    provider's model id (a provider side needs both)
  --effort E        reasoning effort — provider sides only
  --option key=value  agent session option, repeatable — agent sides only;
                    empty --lead-option=/--sidekick-option= clears that list

Critic flags (create/edit), the same set with a --critic- prefix:
  --critic-agent ID, --critic-provider ID, --critic-model ID,
  --critic-effort E, --critic-option key=value
  --critic-room new|reuse   what the critic keeps between reviews: new
                    (default) empties its room before each one, reuse
                    keeps them
  --no-critic       remove the critic (edit only)

The critic is optional: it reviews the lead's plan and the finished change, and reports. --no-critic removes it (edit only).

A side is an agent xor a provider model, never both and never neither;
the domain refuses anything else. The fusion owns the sides' settings:
every turn of a side runs with them. On edit an omitted flag keeps the
stored value — pass an empty scalar side flag to clear it, and empty
--lead-option=/--sidekick-option= to clear a side's options; --updated-at
carries the RFC3339 version the edit is based on.

Custom-option checks (create/edit): a running server is asked what the agent
declares; warnings still write, --require-options refuses instead, and
--no-options-check skips the check. --addr HOST:PORT overrides the configured
server address.
`

// Fusion is the `nusashell fusion` handler: fusion-definition CRUD over
// local storage, the way `persona` reaches its use case — config, storage
// lease, migrated store, no server.
func Fusion(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = stdin // fusion prompts for nothing; the signature matches the mux
	if len(args) == 0 {
		fmt.Fprint(stderr, fusionUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, fusionUsage)
		return 0
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "create", "edit", "delete":
	default:
		fmt.Fprintf(stderr, "%s: unknown fusion command %q\n", CLIName, op)
		fmt.Fprint(stderr, fusionUsage)
		return 2
	}

	fs := flag.NewFlagSet("fusion "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, fusionUsage) }
	var asJSON, yes *bool
	var name, description, updatedAt, addr *string
	var requireOptions, noOptionsCheck *bool
	var leadAgent, leadProvider, leadModel, leadEffort *string
	var sidekickAgent, sidekickProvider, sidekickModel, sidekickEffort *string
	var criticAgent, criticProvider, criticModel, criticEffort, criticRoom *string
	var leadOptions, sidekickOptions, criticOptions valueobject.ConfigSelections
	switch op {
	case "list", "show":
		asJSON = fs.Bool("json", false, "print the views as JSON")
	case "create", "edit":
		name = fs.String("name", "", "the fusion's display name")
		description = fs.String("description", "", "one-line summary")
		leadAgent = fs.String("lead-agent", "", "lead runs this agent")
		leadProvider = fs.String("lead-provider", "", "lead runs this provider")
		leadModel = fs.String("lead-model", "", "lead's model id")
		leadEffort = fs.String("lead-effort", "", "lead reasoning effort (provider side)")
		sidekickAgent = fs.String("sidekick-agent", "", "sidekick runs this agent")
		sidekickProvider = fs.String("sidekick-provider", "", "sidekick runs this provider")
		sidekickModel = fs.String("sidekick-model", "", "sidekick's model id")
		sidekickEffort = fs.String("sidekick-effort", "", "sidekick reasoning effort (provider side)")
		criticAgent = fs.String("critic-agent", "", "critic runs this agent")
		criticProvider = fs.String("critic-provider", "", "critic runs this provider")
		criticModel = fs.String("critic-model", "", "critic's model id")
		criticEffort = fs.String("critic-effort", "", "critic reasoning effort (provider side)")
		criticRoom = fs.String("critic-room", "", "what the critic keeps between reviews: new or reuse")
		if op == "edit" {
			fs.Bool("no-critic", false, "remove the critic")
		}
		updatedAt = fs.String("updated-at", "", "RFC3339 version the edit is based on")
		addr = fs.String("addr", "", "running server address for custom-option checks")
		requireOptions = fs.Bool("require-options", false, "refuse the write unless live validation finds no invalid option pick")
		noOptionsCheck = fs.Bool("no-options-check", false, "skip custom-option validation")
		fs.Func("lead-option", "lead agent session option key=value (repeatable; empty clears the list)", func(s string) error {
			if s == "" {
				leadOptions = nil
				return nil
			}
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" {
				return fmt.Errorf("lead option wants key=value, not %q", s)
			}
			leadOptions = append(leadOptions, valueobject.ConfigSelection{ID: k, Value: v})
			return nil
		})
		fs.Func("sidekick-option", "sidekick agent session option key=value (repeatable; empty clears the list)", func(s string) error {
			if s == "" {
				sidekickOptions = nil
				return nil
			}
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" {
				return fmt.Errorf("sidekick option wants key=value, not %q", s)
			}
			sidekickOptions = append(sidekickOptions, valueobject.ConfigSelection{ID: k, Value: v})
			return nil
		})
		fs.Func("critic-option", "critic agent session option key=value (repeatable; empty clears the list)", func(s string) error {
			if s == "" {
				criticOptions = nil
				return nil
			}
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" {
				return fmt.Errorf("critic option wants key=value, not %q", s)
			}
			criticOptions = append(criticOptions, valueobject.ConfigSelection{ID: k, Value: v})
			return nil
		})
	case "delete":
		yes = fs.Bool("yes", false, "confirm the deletion")
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	need := map[string]int{"list": 0, "show": 1, "create": 0, "edit": 1, "delete": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: fusion %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, fusionUsage)
		return 2
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	// Everything below validates usage before storage opens, so a typo
	// never takes the lease.
	if op == "create" && !visited["name"] {
		fmt.Fprintln(stderr, CLIName+": fusion create needs --name")
		return 2
	}
	if op == "create" && visited["updated-at"] {
		fmt.Fprintln(stderr, CLIName+": fusion create does not take --updated-at")
		return 2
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
	if op == "create" || op == "edit" {
		if *requireOptions && *noOptionsCheck {
			fmt.Fprintln(stderr, CLIName+": --require-options and --no-options-check are mutually exclusive")
			return 2
		}
	}
	// --no-critic is the whole edit of that side; setting fields beside it
	// would be ambiguous about which wins.
	if visited["no-critic"] && (visited["critic-agent"] || visited["critic-provider"] || visited["critic-model"] ||
		visited["critic-effort"] || visited["critic-option"] || visited["critic-room"]) {
		fmt.Fprintln(stderr, CLIName+": --no-critic cannot be combined with another --critic-* flag")
		return 2
	}
	if visited["critic-room"] {
		if _, ok := enum.ParseCriticRoom(*criticRoom); !ok {
			fmt.Fprintf(stderr, "%s: --critic-room wants new or reuse, not %q\n", CLIName, *criticRoom)
			return 2
		}
	}
	if op == "delete" && !*yes {
		fmt.Fprintln(stderr, CLIName+": fusion delete needs --yes")
		return 2
	}

	app, done, code := openFusions(stderr)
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
			return printFusionJSON(stdout, stderr, views)
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tLEAD\tSIDEKICK\tCRITIC\tUPDATED")
		for _, v := range views {
			critic := "—"
			if v.Critic != nil {
				critic = fusionBinding(*v.Critic)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", v.ID, cliterm.Sanitize(v.Name),
				cliterm.Sanitize(fusionBinding(v.Lead)), cliterm.Sanitize(fusionBinding(v.Sidekick)),
				cliterm.Sanitize(critic), fusionUpdated(v))
		}
		_ = tw.Flush()
		return 0
	case "show":
		v, err := resolveFusion(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			return printFusionJSON(stdout, stderr, v)
		}
		fmt.Fprintf(stdout, "%-18s%s\n", "id:", v.ID)
		fmt.Fprintf(stdout, "%-18s%s\n", "name:", cliterm.Sanitize(v.Name))
		fmt.Fprintf(stdout, "%-18s%s\n", "description:", cliterm.Sanitize(v.Description))
		fmt.Fprintf(stdout, "%-18s%s\n", "lead:", cliterm.Sanitize(fusionBinding(v.Lead)))
		fmt.Fprintf(stdout, "%-18s%s\n", "sidekick:", cliterm.Sanitize(fusionBinding(v.Sidekick)))
		if v.Lead.Effort != "" {
			fmt.Fprintf(stdout, "%-18s%s\n", "lead effort:", v.Lead.Effort)
		}
		if len(v.Lead.Options) > 0 {
			fmt.Fprintf(stdout, "%-18s%s\n", "lead options:", cliterm.Sanitize(fusionOptions(v.Lead.Options)))
		}
		if v.Sidekick.Effort != "" {
			fmt.Fprintf(stdout, "%-18s%s\n", "sidekick effort:", v.Sidekick.Effort)
		}
		if len(v.Sidekick.Options) > 0 {
			fmt.Fprintf(stdout, "%-18s%s\n", "sidekick options:", cliterm.Sanitize(fusionOptions(v.Sidekick.Options)))
		}
		if v.Critic != nil {
			fmt.Fprintf(stdout, "%-18s%s\n", "critic:", cliterm.Sanitize(fusionBinding(*v.Critic)))
			if v.Critic.Effort != "" {
				fmt.Fprintf(stdout, "%-18s%s\n", "critic effort:", v.Critic.Effort)
			}
			if len(v.Critic.Options) > 0 {
				fmt.Fprintf(stdout, "%-18s%s\n", "critic options:", cliterm.Sanitize(fusionOptions(v.Critic.Options)))
			}
			fmt.Fprintf(stdout, "%-18s%s\n", "critic room:", v.CriticRoom)
		}
		fmt.Fprintf(stdout, "%-18s%s\n", "updated:", fusionUpdated(v))
		return 0
	case "create":
		in := appfusion.Input{
			Name:        *name,
			Description: *description,
			Lead: appfusion.Side{
				AgentID: *leadAgent, ProviderID: *leadProvider, ModelID: *leadModel,
				Effort: *leadEffort, Options: leadOptions,
			},
			Sidekick: appfusion.Side{
				AgentID: *sidekickAgent, ProviderID: *sidekickProvider, ModelID: *sidekickModel,
				Effort: *sidekickEffort, Options: sidekickOptions,
			},
		}
		if visited["critic-agent"] || visited["critic-provider"] || visited["critic-model"] ||
			visited["critic-effort"] || visited["critic-option"] {
			in.Critic = &appfusion.Side{
				AgentID: *criticAgent, ProviderID: *criticProvider, ModelID: *criticModel,
				Effort: *criticEffort, Options: criticOptions,
			}
		}
		if visited["critic-room"] {
			in.CriticRoom = *criticRoom
		}
		if !*noOptionsCheck && !optionsCheck(stderr, *addr, *requireOptions, fusionOptionsTargets(in, true, true, in.Critic != nil)...) {
			return 1
		}
		v, err := app.Create(ctx, in)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "fusion %s created\n", v.ID)
		fmt.Fprintf(stdout, "%-18s%s\n", "lead:", cliterm.Sanitize(fusionBinding(v.Lead)))
		fmt.Fprintf(stdout, "%-18s%s\n", "sidekick:", cliterm.Sanitize(fusionBinding(v.Sidekick)))
		if v.Critic != nil {
			fmt.Fprintf(stdout, "%-18s%s\n", "critic:", cliterm.Sanitize(fusionBinding(*v.Critic)))
			fmt.Fprintf(stdout, "%-18s%s\n", "critic room:", v.CriticRoom)
		}
		return 0
	case "edit":
		v, err := resolveFusion(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		// The stored view is the base: an omitted flag never clears a
		// field, and UpdatedAt carries the version this edit read so a
		// fusion moved elsewhere answers 409. The wait settings have no
		// flags yet; they ride the stored values so an edit never resets
		// them to the defaults. CriticRoom rides too: the app's apply
		// defaults an absent field to "new", so an edit that does not name
		// it would silently reset a stored "reuse".
		waitTarget, waitUnlimited := v.WaitTargetMinutes, v.WaitUnlimitedWithProgress
		var critic *appfusion.Side
		if v.Critic != nil {
			c := *v.Critic
			critic = &c
		}
		in := appfusion.Input{
			Name: v.Name, Description: v.Description,
			Lead: v.Lead, Sidekick: v.Sidekick, Critic: critic, UpdatedAt: v.UpdatedAt,
			CriticRoom:                v.CriticRoom,
			WaitTargetMinutes:         &waitTarget,
			WaitUnlimitedWithProgress: &waitUnlimited,
		}
		criticSide := func() *appfusion.Side {
			if in.Critic == nil {
				in.Critic = &appfusion.Side{}
			}
			return in.Critic
		}
		for f := range visited {
			switch f {
			case "name":
				in.Name = *name
			case "description":
				in.Description = *description
			case "lead-agent":
				in.Lead.AgentID = *leadAgent
			case "lead-provider":
				in.Lead.ProviderID = *leadProvider
			case "lead-model":
				in.Lead.ModelID = *leadModel
			case "lead-effort":
				in.Lead.Effort = *leadEffort
			case "lead-option":
				in.Lead.Options = leadOptions
			case "sidekick-agent":
				in.Sidekick.AgentID = *sidekickAgent
			case "sidekick-provider":
				in.Sidekick.ProviderID = *sidekickProvider
			case "sidekick-model":
				in.Sidekick.ModelID = *sidekickModel
			case "sidekick-effort":
				in.Sidekick.Effort = *sidekickEffort
			case "sidekick-option":
				in.Sidekick.Options = sidekickOptions
			case "critic-agent":
				criticSide().AgentID = *criticAgent
			case "critic-provider":
				criticSide().ProviderID = *criticProvider
			case "critic-model":
				criticSide().ModelID = *criticModel
			case "critic-effort":
				criticSide().Effort = *criticEffort
			case "critic-option":
				criticSide().Options = criticOptions
			case "critic-room":
				in.CriticRoom = *criticRoom
			case "no-critic":
				in.Critic = nil
			case "updated-at":
				in.UpdatedAt = updatedAtTime
			}
		}
		if !*noOptionsCheck && !optionsCheck(stderr, *addr, *requireOptions,
			fusionOptionsTargets(in,
				visited["lead-option"] || visited["lead-agent"] || visited["lead-model"],
				visited["sidekick-option"] || visited["sidekick-agent"] || visited["sidekick-model"],
				visited["critic-option"] || visited["critic-agent"] || visited["critic-model"])...) {
			return 1
		}
		updated, err := app.Update(ctx, v.ID, in)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "fusion %s updated\n", updated.ID)
		return 0
	case "delete":
		v, err := resolveFusion(ctx, app, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if err := app.Delete(ctx, v.ID); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "fusion %s deleted; only the definition was removed — a room on it runs on its lead alone from the next turn; its sidekick and critic threads leave the thread list then and stay available for that lead to read or export for 24 hours before cleanup\n", v.ID)
		return 0
	}
	return 2
}

// openFusions wires the fusion use case over local storage — the same
// slice persona.go opens: config, storage lease, migrated store. The
// returned func closes the store before the lease.
func openFusions(stderr io.Writer) (*appfusion.App, func(), int) {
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
	return appfusion.New(repofusion.New(db), nil, nil), func() {
		_ = db.Close()
		_ = lease.Close()
	}, 0
}

// fusionOptionsTargets names every agent side whose options this write
// sets. An edit that leaves a side's binding and option list untouched does
// not revalidate that side's stored picks — its contract is that omitted
// flags do not move.
func fusionOptionsTargets(in appfusion.Input, setLead, setSidekick, setCritic bool) []optionsTarget {
	var out []optionsTarget
	if setLead {
		if id := strings.TrimSpace(in.Lead.AgentID); id != "" {
			out = append(out, agentOptionsTarget("lead agent "+id, id, strings.TrimSpace(in.Lead.ModelID), fusionAgentPicks(in.Lead)))
		}
	}
	if setSidekick {
		if id := strings.TrimSpace(in.Sidekick.AgentID); id != "" {
			out = append(out, agentOptionsTarget("sidekick agent "+id, id, strings.TrimSpace(in.Sidekick.ModelID), fusionAgentPicks(in.Sidekick)))
		}
	}
	if setCritic && in.Critic != nil {
		if id := strings.TrimSpace(in.Critic.AgentID); id != "" {
			out = append(out, agentOptionsTarget("critic agent "+id, id, strings.TrimSpace(in.Critic.ModelID), fusionAgentPicks(*in.Critic)))
		}
	}
	return out
}

// fusionAgentPicks reads the side through the same domain constructor the
// write uses, so options embedded in a composite model are validated in the
// merged list — with the explicit side options winning the same id. When the
// side is malformed the write will fail anyway; validate the explicit list
// rather than hiding that failure behind a probe error.
func fusionAgentPicks(side appfusion.Side) valueobject.ConfigSelections {
	b, err := valueobject.NewAgentBinding(strings.TrimSpace(side.AgentID), strings.TrimSpace(side.ModelID))
	if err != nil {
		return side.Options
	}
	domainSide, err := valueobject.NewFusionSide(b, "", side.Options)
	if err != nil {
		return side.Options
	}
	return domainSide.Options()
}

// resolveFusion finds one fusion by exact id, then by case-insensitive
// name over the stored list — the app has no Get on its read side.
func resolveFusion(ctx context.Context, app *appfusion.App, ref string) (appfusion.View, error) {
	views, err := app.List(ctx)
	if err != nil {
		return appfusion.View{}, err
	}
	var byName []appfusion.View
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
		return appfusion.View{}, fmt.Errorf("no fusion named %q", ref)
	case 1:
		return byName[0], nil
	}
	ids := make([]string, len(byName))
	for i, v := range byName {
		ids[i] = v.ID
	}
	return appfusion.View{}, fmt.Errorf("fusion name %q matches more than one: %s", ref, strings.Join(ids, ", "))
}

func printFusionJSON(stdout, stderr io.Writer, v any) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// fusionBinding renders one side the way `model` names a binding:
// agent:<id>[/<reported model>] or <provider>/<model>; — when none. The
// runtime kind is the domain's derivation — a delivery layer never reads
// an empty agent id to decide behavior.
func fusionBinding(s appfusion.Side) string {
	if enum.RuntimeOfBinding(s.AgentID, "") == enum.RuntimeAgent {
		if s.ModelID != "" {
			return "agent:" + s.AgentID + "/" + s.ModelID
		}
		return "agent:" + s.AgentID
	}
	var parts []string
	if s.ProviderID != "" {
		parts = append(parts, s.ProviderID)
	}
	if s.ModelID != "" {
		parts = append(parts, s.ModelID)
	}
	if len(parts) > 0 {
		return strings.Join(parts, "/")
	}
	return "—"
}

// fusionOptions renders a side's session options as key=value pairs.
func fusionOptions(opts []valueobject.ConfigSelection) string {
	pairs := make([]string, len(opts))
	for i, o := range opts {
		pairs[i] = o.ID + "=" + o.Value
	}
	return strings.Join(pairs, " ")
}

func fusionUpdated(v appfusion.View) string {
	if v.UpdatedAt.IsZero() {
		return "—"
	}
	return v.UpdatedAt.Local().Format("2006-01-02 15:04")
}

package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// EnvironmentDriver is the per-conversation capability bundle. Tool and
// provider adapters inside one driver must resolve the same workspace; the
// application never mixes ports from different registered environments.
type EnvironmentDriver interface {
	Workspace() drepo.Workspace
	// Skills is the skill catalog this environment answers for: the local
	// roots plus, on another machine, that workspace's own .agents/skills.
	// Callers pass the turn's WorkspaceDir; the catalog knows which machine
	// that path is on. Nil means the environment has no catalog.
	Skills() drepo.Skills
	// FallbackRoot is the working directory a turn reports and executes
	// in when the room binds no workspace — "" means unset.
	FallbackRoot() string
	// Machine names the machine this environment is on, "" for this one.
	Machine() string
	// Contained reports that the machine is a container NusaShell keeps.
	Contained() bool
	// MachineSystem names what that machine runs ("Linux x86_64",
	// "Windows AMD64"), "" while no connection has learned it.
	MachineSystem() string
	TextService(enum.Style) (dservice.TextModelService, bool)
	Tool(string) (dservice.Tool, bool)
	ToolSchemas() []valueobject.ToolSchema
	// CoreToolSchemas is the fixed half of ToolSchemas — the schemas the
	// driver's Tools map owns, without the reloadable Extra catalog. A
	// room declares these on the wire; the deferred half reaches the
	// model through mcp_search/mcp_call instead, so tools[] stays stable
	// while external MCP servers come and go.
	CoreToolSchemas() []valueobject.ToolSchema
	// DeferredTools is the reloadable half: the Extra catalog minus names
	// the fixed Tools already own (a fixed tool wins a clash), sorted by
	// name. It is the set mcp_search advertises and mcp_call may run.
	DeferredTools() []dservice.Tool
	// ToolContexts renders the system-owned context records a turn
	// persists before each provider call — the enabled, system-callable
	// tool snapshots, each under its real tool name. skip names the slots
	// the access policy denied this turn: their tool is not executed at
	// all, so a denied record costs neither its probe nor its build.
	ToolContexts(ctx context.Context, skip map[string]bool) ([]ToolContext, error)
}

// ToolContext is one environment-rendered record for the pre-call
// discovery phase. The driver owns what it produces; the turn persists it
// verbatim as a harness reminder. Dedup, when set, normalizes both
// the newest announced baseline and this render before the
// unchanged-record comparison so volatile fields (a rendered timestamp)
// never trigger a re-record — Output always persists at full fidelity.
// Delta and DeltaName carry the producer's delta declaration; the
// application owns the cadence.
type ToolContext struct {
	Name   string
	Input  string
	Output string
	Dedup  func(string) string
	// Delta and DeltaName carry a DeltaHydration declaration; see there.
	Delta     func(baseline, current string) (notice string, changed, ok bool)
	DeltaName string
}

// ToolDeduper is the optional contract a tool implements when its output
// carries volatile fields (a rendered timestamp, a random suffix):
// DedupKey strips them so the hydration record dedups on semantic
// content. Tools whose render is per-pass stable need no method — their
// records dedup on the verbatim output.
type ToolDeduper interface {
	DedupKey(output string) string
}

// DeltaHydration is the optional contract a tool implements when its
// pre-call record is a baseline the model keeps for the live tail. The
// application writes the full render only while the announced baseline
// for this binding is missing (first chat, after a fold, after a rebind);
// while one stands it persists only what changed since it, under
// DeltaRecordName — a name no callable tool owns, so the model never reads
// the notice as its own call to the tool. The tool owns the diff format;
// the application owns the cadence.
type DeltaHydration interface {
	// HydrationDelta compares the baseline output with this render. ok is
	// false when the two cannot be compared (an error text, an unknown
	// shape): the application then writes the full render as a new
	// baseline. changed reports whether anything the model reads differs;
	// notice is the rendered change document, cumulative against the
	// baseline, rendered even when changed is false.
	HydrationDelta(baseline, current string) (notice string, changed, ok bool)
	DeltaRecordName() string
}

// EnvironmentBundle is the basic driver built from injected ports. Backends
// may implement EnvironmentDriver directly when they need custom lifecycle.
type EnvironmentBundle struct {
	WorkspaceStore drepo.Workspace
	// DefaultRoot feeds FallbackRoot — the directory a room with no bound
	// workspace resolves file tools and exec against. Each delivery picks
	// it: serve passes the owner's home.
	DefaultRoot string
	// MachineName is set when the bundle's workspace and commands are on
	// another machine.
	MachineName string
	// Container says that machine is a container NusaShell keeps.
	Container bool
	// System answers MachineSystem; nil means not known.
	System   func() string
	Services map[enum.Style]dservice.TextModelService
	Tools    map[string]dservice.Tool
	// Extra offers tools that change while the server runs (the owner's
	// MCP servers); nil means none. A fixed tool wins a name clash.
	Extra ToolSource
	// SkillCatalog is the catalog Skills answers; nil means none.
	SkillCatalog drepo.Skills
}

// ToolSource is a changing set of tools, safe for concurrent use.
type ToolSource interface {
	Tool(name string) (dservice.Tool, bool)
	Tools() []dservice.Tool
}

func (b EnvironmentBundle) Workspace() drepo.Workspace { return b.WorkspaceStore }

func (b EnvironmentBundle) Skills() drepo.Skills { return b.SkillCatalog }

// FallbackRoot reports the driver's default working directory — "" when the
// composition wired none.
func (b EnvironmentBundle) FallbackRoot() string { return b.DefaultRoot }

func (b EnvironmentBundle) Machine() string { return b.MachineName }

func (b EnvironmentBundle) Contained() bool { return b.Container }

func (b EnvironmentBundle) MachineSystem() string {
	if b.System == nil {
		return ""
	}
	return b.System()
}

func (b EnvironmentBundle) TextService(style enum.Style) (dservice.TextModelService, bool) {
	s, ok := b.Services[style]
	return s, ok
}

func (b EnvironmentBundle) Tool(name string) (dservice.Tool, bool) {
	if t, ok := b.Tools[name]; ok {
		return t, true
	}
	if b.Extra != nil {
		return b.Extra.Tool(name)
	}
	return nil, false
}

func (b EnvironmentBundle) ToolSchemas() []valueobject.ToolSchema {
	schemas := b.CoreToolSchemas()
	for _, tool := range b.DeferredTools() {
		schemas = append(schemas, tool.Schema())
	}
	slices.SortFunc(schemas, func(a, b valueobject.ToolSchema) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return schemas
}

// CoreToolSchemas lists only the fixed Tools map's schemas, sorted by
// name — the same relative order ToolSchemas gave them.
func (b EnvironmentBundle) CoreToolSchemas() []valueobject.ToolSchema {
	schemas := make([]valueobject.ToolSchema, 0, len(b.Tools))
	for _, tool := range b.Tools {
		schemas = append(schemas, tool.Schema())
	}
	slices.SortFunc(schemas, func(a, b valueobject.ToolSchema) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return schemas
}

// DeferredTools lists the Extra catalog minus names the fixed Tools map
// already owns — the same clash rule ToolSchemas applies — sorted by
// schema name so every consumer sees one deterministic order.
func (b EnvironmentBundle) DeferredTools() []dservice.Tool {
	if b.Extra == nil {
		return nil
	}
	out := make([]dservice.Tool, 0)
	for _, tool := range b.Extra.Tools() {
		if _, fixed := b.Tools[tool.Schema().Name()]; !fixed {
			out = append(out, tool)
		}
	}
	slices.SortFunc(out, func(a, b dservice.Tool) int {
		return strings.Compare(a.Schema().Name(), b.Schema().Name())
	})
	return out
}

// ToolContexts executes every system-callable tool against the turn's
// workspace and returns one record per tool, sorted by name so passes are
// deterministic. Agent-only tools never produce context; a tool that
// errors still returns a record — its output carries the error text, the
// same evidence the model would see from a failed call. A tool
// implementing ToolDeduper attaches its normalizer; a tool implementing
// DeltaHydration marks its record so the job can apply the cadence it
// owns. A name in skip is not executed: the access policy denied that
// slot this turn, and rendering it would still pay the probe and any
// build the record exists to avoid.
func (b EnvironmentBundle) ToolContexts(ctx context.Context, skip map[string]bool) ([]ToolContext, error) {
	names := make([]string, 0, len(b.Tools))
	for name, tool := range b.Tools {
		if tool.Schema().CallableBySystem() && !skip[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	// The input shape every workspace-aware context record shares —
	// path plus extra folders — so records dedup on one key.
	raw, err := json.Marshal(struct {
		Path    string   `json:"path"`
		Folders []string `json:"folders,omitempty"`
	}{Path: dservice.WorkspaceDir(ctx), Folders: dservice.ExtraFolders(ctx)})
	if err != nil {
		return nil, err
	}
	contexts := make([]ToolContext, 0, len(names))
	for _, name := range names {
		id, err := valueobject.NewID("call", "")
		if err != nil {
			return nil, err
		}
		// These calls exist only as tool.Execute arguments — the records
		// they produce persist as harness reminders, never as calls, so
		// the type is never stored.
		call, err := entity.NewToolCall(id.String(), name, string(raw), enum.TooltypeOrigin)
		if err != nil {
			return nil, err
		}
		tool := b.Tools[name]
		// The same seam deadline as the turn's own calls: a hydration tool
		// that hits it is recorded as timed out and hydration continues;
		// only the parent ctx dying aborts the build.
		deadlineCtx, deadlineStop := context.WithTimeout(ctx, toolCallDeadline)
		result, err := tool.Execute(deadlineCtx, call, nil)
		deadlineStop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if deadlineCtx.Err() == context.DeadlineExceeded {
			result.Text = dservice.ToolCallTimeoutText
		} else if err != nil {
			result.Text = ToolFailureText(err)
		}
		record := ToolContext{Name: name, Input: call.Input(), Output: result.Text}
		if deduper, ok := tool.(ToolDeduper); ok {
			record.Dedup = deduper.DedupKey
		}
		if delta, ok := tool.(DeltaHydration); ok {
			record.Delta = delta.HydrationDelta
			record.DeltaName = delta.DeltaRecordName()
		}
		contexts = append(contexts, record)
	}
	return contexts, nil
}

// TurnWorkspace resolves the working directory one turn binds into context:
// the room's bound workspace wins; an empty binding falls back to the
// driver's default root so file tools, exec, and the workspace context
// record all cite the same path.
func TurnWorkspace(conv *aggregate.Conversation, driver EnvironmentDriver) string {
	if dir := conv.Workspace(); dir != "" {
		return dir
	}
	return driver.FallbackRoot()
}

// Environment answers the driver of one binding. A room bound to an SSH
// machine or a container runs on exactly that one or not at all: a missing
// one is an error the owner can act on, never a turn on this machine instead.
func (d Deps) Environment(ctx context.Context, kind enum.Environment, targetID string) (EnvironmentDriver, error) {
	switch kind {
	case enum.EnvironmentSSH:
		return targetEnvironment(ctx, d.SSH, targetID, "ssh_target_missing",
			"this thread runs over SSH but names no machine; pick one for it",
			"the SSH machine this thread runs on was removed; pick another for it")
	case enum.EnvironmentDocker:
		return targetEnvironment(ctx, d.Docker, targetID, "docker_container_missing",
			"this thread works in a container but names none; pick one for it",
			"the container this thread works in was deleted; pick another place for it")
	}
	driver, ok := d.Environments[kind]
	if !ok || driver == nil {
		return nil, apperror.New(400, "conversation environment unavailable", fmt.Errorf("environment %q is not registered", kind))
	}
	return driver, nil
}

func targetEnvironment(ctx context.Context, open func(context.Context, string) (EnvironmentDriver, error), id, code, unnamed, gone string) (EnvironmentDriver, error) {
	if id == "" {
		return nil, apperror.NewCoded(400, code, unnamed, nil)
	}
	if open == nil {
		return nil, apperror.New(400, "conversation environment unavailable", errors.New("no other machines in this build"))
	}
	driver, err := open(ctx, id)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return nil, apperror.NewCoded(400, code, gone, err)
	}
	return driver, err
}

func (d Deps) environment(ctx context.Context, conv *aggregate.Conversation) (EnvironmentDriver, error) {
	return d.Environment(ctx, conv.Environment(), conv.EnvironmentTargetID())
}

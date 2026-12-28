package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
)

// scanRuntimes finds the runtimes a builder's sandboxed exec may run
// (ADR-0019 §7); NusaShell's storage directory is never granted.
var scanRuntimes = func(storageDir string) []toolchain.Runtime {
	return toolchain.Scan(toolchain.LocalHost(storageDir))
}

// skillStagingRoot is where builder rooms work: one private folder per
// room under the storage root, created on demand by the Staging dep.
func skillStagingRoot(storageDir string) string {
	return filepath.Join(storageDir, "skill-staging")
}

// builderExec answers what the host's sandbox can do for a builder room,
// read live on every build and every builder turn. Where the kernel cannot
// confine the network, sandboxed exec is offered only when an owner
// password is set: without one the local API answers unauthenticated, and
// a confined command that reaches it could act as the owner.
func builderExec(auth *appauth.AuthApp) appskill.BuildExec {
	return builderExecProbe(sandbox.Probe, auth.Required)
}

// builderExecProbe is builderExec with the probe and the password check
// injected, so a test covers every branch without a Landlock host.
func builderExecProbe(probe func() sandbox.Capabilities, required func() bool) appskill.BuildExec {
	p := probe()
	switch {
	case !p.Available:
		return appskill.BuildExec{Reason: p.Reason}
	case !p.NetworkConfined && !required():
		return appskill.BuildExec{Reason: "the kernel cannot confine the network and no owner password is set, so a sandboxed command could reach NusaShell's local API; set an owner password to enable exec"}
	default:
		return appskill.BuildExec{Available: true, NetworkConfined: p.NetworkConfined}
	}
}

// resolveBuilderModel answers the provider and model a builder room
// binds: skills.builder.model when set, models.chat otherwise — never an
// agent, because the builder works through the harness tool surface. Both
// empty is an unavailable build, not a silent fallback.
func (e *engine) resolveBuilderModel(ctx context.Context) (string, string, error) {
	c, err := e.liveConfig()
	if err != nil {
		return "", "", err
	}
	r := c.Skills.Builder.Model
	if r.Agent != "" {
		return "", "", fmt.Errorf("skills.builder.model agent %q cannot serve the skill builder: it needs the harness tool surface", r.Agent)
	}
	if r.Provider != "" && r.Model != "" {
		return r.Provider, r.Model, nil
	}
	u := c.Models.Chat
	if u.Agent != "" {
		return "", "", fmt.Errorf("models.chat names agent %q, which cannot serve the skill builder (it needs the harness tool surface) — set skills.builder.model", u.Agent)
	}
	if u.Provider == "" || u.Model == "" {
		return "", "", errors.New("no model for the skill builder: set skills.builder.model or models.chat")
	}
	return u.Provider, u.Model, nil
}

// launchSkillBuild runs the builder room's first turn. The room id was
// minted and the build marker rides the options, so the turn's scope,
// allowlist, and sandbox all resolve through the room itself.
func (e *engine) launchSkillBuild(ctx context.Context, l appskill.BuildLaunch) error {
	_, err := e.conversations.Send(ctx, l.RoomID, l.ProviderID, l.ModelID, l.Message, nil, appjob.SendOptions{
		Origin:        valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "skill_build"},
		SystemPayload: true,
		Title:         l.Title,
		LabelBase:     l.LabelBase,
		Workspace:     l.Workspace,
		Build:         l.Build,
	}, nil)
	return err
}

// buildDeps assembles the one BuildDeps every build entry point shares —
// the HTTP route and the review pass's skill_nominate both start builds
// through it, so staging, model, exec, launch, gate, and log can never
// drift apart.
func (e *engine) buildDeps() appskill.BuildDeps {
	return appskill.BuildDeps{
		Instructions: prompt.UserPrompt("skill-build"),
		Projects:     e.projectRepo,
		Staging: func(roomID string) (string, error) {
			dir := filepath.Join(skillStagingRoot(e.storageDir), roomID)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return "", err
			}
			return dir, nil
		},
		Model: e.resolveBuilderModel,
		Library: func(ctx context.Context) (int, int, error) {
			used, err := appskill.LearnedUse(ctx, e.skills, "")
			if err != nil {
				return 0, 0, err
			}
			return used, e.skillCatalogBudget(), nil
		},
		Exec: func() appskill.BuildExec {
			exec := builderExec(e.auth)
			if exec.Available {
				for _, rt := range scanRuntimes(e.storageDir) {
					exec.Runtimes = append(exec.Runtimes, appskill.BuildRuntime{Name: rt.Name, Command: rt.Command})
				}
			}
			return exec
		},
		Launch:    e.launchSkillBuild,
		NewRoomID: newConversationID,
		Gate:      e.buildGate,
		Log:       slog.Default(),
	}
}

// startSkillBuild is the HTTP boundary's one call into the use case.
func (e *engine) startSkillBuild(ctx context.Context, req appskill.BuildRequest) (string, error) {
	return appskill.StartBuild(ctx, e.buildDeps(), req)
}

// nominationLimit reads skills.builder.daily_nominations from the live
// settings on every nomination — a Settings change reaches the next call
// without a restart. An unreadable file answers 0, which the nomination
// rules treat as "nominations off"; it never means unlimited.
func (e *engine) nominationLimit() int {
	c, err := e.liveConfig()
	if err != nil {
		return 0
	}
	return c.Skills.Builder.Nominations()
}

// nominationRecent counts the review-nominated builds started since the
// given moment through the conversation list port: builder rooms whose
// Build.Source is a review room id (c_…), created inside the window.
// Owner-started builds and older rooms do not spend the day's
// nominations.
func (e *engine) nominationRecent(ctx context.Context, since time.Time) (int, error) {
	infos, err := e.convs.List(ctx)
	if err != nil {
		return 0, err
	}
	return recentNominations(infos, since), nil
}

// recentNominations counts the infos that are review-nominated builder
// rooms created at or after since.
func recentNominations(infos []drepo.ConversationInfo, since time.Time) int {
	var n int
	for _, info := range infos {
		if info.Build.IsZero() || !strings.HasPrefix(info.Build.Source, "c_") {
			continue
		}
		if !info.CreatedAt.Before(since) {
			n++
		}
	}
	return n
}

// newConversationID mints the room id a build binds before its first turn,
// the same mint the review pass uses.
func newConversationID() string {
	room, err := aggregate.NewConversation("") // mints c_<base32>
	if err != nil {
		return ""
	}
	return room.ID()
}

// roomScope resolves what a confined room's turns run under (#318,
// #395). A builder room gets the rules that confine its turns to the
// staging workspace, the network, and the harness runtime — no memory,
// no MCP, no projects — and the guard stays off because the scope itself
// is the boundary; its sandbox exists only where exec can be confined,
// with the reference project's folders as read-only roots looked up live
// so a deleted project simply grants nothing. A sandboxed automation's
// room gets the same shape over the automation's project folders, and
// there is no degraded form: a host that cannot confine, or cannot
// confine the network without an owner password, refuses the turn. The
// host's Python and Node.js runtimes (ADR-0019 §7) are granted
// read-only and put ahead of PATH, so a script runs even when the
// server's PATH does not name them.
func (e *engine) roomScope(conv *aggregate.Conversation) (appjob.RoomScope, bool, error) {
	if conv == nil {
		return appjob.RoomScope{}, false, nil
	}
	if conv.Build().IsZero() && !conv.Sandboxed() {
		return appjob.RoomScope{}, false, nil
	}
	workspace := conv.Workspace()
	scope := appjob.RoomScope{Rules: valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace,
			valueobject.AccessWriteWorkspace,
			valueobject.AccessNetwork,
		},
		Folders:     []string{workspace},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		MemoryScope: valueobject.MemoryScopeNone,
		Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
	}}
	exec := builderExec(e.auth)
	if conv.Sandboxed() {
		return e.markedScope(conv, exec)
	}
	if exec.Available {
		var readOnly []string
		if project := conv.Build().Project; project != "" {
			if p, err := e.projectRepo.Get(context.Background(), project); err == nil {
				readOnly = p.Folders()
			}
		}
		var path []string
		for _, rt := range scanRuntimes(e.storageDir) {
			readOnly = append(readOnly, rt.Root, rt.Exe)
			path = append(path, rt.Bin)
		}
		scope.Sandbox = &dservice.SandboxScope{
			ReadOnly:  readOnly,
			ReadWrite: []string{workspace},
			Path:      path,
		}
	}
	return scope, true, nil
}

// sandboxFolders answers the folders a sandboxed run may touch for one
// project (#395): the project's folders read live, or the
// sandbox_unavailable refusal — no project, a deleted project, no
// folders, or a folder the sandbox must never write (a root, the home
// folder or a parent of it, the storage folder or a parent or child of
// it). The save-time gate and every marked room's turn read the same
// answer, so a project changed between runs is refused the same way.
func (e *engine) sandboxFolders(ctx context.Context, projectID string) ([]string, error) {
	unavailable := func(reason string) error {
		return apperror.NewCoded(409, "sandbox_unavailable", reason, nil)
	}
	if projectID == "" {
		return nil, unavailable("a sandboxed automation needs a project")
	}
	p, err := e.projectRepo.Get(ctx, projectID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil, unavailable("the automation's project no longer exists")
		}
		return nil, err
	}
	folders := p.Folders()
	if len(folders) == 0 {
		return nil, unavailable("the automation's project has no folders")
	}
	// Resolve every folder to its real path and keep only the outermost
	// ones before the refusals judge them: the sandbox grants what a path
	// resolves to, so a folder swapped for a link between runs must not
	// widen the grant to the link's target (ADR-0019 §8).
	folders = system.OutermostFolders(folders)
	home, _ := os.UserHomeDir()
	for _, folder := range folders {
		if reason := refusedSandboxFolder(folder, home, e.storageDir); reason != "" {
			return nil, unavailable(reason)
		}
	}
	return folders, nil
}

// sandboxGate is the automation save/run check (#395): the folders must
// pass and the host must be able to confine them — where the kernel
// cannot confine the network, only with an owner password set, because
// the local API would otherwise answer the confined command
// unauthenticated. There is no unconfined fallback.
func (e *engine) sandboxGate(ctx context.Context, projectID string) error {
	if _, err := e.sandboxFolders(ctx, projectID); err != nil {
		return err
	}
	if exec := builderExec(e.auth); !exec.Available {
		return apperror.NewCoded(409, "sandbox_unavailable", exec.Reason, nil)
	}
	return nil
}

// sandboxProbe answers the host's confinement capability for the
// automation list's sandbox field.
func (e *engine) sandboxProbe() (bool, string) {
	exec := builderExec(e.auth)
	return exec.Available, exec.Reason
}

// markedScope resolves a sandboxed automation room's turn (#395,
// ADR-0019 §8): the project's folders — read live, since a project can
// change between runs — are what the turn's file tools and exec may
// touch, behind a private per-room folder that holds HOME and TMPDIR and
// never lands inside the owner's project. A folder the sandbox must
// never write, or a host that cannot confine, refuses the turn: there
// is no unconfined fallback.
func (e *engine) markedScope(conv *aggregate.Conversation, exec appskill.BuildExec) (appjob.RoomScope, bool, error) {
	unavailable := func(err error) (appjob.RoomScope, bool, error) {
		return appjob.RoomScope{}, false, err
	}
	folders, err := e.sandboxFolders(context.Background(), conv.ProjectID())
	if err != nil {
		return unavailable(err)
	}
	if !exec.Available {
		return unavailable(apperror.NewCoded(409, "sandbox_unavailable", exec.Reason, nil))
	}
	var readOnly, path []string
	for _, rt := range scanRuntimes(e.storageDir) {
		readOnly = append(readOnly, rt.Root, rt.Exe)
		path = append(path, rt.Bin)
	}
	// The private folder comes first: the confined command's HOME and
	// TMPDIR land under it, never inside the owner's project.
	private := filepath.Join(e.storageDir, "automation-sandbox", conv.ID())
	return appjob.RoomScope{
		Rules: valueobject.AccessRules{
			Tools: []valueobject.AccessCategory{
				valueobject.AccessReadWorkspace,
				valueobject.AccessWriteWorkspace,
				valueobject.AccessNetwork,
			},
			Folders:     folders,
			Runtimes:    []enum.Runtime{enum.RuntimeHarness},
			MemoryScope: valueobject.MemoryScopeNone,
			Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
		},
		Sandbox: &dservice.SandboxScope{
			ReadOnly:  readOnly,
			ReadWrite: append([]string{private}, folders...),
			Path:      path,
		},
	}, true, nil
}

// refusedSandboxFolder answers why a project folder may not back a
// sandboxed run, or "" when it may: a filesystem root, the home folder
// or a parent of it, and the storage folder or a parent or child of it
// are all refused — the first two would confine nothing, the last would
// hand the run NusaShell's own data.
func refusedSandboxFolder(folder, home, storage string) string {
	clean := filepath.Clean(folder)
	if filepath.Dir(clean) == clean {
		return "the project's folder " + clean + " is a filesystem root"
	}
	if home != "" && system.PathWithin(clean, home) {
		return "the project's folder " + clean + " is the home folder or a parent of it"
	}
	if storage != "" && (system.PathWithin(clean, storage) || system.PathWithin(storage, clean)) {
		return "the project's folder " + clean + " overlaps NusaShell's storage folder"
	}
	return ""
}

// roomToolAllowlister is the production Deps.ToolAllowlist resolver: a
// builder room gets the builder surface — minus exec on a host that cannot
// sandbox it — a review room gets the read-and-manage surface, and every
// other room stays unbound. skill_manage is allowlist-only, so naming the
// room here is also what makes the tool reachable at all.
func roomToolAllowlister(exec func() bool) func(conv *aggregate.Conversation) ([]string, bool) {
	return func(conv *aggregate.Conversation) ([]string, bool) {
		if conv == nil {
			return nil, false
		}
		if !conv.Build().IsZero() {
			tools := slices.Clone(dservice.BuilderRoomTools)
			if !exec() {
				tools = slices.DeleteFunc(tools, func(name string) bool { return name == "exec" })
			}
			return tools, true
		}
		if conv.Sandboxed() {
			return dservice.SandboxedRoomTools, true
		}
		if conv.ReviewOf() == "" {
			return nil, false
		}
		return dservice.ReviewRoomTools, true
	}
}

// submitSkillBuild runs a builder room's last refused create again through
// the registered skill_manage tool — the same path the room's own turn
// took, with no model call (#484).
func (e *engine) submitSkillBuild(ctx context.Context, roomID string) (drepo.SkillBuildOutcome, error) {
	return appskill.ResubmitBuild(ctx, appskill.ResubmitDeps{
		Convs:   e.convs,
		Builds:  reposkill.NewSkillBuildOutcomes(e.db),
		Running: e.conversations.RoomBusy,
		Submit: func(ctx context.Context, call entity.ToolCall) error {
			tool := e.tools["skill_manage"]
			if tool == nil {
				return errors.New("skill_manage is not registered")
			}
			_, err := tool.Execute(ctx, call, nil)
			return err
		},
	}, roomID)
}

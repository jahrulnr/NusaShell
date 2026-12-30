package job

import (
	"context"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
)

// Confinement answers what a confined room may touch and whether this
// host can hold it there (ADR-0019 §8). The composition root fills in
// facts; every rule about them lives here.
type Confinement struct {
	Projects    drepo.Project
	StorageDir  string
	Home        string                      // the owner's home folder
	Probe       func() sandbox.Capabilities // read live on every call
	PasswordSet func() bool                 // whether the local API asks for an owner password
	Runtimes    func() []toolchain.Runtime  // Python and Node.js installs a confined exec may read
}

// roomScope is what a confined room's turns run under: the access rules
// its tools are gated by and the scope its exec runs in.
type roomScope struct {
	Rules   valueobject.AccessRules
	Sandbox dservice.SandboxScope
}

// confinementUnavailable is the one refusal a missing or incapable
// confinement answers: the save gate, the run gate, and every confined
// turn share it.
func confinementUnavailable(reason string) error {
	return apperror.NewCoded(409, "sandbox_unavailable", reason, nil)
}

// Available reports whether this host can confine a run, and why not. It
// reads the host live. Where the kernel cannot confine the network,
// confined exec is offered only when an owner password is set: without
// one the local API answers unauthenticated, and a confined command that
// reaches it could act as the owner. Nothing wired is a refusal.
func (c *Confinement) Available() (available bool, reason string) {
	if c == nil || c.Probe == nil {
		return false, "sandboxed runs are unavailable"
	}
	p := c.Probe()
	switch {
	case !p.Available:
		return false, p.Reason
	case !p.NetworkConfined && (c.PasswordSet == nil || !c.PasswordSet()):
		return false, "the kernel cannot confine the network and no owner password is set, so a sandboxed command could reach NusaShell's local API; set an owner password to enable exec"
	}
	return true, ""
}

// Check is the save and run gate for a sandboxed automation.
func (c *Confinement) Check(ctx context.Context, projectID string) error {
	if _, err := c.folders(ctx, projectID); err != nil {
		return err
	}
	if ok, reason := c.Available(); !ok {
		return confinementUnavailable(reason)
	}
	return nil
}

// folders answers the folders a confined run may touch for one project
// (#395): the project's folders read live, or the sandbox_unavailable
// refusal — no project, a deleted project, no folders, or a folder the
// sandbox must never write (a root, the home folder or a parent of it,
// the storage folder or a parent or child of it). The save-time gate and
// every confined room's turn read the same answer, so a project changed
// between runs is refused the same way.
func (c *Confinement) folders(ctx context.Context, projectID string) ([]string, error) {
	if c == nil || c.Projects == nil {
		return nil, confinementUnavailable("sandboxed runs are unavailable")
	}
	if projectID == "" {
		return nil, confinementUnavailable("a sandboxed automation needs a project")
	}
	p, err := c.Projects.Get(ctx, projectID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil, confinementUnavailable("the automation's project no longer exists")
		}
		return nil, err
	}
	folders := p.Folders()
	if len(folders) == 0 {
		return nil, confinementUnavailable("the automation's project has no folders")
	}
	// Resolve every folder to its real path and keep only the outermost
	// ones before the refusals judge them: the sandbox grants what a path
	// resolves to, so a folder swapped for a link between runs must not
	// widen the grant to the link's target (ADR-0019 §8).
	folders = system.OutermostFolders(folders)
	for _, folder := range folders {
		if reason := refusedSandboxFolder(folder, c.Home, c.StorageDir); reason != "" {
			return nil, confinementUnavailable(reason)
		}
	}
	return folders, nil
}

// scope resolves what one confined room's turn runs under (#395,
// ADR-0019 §8): the project's folders — read live, since a project can
// change between runs — are what the turn's file tools and exec may
// touch, behind a private per-room folder that holds HOME and TMPDIR and
// never lands inside the owner's project. A folder the sandbox must
// never write, or a host that cannot confine, refuses the turn: there
// is no unconfined fallback. The host's Python and Node.js runtimes
// (ADR-0019 §7) are granted read-only and put ahead of PATH, so a script
// runs even when the server's PATH does not name them.
func (c *Confinement) scope(ctx context.Context, conv *aggregate.Conversation) (roomScope, error) {
	folders, err := c.folders(ctx, conv.ProjectID())
	if err != nil {
		return roomScope{}, err
	}
	if ok, reason := c.Available(); !ok {
		return roomScope{}, confinementUnavailable(reason)
	}
	var readOnly, path []string
	if c.Runtimes != nil {
		for _, rt := range c.Runtimes() {
			readOnly = append(readOnly, rt.Root, rt.Exe)
			path = append(path, rt.Bin)
		}
	}
	// The private folder comes first: the confined command's HOME and
	// TMPDIR land under it, never inside the owner's project.
	private := filepath.Join(c.StorageDir, "automation-sandbox", conv.ID())
	return roomScope{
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
		Sandbox: dservice.SandboxScope{
			ReadOnly:  readOnly,
			ReadWrite: append([]string{private}, folders...),
			Path:      path,
		},
	}, nil
}

// bindRoomPolicy binds what the room's marks decide for one turn's
// context: the tool allowlist first — a confined room gets exactly the
// sandboxed surface — then, for a confined room, the access rules and
// exec sandbox its tools and commands run under. Every context-building
// site that cuts a room's tool surface binds it the same way, so the
// offered list, pending-call admission, hydration, and the executor
// recheck can never disagree. A marked room that cannot be confined is
// refused outright: there is no unconfined fallback (ADR-0019 §8).
func (d Deps) bindRoomPolicy(ctx context.Context, conv *aggregate.Conversation) (context.Context, error) {
	marks := conv.Marks()
	if names, bound := dservice.RoomToolAllowlist(marks); bound {
		ctx = dservice.WithToolAllowlist(ctx, names)
	}
	if !marks.Confined() {
		return ctx, nil
	}
	scope, err := d.Confinement.scope(ctx, conv)
	if err != nil {
		return ctx, err
	}
	return dservice.WithSandbox(dservice.WithContactAccess(ctx, scope.Rules), scope.Sandbox), nil
}

// refusedSandboxFolder answers why a project folder may not back a
// confined run, or "" when it may: a filesystem root, the home folder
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

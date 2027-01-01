package main

import (
	"context"
	"log/slog"
	"maps"
	"path/filepath"
	"sync"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	reposshtarget "github.com/jahrulnr/nusashell/infrastructure/repository/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
	servicessh "github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolmedia "github.com/jahrulnr/nusashell/infrastructure/service/tool/media"
	toolproject "github.com/jahrulnr/nusashell/infrastructure/service/tool/project"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
	toolexec "github.com/jahrulnr/nusashell/infrastructure/service/tool/terminal"
)

// sshHome is the working folder of a target that names none.
const sshHome = "~"

// sshEnvironments builds the environment of a room bound to a saved SSH
// target: the local one, with every tool that touches files or runs
// commands replaced by the same tool on the target.
type sshEnvironments struct {
	targets    *reposshtarget.Repository
	pool       *servicessh.Pool
	secrets    drepo.SecretStore
	local      appjob.EnvironmentBundle
	storageDir string
	outputs    drepo.ToolOutput
	terminals  *toolexec.SessionStore
	reading    toolfile.MediaDeps
	making     toolmedia.Deps
	// skillPython is the interpreter read_skill advertises on this machine;
	// skillCatalogs holds one skill overlay per target so its remote scan
	// cache survives the turns that share the machine.
	skillPython   string
	skillCatalogs *sync.Map
}

// driver reads the target on every call: an edit applies to the next turn.
func (e sshEnvironments) driver(ctx context.Context, targetID string) (appjob.EnvironmentDriver, error) {
	target, err := e.targets.Get(ctx, targetID)
	if err != nil {
		return nil, err
	}
	spec := target.Spec()
	root := spec.Workspace
	if root == "" {
		root = sshHome
	}
	workspace := reporemoteworkspace.WithOwnerFiles(
		reporemoteworkspace.Remote{
			Scheme:  "ssh",
			Target:  target.ID(),
			Windows: func() bool { return e.pool.Windows(target.ID()) },
			Connect: func(ctx context.Context) (reporemoteworkspace.Connection, error) {
				return e.connect(ctx, target)
			},
		},
		e.local.WorkspaceStore,
		filepath.Join(e.storageDir, "uploads"), filepath.Join(e.storageDir, "conversations"))
	commands := toolexec.Remote{Store: e.terminals, Via: "SSH", Start: func(ctx context.Context, cmd remote.Command) (remote.Process, error) {
		conn, err := e.pool.Conn(ctx, target)
		if err != nil {
			return nil, err
		}
		p, err := conn.Start(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return p, nil
	}}
	making := e.making
	making.Workspace, making.Root = workspace, root

	var tools []dservice.Tool
	for _, build := range []func() (dservice.Tool, error){
		func() (dservice.Tool, error) { return toolfile.NewFileWriteTool(workspace, root) },
		func() (dservice.Tool, error) { return toolfile.NewFilePatchTool(workspace, root) },
		func() (dservice.Tool, error) { return toolfile.NewFileSearchTool(workspace, root) },
		func() (dservice.Tool, error) { return toolfile.NewFileReadTool(workspace, root, e.reading) },
		func() (dservice.Tool, error) { return toolfile.NewReadMediaTool(workspace, root, e.reading) },
		func() (dservice.Tool, error) { return toolproject.NewProjectContextTool(workspace, root) },
		func() (dservice.Tool, error) { return toolexec.NewExecTool(e.outputs, commands) },
		func() (dservice.Tool, error) { return toolexec.NewExecSessionTool(commands.Sessions()) },
	} {
		tool, err := build()
		if err != nil {
			return nil, err
		}
		tools = append(tools, tool)
	}
	media, err := toolmedia.Tools(making)
	if err != nil {
		return nil, err
	}
	catalog := e.skillCatalog(target.ID())
	skillsTool, err := toolskill.NewSkillsTool(catalog)
	if err != nil {
		return nil, err
	}
	readSkillTool, err := toolskill.NewReadSkillTool(catalog, e.skillPython)
	if err != nil {
		return nil, err
	}
	bundle := e.local
	bundle.WorkspaceStore, bundle.DefaultRoot, bundle.MachineName = workspace, root, spec.Name
	bundle.System = func() string { return e.pool.System(target.ID()) }
	bundle.SkillCatalog = catalog
	bundle.Tools = maps.Clone(e.local.Tools)
	for _, tool := range append(tools, media...) {
		bundle.Tools[tool.Schema().Name()] = tool
	}
	// The skills tools bound at composition answer the local catalog; on
	// this machine the overlay answers instead, remote workspace skills
	// included.
	bundle.Tools[skillsTool.Schema().Name()] = skillsTool
	bundle.Tools[readSkillTool.Schema().Name()] = readSkillTool
	return bundle, nil
}

func (e sshEnvironments) connect(ctx context.Context, target aggregate.SSHTarget) (reporemoteworkspace.Connection, error) {
	conn, err := e.pool.Conn(ctx, target)
	if err != nil {
		return nil, err
	}
	return reporemoteworkspace.OverSSH(conn), nil
}

// skillCatalog is the target's skill overlay over the local catalog,
// cached per target so the remote scan's TTL cache serves every turn on
// the machine. Its workspace port resolves the target on every connect,
// so an edited target reaches the next scan.
func (e sshEnvironments) skillCatalog(targetID string) drepo.Skills {
	if e.skillCatalogs == nil || e.local.SkillCatalog == nil {
		return e.local.SkillCatalog
	}
	if cached, ok := e.skillCatalogs.Load(targetID); ok {
		return cached.(*reposkill.Remote)
	}
	catalog := reposkill.NewRemote(e.local.SkillCatalog, reporemoteworkspace.Remote{
		Scheme:  "ssh",
		Target:  targetID,
		Windows: func() bool { return e.pool.Windows(targetID) },
		Connect: func(ctx context.Context) (reporemoteworkspace.Connection, error) {
			target, err := e.targets.Get(ctx, targetID)
			if err != nil {
				return nil, err
			}
			return e.connect(ctx, target)
		},
	})
	actual, _ := e.skillCatalogs.LoadOrStore(targetID, catalog)
	return actual.(*reposkill.Remote)
}

// forgetSSHMachine archives what was remembered about a removed machine:
// no thread can run there any more.
func (e *engine) forgetSSHMachine(ctx context.Context, id string) {
	if err := e.memory.ForgetMachine(context.WithoutCancel(ctx), id); err != nil {
		slog.Warn("could not forget a removed SSH machine's memories", "machine", id, "err", err)
	}
}

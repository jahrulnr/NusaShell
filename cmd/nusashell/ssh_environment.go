package main

import (
	"context"
	"log/slog"
	"maps"
	"path/filepath"

	appjob "github.com/jahrulnr/nusashell/application/job"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reposshtarget "github.com/jahrulnr/nusashell/infrastructure/repository/sshtarget"
	reposshworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/sshworkspace"
	servicessh "github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolmedia "github.com/jahrulnr/nusashell/infrastructure/service/tool/media"
	toolproject "github.com/jahrulnr/nusashell/infrastructure/service/tool/project"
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
	workspace := reposshworkspace.WithOwnerFiles(
		reposshworkspace.Remote{
			Target:  target.ID(),
			Windows: func() bool { return e.pool.Windows(target.ID()) },
			Connect: func(ctx context.Context) (reposshworkspace.Connection, error) {
				return e.pool.Conn(ctx, target)
			},
		},
		e.local.WorkspaceStore,
		filepath.Join(e.storageDir, "uploads"), filepath.Join(e.storageDir, "conversations"))
	commands := toolexec.Remote{Store: e.terminals, Connect: func(ctx context.Context) (*servicessh.Conn, error) {
		return e.pool.Conn(ctx, target)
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
	bundle := e.local
	bundle.WorkspaceStore, bundle.DefaultRoot, bundle.MachineName = workspace, root, spec.Name
	bundle.System = func() string { return e.pool.System(target.ID()) }
	bundle.Tools = maps.Clone(e.local.Tools)
	for _, tool := range append(tools, media...) {
		bundle.Tools[tool.Schema().Name()] = tool
	}
	return bundle, nil
}

// forgetSSHMachine archives what was remembered about a removed machine:
// no thread can run there any more.
func (e *engine) forgetSSHMachine(ctx context.Context, id string) {
	if err := e.memory.ForgetMachine(context.WithoutCancel(ctx), id); err != nil {
		slog.Warn("could not forget a removed SSH machine's memories", "machine", id, "err", err)
	}
}

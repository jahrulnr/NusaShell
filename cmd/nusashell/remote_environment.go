package main

import (
	"maps"
	"path/filepath"

	appjob "github.com/jahrulnr/nusashell/application/job"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolmedia "github.com/jahrulnr/nusashell/infrastructure/service/tool/media"
	toolproject "github.com/jahrulnr/nusashell/infrastructure/service/tool/project"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
	toolexec "github.com/jahrulnr/nusashell/infrastructure/service/tool/terminal"
)

// remoteRooms builds the environment of a room that works on another
// machine, an SSH one or a container: the local one, with every tool that
// touches files or runs commands replaced by the same tool there.
type remoteRooms struct {
	local      appjob.EnvironmentBundle
	storageDir string
	outputs    drepo.ToolOutput
	terminals  *toolexec.SessionStore
	reading    toolfile.MediaDeps
	making     toolmedia.Deps
	// skillPython is the interpreter read_skill advertises on this machine.
	skillPython string
}

// bundle is the environment of one machine. What NusaShell itself hands a
// thread by path is stored here and readable there at the same path.
func (e remoteRooms) bundle(machine reporemoteworkspace.Remote, root, name string, commands toolexec.Remote, system func() string, catalog drepo.Skills) (appjob.EnvironmentBundle, error) {
	workspace := reporemoteworkspace.WithOwnerFiles(machine, e.local.WorkspaceStore,
		filepath.Join(e.storageDir, "uploads"), filepath.Join(e.storageDir, "conversations"))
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
		// The skills tools bound at composition answer the local catalog;
		// on another machine the overlay answers instead, its workspace's
		// own skills included.
		func() (dservice.Tool, error) { return toolskill.NewSkillsTool(catalog) },
		func() (dservice.Tool, error) { return toolskill.NewReadSkillTool(catalog, e.skillPython) },
	} {
		tool, err := build()
		if err != nil {
			return appjob.EnvironmentBundle{}, err
		}
		tools = append(tools, tool)
	}
	media, err := toolmedia.Tools(making)
	if err != nil {
		return appjob.EnvironmentBundle{}, err
	}
	bundle := e.local
	bundle.WorkspaceStore, bundle.DefaultRoot, bundle.MachineName = workspace, root, name
	bundle.System = system
	bundle.SkillCatalog = catalog
	bundle.Tools = maps.Clone(e.local.Tools)
	for _, tool := range append(tools, media...) {
		bundle.Tools[tool.Schema().Name()] = tool
	}
	return bundle, nil
}

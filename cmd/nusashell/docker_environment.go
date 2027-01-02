package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	appdocker "github.com/jahrulnr/nusashell/application/docker"
	appfilemanager "github.com/jahrulnr/nusashell/application/filemanager"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repocodeworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/codeworkspace"
	repodocker "github.com/jahrulnr/nusashell/infrastructure/repository/docker"
	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	servicedocker "github.com/jahrulnr/nusashell/infrastructure/service/docker"
	"github.com/jahrulnr/nusashell/infrastructure/service/dockersetup"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
	toolexec "github.com/jahrulnr/nusashell/infrastructure/service/tool/terminal"
)

// dockerEnvironments builds the environment of a room that works in a
// container.
type dockerEnvironments struct {
	remoteRooms
	store  *repodocker.Repository
	engine *servicedocker.Engine
	app    *appdocker.App
	// skillCatalogs holds one skill overlay per container so its scan cache
	// survives the turns that share it.
	skillCatalogs *sync.Map
}

func newDockerEnvironments(rooms remoteRooms, db *sql.DB, secrets drepo.SecretStore, convs drepo.Conversation, auth *appauth.AuthApp, machines sshEnvironments) dockerEnvironments {
	e := dockerEnvironments{remoteRooms: rooms, store: repodocker.New(db), engine: servicedocker.New(), skillCatalogs: &sync.Map{}}
	e.engine.UseHosts(dockerHosts{e.store, machines})
	e.app = appdocker.New(appdocker.Deps{
		Store: e.store, Engine: e.engine, Setup: dockersetup.Setup{}, Secrets: secrets, LoginRequired: auth.Required,
		Threads: func(ctx context.Context) (map[string][]appdocker.Thread, error) {
			rooms, err := convs.List(ctx)
			if err != nil {
				return nil, err
			}
			out := map[string][]appdocker.Thread{}
			for _, r := range rooms {
				if r.Environment == enum.EnvironmentDocker && r.EnvironmentTargetID != "" {
					out[r.EnvironmentTargetID] = append(out[r.EnvironmentTargetID], appdocker.Thread{ID: r.ID, Title: r.Title})
				}
			}
			return out, nil
		},
	})
	return e
}

// dockerHosts finds the saved Docker hosts for the engine, and goes through
// the SSH machines for those that are on one.
type dockerHosts struct {
	store    *repodocker.Repository
	machines sshEnvironments
}

func (h dockerHosts) Endpoint(ctx context.Context, id string) (dservice.DockerEndpoint, error) {
	host, err := h.store.Host(ctx, strings.TrimPrefix(id, aggregate.DockerHostPrefix))
	if err != nil {
		return dservice.DockerEndpoint{}, err
	}
	s := host.Spec()
	out := dservice.DockerEndpoint{ID: id, Name: s.Name, Host: s.Address, Certs: s.Certs}
	if s.MachineID != "" {
		target, err := h.machines.targets.Get(ctx, s.MachineID)
		if err != nil {
			return out, fmt.Errorf("the SSH machine of the Docker host %s was removed; edit the host and pick another: %w", s.Name, err)
		}
		t := target.Spec()
		out.MachineID, out.Socket = s.MachineID, s.Address
		out.Host = "ssh://" + net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	}
	return out, nil
}

func (h dockerHosts) Dial(ctx context.Context, machineID, socket string) (net.Conn, error) {
	target, err := h.machines.targets.Get(ctx, machineID)
	if err != nil {
		return nil, err
	}
	return h.machines.pool.DialDocker(ctx, target, socket)
}

// dockerTools is what a thread in a container is offered and may run: the
// tools that work in the container, and those that touch nothing on this
// computer. Anything that is not named here is refused, a tool added later
// included (ADR-0027 §4).
var dockerTools = struct{ names, prefixes []string }{
	names: []string{
		"read_file", "read_media", "write_file", "apply_patch", "search", "project_context",
		"exec", "exec_session", "write_stdin", "stop_session",
		"update_plan", "skills", "read_skill", "memory", "owner",
		"generate_image", "generate_video", "generate_music", "speak", "transcribe", "media_models",
		"conversation_list", "conversation_read", "conversation_search", "conversation_send", "conversation_spawn",
		"conversation_stop", "conversation_wait", "conversation_report", "conversation_personas", "conversation_projects",
	},
	prefixes: []string{"web_", "memory_", "board_"},
}

func dockerToolAllowed(s valueobject.ToolSchema) bool {
	if s.MCPTransport() != "" {
		return false // a server of the owner's, which runs on this computer
	}
	return slices.Contains(dockerTools.names, s.Name()) ||
		slices.ContainsFunc(dockerTools.prefixes, func(p string) bool { return strings.HasPrefix(s.Name(), p) })
}

// driver reads the container's record on every call; Docker is not asked
// before a tool needs it.
func (e dockerEnvironments) driver(ctx context.Context, id string) (appjob.EnvironmentDriver, error) {
	c, err := e.store.Container(ctx, id)
	if err != nil {
		return nil, err
	}
	commands := toolexec.Remote{Store: e.terminals, Via: "Docker", Start: func(ctx context.Context, cmd remote.Command) (remote.Process, error) {
		return e.start(ctx, id, cmd)
	}}
	bundle, err := e.bundle(e.machine(id), c.Settings().Folder, c.Name(), commands, func() string { return e.engine.System(id) }, e.skillCatalog(id))
	if err != nil {
		return nil, err
	}
	bundle.Container = true
	bundle.Extra = nil
	for name, tool := range bundle.Tools {
		if !dockerToolAllowed(tool.Schema()) {
			delete(bundle.Tools, name)
		}
	}
	return bundle, nil
}

// open makes the container ready and answers the way into it.
func (e dockerEnvironments) open(ctx context.Context, id string) (*servicedocker.Box, error) {
	opened, err := e.app.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	box, err := e.engine.Box(ctx, opened.Container, opened.Secrets)
	if err != nil {
		return nil, &dservice.DockerUseError{Container: opened.Container.Name(), Err: err}
	}
	return box, nil
}

// start runs a command and keeps the container up until it has ended.
func (e dockerEnvironments) start(ctx context.Context, id string, cmd remote.Command) (remote.Process, error) {
	p, err := e.startPlain(ctx, id, cmd)
	if err != nil {
		return nil, err
	}
	if note := e.app.Note(id); note != "" && !cmd.TTY {
		note = "[NusaShell: " + note + "]\n"
		return &notedProcess{Process: p, note: note, r: io.MultiReader(strings.NewReader(note), p)}, nil
	}
	return p, nil
}

func (e dockerEnvironments) startPlain(ctx context.Context, id string, cmd remote.Command) (*servicedocker.Process, error) {
	release := e.app.Hold(id)
	box, err := e.open(ctx, id)
	if err == nil {
		var p *servicedocker.Process
		if p, err = box.Start(ctx, cmd); err == nil {
			go func() {
				p.Wait()
				release()
			}()
			return p, nil
		}
	}
	release()
	return nil, err
}

// notedProcess tells the thread something about its container ahead of the
// command's own output.
type notedProcess struct {
	remote.Process
	note string
	r    io.Reader
}

func (p *notedProcess) Read(b []byte) (int, error) { return p.r.Read(b) }

func (p *notedProcess) Drain(w io.Writer) remote.Exit {
	_, _ = io.WriteString(w, p.note)
	return p.Process.Drain(w)
}

func (e dockerEnvironments) machine(id string) reporemoteworkspace.Remote {
	return reporemoteworkspace.Remote{Scheme: "docker", Target: id, Connect: func(ctx context.Context) (reporemoteworkspace.Connection, error) {
		box, err := e.open(ctx, id)
		if err != nil {
			return nil, err
		}
		return box, nil
	}}
}

func (e dockerEnvironments) skillCatalog(id string) drepo.Skills {
	if e.local.SkillCatalog == nil {
		return nil
	}
	catalog, ok := e.skillCatalogs.Load(id)
	if !ok {
		catalog, _ = e.skillCatalogs.LoadOrStore(id, reposkill.NewRemote(e.local.SkillCatalog, e.machine(id)))
	}
	return catalog.(*reposkill.Remote)
}

// owned makes the container ready for the owner's own tools.
func (e dockerEnvironments) owned(ctx context.Context, id string) (*servicedocker.Box, error) {
	box, err := e.open(ctx, id)
	return box, appdocker.Answer(err)
}

// files answers the Files pane's actions in a container.
func (e dockerEnvironments) files(ctx context.Context, id string) (*appfilemanager.App, drepo.FileTree, error) {
	c, err := e.store.Container(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	box, err := e.owned(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	fm := box.Manager()
	return appfilemanager.NewContainer(fm, []string{c.Settings().Folder}, repocodeworkspace.Codec{}), fm, nil
}

// git answers a container's own git.
func (e dockerEnvironments) git(ctx context.Context, id string) (dservice.Git, error) {
	box, err := e.owned(ctx, id)
	if err != nil {
		return nil, err
	}
	return box.Git(), nil
}

// containerShells opens the owner's terminals in one container.
type containerShells struct {
	e  dockerEnvironments
	id string
}

// loginShell runs the best shell the image has. It is no login shell: one
// would forget the PATH the image sets.
const loginShell = `s=$(command -v bash || command -v zsh || command -v ash) || s=/bin/sh; exec "$s"`

func (s containerShells) Open(ctx context.Context, cmd dservice.ShellCommand, cols, rows int) (dservice.Shell, error) {
	p, err := s.e.startPlain(ctx, s.id, remote.Command{Script: loginShell, Dir: cmd.Dir, TTY: true,
		Env: map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}})
	if err != nil {
		return nil, appdocker.Answer(err)
	}
	_ = p.Resize(cols, rows) // the first resize from the page sets it again
	return containerShell{p}, nil
}

type containerShell struct{ *servicedocker.Process }

func (s containerShell) Wait() error {
	exit := s.Process.Wait()
	switch {
	case exit.Err != nil:
		return exit.Err
	case exit.Signal != "":
		return errors.New(exit.Signal)
	case exit.Code != 0:
		return fmt.Errorf("exit status %d", exit.Code)
	}
	return nil
}

func (s containerShell) Close() error {
	s.Kill()
	return nil
}

package appconversation

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// recordingShells keeps every ShellCommand it is asked to open.
type recordingShells struct {
	mu   sync.Mutex
	cmds []dservice.ShellCommand
}

func (f *recordingShells) Open(_ context.Context, sc dservice.ShellCommand, _, _ int) (dservice.Shell, error) {
	f.mu.Lock()
	f.cmds = append(f.cmds, sc)
	f.mu.Unlock()
	return newFakeTermShell(), nil
}

func (f *recordingShells) last() dservice.ShellCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cmds[len(f.cmds)-1]
}

// fakeTermHistory answers Open with a per-key location or a failure.
type fakeTermHistory struct {
	mu   sync.Mutex
	keys []string
	err  error
}

var _ drepo.TerminalHistory = (*fakeTermHistory)(nil)

func (f *fakeTermHistory) Open(key string) (valueobject.TerminalHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	if f.err != nil {
		return valueobject.TerminalHistory{}, f.err
	}
	return valueobject.TerminalHistory{Key: key, Dir: "/hist/" + key, Integration: "/int"}, nil
}

func (f *fakeTermHistory) PruneProjects(map[string]bool) error { return nil }

func historyTestApp(t *testing.T, dir string, shells dservice.Shells, hist drepo.TerminalHistory) *ConversationApp {
	t.Helper()
	app := &ConversationApp{}
	app.deps.Environments = map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: dir},
	}
	app.UseShells(shells)
	app.UseTerminalHistory(hist)
	return app
}

func TestOpenTerminalKeysHistoryByProject(t *testing.T) {
	dir := t.TempDir()
	shells := &recordingShells{}
	hist := &fakeTermHistory{}
	app := historyTestApp(t, dir, shells, hist)
	defer app.terms().closeAll()
	app.deps.Projects = referenceProjectFolders{
		referenceProjects: referenceProjects{},
		folders:           map[string][]string{"p_proj1": {dir}},
	}

	v, err := app.OpenTerminal(context.Background(), Place{ProjectID: "p_proj1"}, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	v.Detach()
	if got := hist.keys; len(got) != 1 || got[0] != "p_proj1" {
		t.Fatalf("history keys = %v", got)
	}
	cmd := shells.last()
	if cmd.History == nil || cmd.History.Key != "p_proj1" {
		t.Fatalf("shell history = %+v", cmd.History)
	}
}

func TestOpenTerminalSharesFolderHistory(t *testing.T) {
	dir := t.TempDir()
	shells := &recordingShells{}
	hist := &fakeTermHistory{}
	app := historyTestApp(t, dir, shells, hist)
	defer app.terms().closeAll()
	p := Place{Workspace: dir}

	for range 2 {
		v, err := app.OpenTerminal(context.Background(), p, "", 80, 24, "")
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		v.Detach()
	}
	if len(hist.keys) != 2 || hist.keys[0] != hist.keys[1] {
		t.Fatalf("history keys = %v", hist.keys)
	}
	want := regexp.MustCompile(`^w_[0-9a-f]{24}$`)
	if !want.MatchString(hist.keys[0]) {
		t.Fatalf("folder key %q", hist.keys[0])
	}
	if shells.last().History == nil || shells.last().History.Key != hist.keys[0] {
		t.Fatalf("shell history = %+v", shells.last().History)
	}
}

func TestOpenTerminalWithoutHistoryStore(t *testing.T) {
	dir := t.TempDir()
	shells := &recordingShells{}
	app := historyTestApp(t, dir, shells, nil)
	defer app.terms().closeAll()

	v, err := app.OpenTerminal(context.Background(), Place{Workspace: dir}, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	v.Detach()
	if shells.last().History != nil {
		t.Fatalf("history = %+v without a store", shells.last().History)
	}
}

func TestOpenTerminalHistoryFailureStillOpens(t *testing.T) {
	dir := t.TempDir()
	shells := &recordingShells{}
	hist := &fakeTermHistory{err: errors.New("disk gone")}
	app := historyTestApp(t, dir, shells, hist)
	defer app.terms().closeAll()

	v, err := app.OpenTerminal(context.Background(), Place{Workspace: dir}, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	v.Detach()
	if shells.last().History != nil {
		t.Fatalf("history = %+v despite the failure", shells.last().History)
	}
}

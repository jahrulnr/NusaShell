package appconversation

import (
	"context"
	"errors"
	"sync"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// blockedShells is a Shells whose host cannot bound local commands: every
// open refuses with the host's diagnosis, and the reporter port answers it
// for the terminal list.
type blockedShells struct {
	mu       sync.Mutex
	block    *dservice.WorkloadBlock
	rechecks int
	opened   []*fakeTermShell
}

func (f *blockedShells) Open(_ context.Context, _ dservice.ShellCommand, _, _ int) (dservice.Shell, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.block != nil {
		return nil, &dservice.WorkloadBlockError{Block: *f.block}
	}
	sh := newFakeTermShell()
	f.opened = append(f.opened, sh)
	return sh, nil
}

func (f *blockedShells) Blocked() *dservice.WorkloadBlock {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.block == nil {
		return nil
	}
	b := *f.block
	return &b
}

func (f *blockedShells) Recheck() {
	f.mu.Lock()
	f.rechecks++
	f.mu.Unlock()
}

func (f *blockedShells) fix() {
	f.mu.Lock()
	f.block = nil
	f.mu.Unlock()
}

func blockedTestApp(t *testing.T, dir string) (*ConversationApp, *blockedShells) {
	t.Helper()
	shells := &blockedShells{block: &dservice.WorkloadBlock{
		Code:     dservice.WorkloadBlockCPUNotDelegated,
		Message:  "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
		Commands: []string{"sudo systemctl restart user@1000.service"},
		Note:     "The last command restarts user@1000.service.",
	}}
	app := &ConversationApp{}
	app.deps.Environments = map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: dir},
	}
	app.UseShells(shells)
	return app, shells
}

// The terminal list carries the host's diagnosis — a browser cannot read
// the body of a refused WebSocket — and reading it asks the host again.
func TestTerminalListCarriesTheWorkloadBlock(t *testing.T) {
	dir := t.TempDir()
	app, shells := blockedTestApp(t, dir)
	defer app.terms().closeAll()
	p := Place{Workspace: dir}

	roster, err := app.TerminalSessions(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if roster.Blocked == nil || roster.Blocked.Code != dservice.WorkloadBlockCPUNotDelegated {
		t.Fatalf("blocked = %+v, want the host's diagnosis", roster.Blocked)
	}
	if len(roster.Blocked.Commands) != 1 || roster.Blocked.Note == "" {
		t.Fatalf("blocked = %+v, want commands and the note", roster.Blocked)
	}
	if shells.rechecks != 1 {
		t.Fatalf("rechecks = %d, want the list read to ask the host again", shells.rechecks)
	}

	// The administrator fixes the host: the next read sees it and the
	// block is gone.
	shells.fix()
	roster, err = app.TerminalSessions(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if roster.Blocked != nil {
		t.Fatalf("blocked = %+v, want nil after the fix", roster.Blocked)
	}
}

// Opening a terminal on a blocked host is 503 workload_unavailable with the
// diagnosis beside detail, still an ErrWorkloadUnavailable underneath.
func TestOpenTerminalRefusesWithTheWorkloadBlock(t *testing.T) {
	dir := t.TempDir()
	app, shells := blockedTestApp(t, dir)
	defer app.terms().closeAll()
	p := Place{Workspace: dir}

	_, err := app.OpenTerminal(context.Background(), p, "", 80, 24, "")
	if err == nil {
		t.Fatal("a blocked host must refuse the terminal")
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 503 || ae.Code() != "workload_unavailable" {
		t.Fatalf("err = %v (status %d code %q), want 503 workload_unavailable", err, ae.StatusCode(), ae.Code())
	}
	if ae.Error() != "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands." {
		t.Fatalf("detail = %q", ae.Error())
	}
	if !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatal("the refusal must unwrap to ErrWorkloadUnavailable")
	}
	extra := apperror.ExtraFields(err)
	blocked, ok := extra["blocked"].(dservice.WorkloadBlock)
	if !ok || blocked.Code != dservice.WorkloadBlockCPUNotDelegated || len(blocked.Commands) != 1 {
		t.Fatalf("extra blocked = %+v, want the block object", extra["blocked"])
	}

	shells.fix()
	view, err := app.OpenTerminal(context.Background(), p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open after the fix: %v", err)
	}
	shells.mu.Lock()
	shell := shells.opened[len(shells.opened)-1]
	shells.mu.Unlock()
	shell.finish(nil)
	view.Detach()
}

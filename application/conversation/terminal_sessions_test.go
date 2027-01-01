package appconversation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// fakeTermShell is a Shell whose output the test writes and whose exit
// the test finishes.
type fakeTermShell struct {
	pr       *io.PipeReader
	pw       *io.PipeWriter
	done     chan struct{}
	doneOnce sync.Once
	waitErr  error
	closed   atomic.Int32
	in       bytes.Buffer
	inMu     sync.Mutex
	size     [2]int
	sizeMu   sync.Mutex
}

func newFakeTermShell() *fakeTermShell {
	pr, pw := io.Pipe()
	return &fakeTermShell{pr: pr, pw: pw, done: make(chan struct{})}
}

func (s *fakeTermShell) Read(p []byte) (int, error) { return s.pr.Read(p) }
func (s *fakeTermShell) Resize(c, r int) error {
	s.sizeMu.Lock()
	s.size = [2]int{c, r}
	s.sizeMu.Unlock()
	return nil
}
func (s *fakeTermShell) Wait() error { <-s.done; return s.waitErr }
func (s *fakeTermShell) Write(p []byte) (int, error) {
	s.inMu.Lock()
	defer s.inMu.Unlock()
	return s.in.Write(p)
}
func (s *fakeTermShell) input() string {
	s.inMu.Lock()
	defer s.inMu.Unlock()
	return s.in.String()
}
func (s *fakeTermShell) lastSize() [2]int {
	s.sizeMu.Lock()
	defer s.sizeMu.Unlock()
	return s.size
}

// emit writes output the pump must relay; finish ends the shell with
// waitErr; Close is the kill path. The first end stands: Wait may already be
// reading it.
func (s *fakeTermShell) emit(p []byte) { _, _ = s.pw.Write(p) }
func (s *fakeTermShell) finish(err error) {
	s.doneOnce.Do(func() {
		s.waitErr = err
		close(s.done)
	})
	_ = s.pw.Close()
}
func (s *fakeTermShell) Close() error {
	s.closed.Add(1)
	s.finish(errors.New("signal: killed"))
	return nil
}

type fakeTermShells struct {
	mu     sync.Mutex
	opened []*fakeTermShell
}

func (f *fakeTermShells) Open(_ context.Context, _ dservice.ShellCommand, _, _ int) (dservice.Shell, error) {
	s := newFakeTermShell()
	f.mu.Lock()
	f.opened = append(f.opened, s)
	f.mu.Unlock()
	return s, nil
}

func (f *fakeTermShells) last() *fakeTermShell {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opened[len(f.opened)-1]
}

func recvChunk(t *testing.T, ch <-chan []byte, what string) []byte {
	t.Helper()
	select {
	case b := <-ch:
		return b
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

func recvExit(t *testing.T, ch <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

func ownerTermTestApp(t *testing.T, dir string) (*ConversationApp, *fakeTermShells) {
	t.Helper()
	shells := &fakeTermShells{}
	app := &ConversationApp{}
	app.deps.Environments = map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: dir},
	}
	app.UseShells(shells)
	return app, shells
}

func TestOwnerTerminalOpenAttachReplayAndInput(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	defer app.terms().closeAll()
	ctx := context.Background()
	p := Place{Workspace: dir}

	v1, err := app.OpenTerminal(ctx, p, "", 100, 40, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if v1.State != "live" || v1.ID == "" {
		t.Fatalf("view = %+v", v1)
	}
	shell := shells.last()

	// Output before any viewer replays to the next attach.
	shell.emit([]byte("hello "))
	recvChunk(t, v1.Live, "live output")
	shell.emit([]byte("world"))
	recvChunk(t, v1.Live, "live output")

	// A second viewer reattaches by id: the ring replays first.
	v2, err := app.OpenTerminal(ctx, p, "", 80, 24, v1.ID)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	var replay []byte
	for _, c := range v2.Replay {
		replay = append(replay, c...)
	}
	if string(replay) != "hello world" {
		t.Fatalf("replay = %q", replay)
	}

	// Input from either viewer reaches the same shell.
	if err := v2.Input([]byte("ls\n")); err != nil {
		t.Fatalf("input: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for shell.input() != "ls\n" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if shell.input() != "ls\n" {
		t.Fatalf("shell input = %q", shell.input())
	}

	// The attaching viewer's size won the shell.
	if got := shell.lastSize(); got != [2]int{80, 24} {
		t.Fatalf("shell size = %v", got)
	}

	v1.Detach()
	v2.Detach()
}

func TestOwnerTerminalShellExitEndsEveryViewer(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	ctx := context.Background()
	p := Place{Workspace: dir}

	v1, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	v2, err := app.OpenTerminal(ctx, p, "", 80, 24, v1.ID)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	shell := shells.last()

	shell.emit([]byte("partial output"))
	recvChunk(t, v1.Live, "v1 output")
	shell.finish(errors.New("exit status 3"))

	if err := recvExit(t, v1.Exit, "v1 exit"); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("v1 exit = %v", err)
	}
	if err := recvExit(t, v2.Exit, "v2 exit"); err == nil {
		t.Fatal("v2 saw a clean exit")
	}

	// A later attach gets the scrollback and the same exit.
	v3, err := app.OpenTerminal(ctx, p, "", 80, 24, v1.ID)
	if err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if v3.State != "exited" {
		t.Fatalf("state = %q", v3.State)
	}
	var replay []byte
	for _, c := range v3.Replay {
		replay = append(replay, c...)
	}
	if string(replay) != "partial output" {
		t.Fatalf("replay = %q", replay)
	}
	if err := recvExit(t, v3.Exit, "v3 exit"); err == nil {
		t.Fatal("exited reattach saw a clean exit")
	}
}

func TestOwnerTerminalCaps(t *testing.T) {
	dir := t.TempDir()
	app, _ := ownerTermTestApp(t, dir)
	defer app.terms().closeAll()
	ctx := context.Background()
	p := Place{Workspace: dir}

	var first string
	for i := range dservice.OwnerTerminalMaxPerPlace {
		v, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if i == 0 {
			first = v.ID
		}
		v.Detach()
	}
	_, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err == nil || err.Error() != "This thread already has 8 terminals. Kill one to open another." {
		t.Fatalf("place cap error = %v", err)
	}

	// A second place still opens; killing frees the slot.
	other := Place{Workspace: t.TempDir()}
	if _, err := app.OpenTerminal(ctx, other, "", 80, 24, ""); err != nil {
		t.Fatalf("other place: %v", err)
	}
	if err := app.KillTerminal(ctx, p, first); err != nil {
		t.Fatalf("kill: %v", err)
	}
	v, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open after kill: %v", err)
	}
	v.Detach()
}

func TestOwnerTerminalInstallCap(t *testing.T) {
	app, _ := ownerTermTestApp(t, t.TempDir())
	// Drive the registry directly: one session per distinct place fills
	// the install cap without tripping the per-place cap of 8.
	reg := app.terms()
	for i := range dservice.OwnerTerminalMaxTotal {
		place := "w:/tmp/place-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		if _, err := reg.open(place, "/tmp", newFakeTermShell()); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	defer reg.closeAll()
	if _, err := reg.open("w:/tmp/over", "/tmp", newFakeTermShell()); err != dservice.ErrOwnerTerminalInstallCap {
		t.Fatalf("install cap = %v", err)
	}
}

func TestOwnerTerminalKillEndsSessionForViewers(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	ctx := context.Background()
	p := Place{Workspace: dir}

	v, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	shell := shells.last()
	if err := app.KillTerminal(ctx, p, v.ID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if shell.closed.Load() == 0 {
		t.Fatal("shell was not closed")
	}
	if err := recvExit(t, v.Exit, "viewer exit"); err == nil {
		t.Fatal("kill reported a clean exit")
	}
	// The session is gone: reattach and kill both refuse.
	if _, err := app.OpenTerminal(ctx, p, "", 80, 24, v.ID); err == nil {
		t.Fatal("reattach to a killed session succeeded")
	}
	if err := app.KillTerminal(ctx, p, v.ID); err == nil {
		t.Fatal("second kill succeeded")
	}
}

func TestOwnerTerminalKillPlace(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	ctx := context.Background()
	p := Place{Workspace: dir}

	v1, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	v2, err := app.OpenTerminal(ctx, p, "", 80, 24, v1.ID)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	app.terms().killPlace(ownerTermPlaceKey(p))
	for _, v := range []*TerminalView{v1, v2} {
		if err := recvExit(t, v.Exit, "viewer exit"); err == nil {
			t.Fatal("place kill reported a clean exit")
		}
	}
	if got := len(shells.opened); got != 1 {
		t.Fatalf("opened %d shells", got)
	}
	if shell := shells.last(); shell.closed.Load() == 0 {
		t.Fatal("shell was not closed")
	}
}

func TestOwnerTerminalList(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	ctx := context.Background()
	p := Place{Workspace: dir}

	v, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	shells.last().finish(nil)
	// Wait for the pump to mark it exited.
	deadline := time.Now().Add(2 * time.Second)
	for {
		roster, err := app.TerminalSessions(ctx, p)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		list := roster.Sessions
		if len(list) == 1 && list[0].State == "exited" {
			if list[0].ID != v.ID || list[0].Cwd != dir {
				t.Fatalf("row = %+v", list[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session never exited: %+v", list)
		}
		time.Sleep(5 * time.Millisecond)
	}
	v.Detach()
}

func TestOwnerTerminalViewerDropOnFullBuffer(t *testing.T) {
	dir := t.TempDir()
	app, shells := ownerTermTestApp(t, dir)
	defer app.terms().closeAll()
	ctx := context.Background()
	p := Place{Workspace: dir}

	v, err := app.OpenTerminal(ctx, p, "", 80, 24, "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Flood the viewer's 64-chunk buffer without reading.
	shell := shells.last()
	big := bytes.Repeat([]byte("y"), 1024)
	for range 200 {
		shell.emit(big)
	}
	select {
	case err := <-v.Exit:
		if !errors.Is(err, ErrViewerDropped) {
			t.Fatalf("exit = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("viewer was not dropped")
	}
}

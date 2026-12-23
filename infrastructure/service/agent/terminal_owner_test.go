package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
)

// terminalChildEnv marks the test-binary child the terminal tests spawn.
const terminalChildEnv = "NUSA_TERM_CHILD"

// TestTerminalChildSleeps is not a real test: the lifecycle tests re-exec
// this binary with -test.run=^TestTerminalChildSleeps$ and the env marker
// as a terminal child that blocks until killed — a long-running command on
// every platform. In the suite itself it skips.
func TestTerminalChildSleeps(t *testing.T) {
	if os.Getenv(terminalChildEnv) != "1" {
		t.Skip("helper process, not a real test")
	}
	time.Sleep(time.Hour)
}

// terminalCreateRaw builds a terminal/create request for the helper child.
func terminalCreateRaw(t *testing.T, sessionID, cwd string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(acp.TerminalCreateRequest{
		SessionID: sessionID,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestTerminalChildSleeps$"},
		Cwd:       cwd,
		Env:       []acp.EnvVar{{Name: terminalChildEnv, Value: "1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func procOf(t *testing.T, rt *Runtime, agentID string) *proc {
	t.Helper()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p := rt.procs[agentID]
	if p == nil {
		t.Fatal("no agent process")
	}
	return p
}

func termByID(t *testing.T, tm *TerminalManager, id string) *terminal {
	t.Helper()
	tm.mu.Lock()
	defer tm.mu.Unlock()
	term := tm.terms[id]
	if term == nil {
		t.Fatalf("no terminal %q", id)
	}
	return term
}

func termRunning(term *terminal) bool {
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.running
}

func procRegistered(rt *Runtime, agentID string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.procs[agentID] != nil
}

// A process exit forgets the agent's terminals: the command's process is
// gone and its lease finished — running=false is set only after
// lease.Finish ran, so observing it proves both.
func TestForgetProcEndsTheAgentsRunningTerminal(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	p := procOf(t, rt, in.Agent.ID())
	t.Cleanup(func() { rt.terms.CloseFor(p, "") })

	cwd := t.TempDir()
	res, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, "acp-s1", cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	term := termByID(t, rt.terms, res.(acp.TerminalCreateResponse).TerminalID)
	if !termRunning(term) {
		t.Fatal("the terminal is not running")
	}

	rt.forgetProc(p)

	waitFor(t, "the terminal to die with its process", func() bool {
		return !termRunning(term)
	})
	term.mu.Lock()
	exit := term.exit
	term.mu.Unlock()
	if exit == nil {
		t.Fatal("the terminal ended without an exit status")
	}
	rt.terms.mu.Lock()
	_, registered := rt.terms.terms[term.id]
	rt.terms.mu.Unlock()
	if registered {
		t.Fatal("CloseFor left the terminal registered")
	}
}

// Release ends only the released session's terminals: another session's
// terminal on the same process keeps running.
func TestReleaseEndsOnlyItsSessionsTerminals(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	s := rt.sessions[in.Conversation.ID()]
	rt.mu.Unlock()
	if s == nil {
		t.Fatal("no session after the prompt")
	}
	p := s.proc
	t.Cleanup(func() { rt.terms.CloseFor(p, "") })

	cwd := t.TempDir()
	mine, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, s.acpID, cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	other, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, "acp-unrelated", cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	termMine := termByID(t, rt.terms, mine.(acp.TerminalCreateResponse).TerminalID)
	termOther := termByID(t, rt.terms, other.(acp.TerminalCreateResponse).TerminalID)

	rt.Release(ctx, in.Conversation.ID())

	waitFor(t, "the session's terminal to die", func() bool {
		return !termRunning(termMine)
	})
	if termRunning(termOther) == false {
		t.Fatal("Release killed another session's terminal")
	}
	rt.terms.mu.Lock()
	_, otherRegistered := rt.terms.terms[termOther.id]
	rt.terms.mu.Unlock()
	if !otherRegistered {
		t.Fatal("Release forgot another session's terminal")
	}
}

// The idle reaper leaves a process alone while its agent has a terminal
// running — the command may be the agent's work with no RPC in flight —
// and reaps it once the terminal has ended.
func TestReapIdleLeavesThenReapsAProcWithATerminal(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	p := procOf(t, rt, in.Agent.ID())
	t.Cleanup(func() { rt.terms.CloseFor(p, "") })

	cwd := t.TempDir()
	res, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, "acp-s1", cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	term := termByID(t, rt.terms, res.(acp.TerminalCreateResponse).TerminalID)

	rt.ReapIdle(0)
	if !procRegistered(rt, in.Agent.ID()) {
		t.Fatal("the reaper stopped a process with a running terminal")
	}

	rt.terms.kill(term)
	waitFor(t, "the terminal to end", func() bool {
		return !termRunning(term)
	})
	rt.ReapIdle(0)
	if procRegistered(rt, in.Agent.ID()) {
		t.Fatal("the reaper kept a process whose terminal ended")
	}
}

// Past backgroundTaskIdleCeiling the reaper stops holding the process even
// though its terminal still runs — stopping the process kills the terminal
// through OnExit → forgetProc → CloseFor.
func TestReapIdleReapsAPastCeilingProcAndItsTerminal(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	p := procOf(t, rt, in.Agent.ID())
	t.Cleanup(func() { rt.terms.CloseFor(p, "") })

	cwd := t.TempDir()
	res, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, "acp-s1", cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	term := termByID(t, rt.terms, res.(acp.TerminalCreateResponse).TerminalID)

	p.mu.Lock()
	p.lastUse = time.Now().Add(-backgroundTaskIdleCeiling - time.Minute)
	p.mu.Unlock()

	rt.ReapIdle(0)
	if procRegistered(rt, in.Agent.ID()) {
		t.Fatal("the reaper kept a process past the terminal ceiling")
	}
	waitFor(t, "the terminal to die with its process", func() bool {
		return !termRunning(term)
	})
}

// A create that lands after its owner died answers an error and leaves no
// running process: the terminal is killed, forgotten and reaped — the exit
// update arrives only after cmd.Wait returned, so receiving it proves the
// child is gone.
func TestCreateOnADeadOwnerIsRefused(t *testing.T) {
	tm := NewTerminalManager(slog.Default(), func() string { return os.Getenv("PATH") }, nil)
	owner := &proc{}
	owner.mu.Lock()
	owner.dead = true
	owner.mu.Unlock()

	dir := t.TempDir()
	exits := make(chan TerminalUpdate, 1)
	res, rpcErr := tm.Handle(context.Background(), owner, "terminal/create",
		terminalCreateRaw(t, "acp-s1", dir), []string{dir},
		func(u TerminalUpdate) {
			if u.ExitStatus != nil {
				exits <- u
			}
		})
	if rpcErr == nil {
		t.Fatalf("create on a dead owner = %v, want an error", res)
	}
	if rpcErr.Code != acp.CodeInternalError || rpcErr.Message != "the agent process has exited" {
		t.Fatalf("rpc error = %+v, want internal error 'the agent process has exited'", rpcErr)
	}
	tm.mu.Lock()
	registered := len(tm.terms)
	tm.mu.Unlock()
	if registered != 0 {
		t.Fatal("the refused terminal stayed registered")
	}
	select {
	case <-exits:
	case <-time.After(10 * time.Second):
		t.Fatal("the refused terminal's process was never reaped")
	}
}

// A refused lease logs the could-not-start warning with the program name
// only, and the RPC error carries the cause.
func TestCreateWithARefusedLeaseLogsAndNamesTheCause(t *testing.T) {
	var logs bytes.Buffer
	tm := NewTerminalManager(
		slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		func() string { return os.Getenv("PATH") },
		&workload.Supervisor{}, // zero value: no hard mode, so Lease refuses
	)
	dir := t.TempDir()
	raw, err := json.Marshal(acp.TerminalCreateRequest{
		SessionID: "acp-s1",
		Command:   "prog --flag-secret",
		Cwd:       dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, rpcErr := tm.Handle(context.Background(), &proc{}, "terminal/create", raw, []string{dir}, nil)
	if rpcErr == nil {
		t.Fatalf("create = %v, want a refusal", res)
	}
	if !strings.Contains(rpcErr.Message, "unavailable") {
		t.Fatalf("rpc error = %q, want the refusal's cause", rpcErr.Message)
	}
	out := logs.String()
	if !strings.Contains(out, "agent terminal could not start") {
		t.Fatalf("log = %q, want the could-not-start warning", out)
	}
	if !strings.Contains(out, "command=prog") {
		t.Fatalf("log = %q, want the program name", out)
	}
	if strings.Contains(out, "flag-secret") {
		t.Fatalf("log = %q leaked the command's arguments", out)
	}
}

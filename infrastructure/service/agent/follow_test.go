package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// heldFixture opens a live agent session for the room and returns the
// session, its notification handler, and a send func that feeds raw
// session/update frames the way the wire would.
func heldFixture(t *testing.T, ctx context.Context, rt *Runtime, in dservice.AgentPrompt) (*session, *handler, func(string)) {
	t.Helper()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	s := rt.sessions[in.Conversation.ID()]
	rt.mu.Unlock()
	if s == nil {
		t.Fatal("no live session after the opening prompt")
	}
	h := &handler{runtime: rt, proc: s.proc}
	s.mu.Lock()
	seq := s.configSeq
	s.mu.Unlock()
	return s, h, func(update string) {
		seq++
		h.OnNotification("session/update", s.acpID, json.RawMessage(update), seq)
	}
}

func followOf(in dservice.AgentPrompt) dservice.AgentFollow {
	return dservice.AgentFollow{Agent: in.Agent, Conversation: in.Conversation, Workspace: in.Workspace}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// allowFirst answers every approval request with its first allow option.
func allowFirst(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
	for _, o := range req.Options() {
		if strings.HasPrefix(o.Choice.String(), "allow") {
			return o.ID, nil
		}
	}
	return "", nil
}

const heldOrigin = `{"sessionUpdate":"usage_update","used":100,"size":200,"_meta":{"_claude/origin":{"kind":"task-notification","producer":"session-task","runId":"r1"}}}`

func heldChunk(text string) string {
	return `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"` + text + `"}}`
}

func heldCount(s *session) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.held)
}

func heldRunOpen(s *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, run := range s.held {
		if !run.isClosed() {
			return true
		}
	}
	return false
}

func heldRunClosed(s *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.held) == 0 {
		return false
	}
	for _, run := range s.held {
		if !run.isClosed() {
			return false
		}
	}
	return true
}

// A run the agent started on its own — a finished background task waking
// it — is buffered while no turn runs, and Follow records it like a
// prompted turn: one assistant message carrying the tool call and the
// text. With nothing held, Follow is a no-op.
func TestFollowRecordsAHeldRun(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)
	_ = s

	lastID := in.Conversation.Last().ID()
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().ID(); got != lastID {
		t.Fatal("Follow with nothing held appended a message")
	}

	send(`{"sessionUpdate":"tool_call","toolCallId":"tc-1","title":"Check result","name":"bash","kind":"execute","status":"in_progress","rawInput":{"command":"cat result"}}`)
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","rawOutput":"done"}`)
	send(heldChunk("The background job finished."))
	send(heldOrigin)

	rec := &recorder{}
	if err := rt.Follow(ctx, followOf(in), rec.handle, nil); err != nil {
		t.Fatal(err)
	}
	last := in.Conversation.Last()
	if last.Role() != enum.RoleAssistant || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("followed message role=%s finish=%s", last.Role(), last.FinishReason())
	}
	if !strings.Contains(last.Content(), "The background job finished.") {
		t.Fatalf("followed content = %q", last.Content())
	}
	calls := last.ToolCalls()
	if len(calls) != 1 || calls[0].Output() != "done" {
		t.Fatalf("followed tool calls = %+v", calls)
	}

	// The run was consumed: a second Follow finds nothing held.
	followedID := last.ID()
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().ID(); got != followedID {
		t.Fatal("a second Follow appended another message")
	}
}

// Follow attaches while the run is still streaming: what was buffered
// replays first, the rest arrives live — no duplicate, no loss, order kept.
func TestFollowAttachedMidRun(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call","toolCallId":"tc-1","title":"Check","name":"bash","kind":"execute","status":"in_progress"}`)
	send(heldChunk("The background "))

	rec := &recorder{}
	followErr := make(chan error, 1)
	go func() { followErr <- rt.Follow(ctx, followOf(in), rec.handle, nil) }()
	waitFor(t, "the follow to attach", func() bool { return s.activeTurn() != nil })

	send(heldChunk("job finished."))
	send(heldChunk(" All done."))
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","rawOutput":"done"}`)
	send(heldOrigin)

	if err := <-followErr; err != nil {
		t.Fatal(err)
	}
	last := in.Conversation.Last()
	want := "The background job finished. All done."
	if last.Content() != want {
		t.Fatalf("followed content = %q, want %q", last.Content(), want)
	}
	if calls := last.ToolCalls(); len(calls) != 1 || calls[0].Output() != "done" {
		t.Fatalf("followed tool calls = %+v", calls)
	}
}

// A permission question that arrives while a held run waits for a sink is
// answered by whoever attaches — here the Follow's approver.
func TestHeldRunPermissionWaitsForAFollow(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, h, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call","toolCallId":"perm-1","title":"Write file","kind":"edit","status":"in_progress"}`)
	send(heldChunk("asking"))

	permParams := json.RawMessage(`{"sessionId":"` + s.acpID + `","toolCall":{"toolCallId":"perm-1","title":"Write file","kind":"edit","rawInput":{"file_path":"/tmp/x"}},"options":[{"optionId":"allow","name":"Allow once","kind":"allow_once"},{"optionId":"reject","name":"Reject","kind":"reject_once"}]}`)
	type permResult struct {
		res any
		rpc *acp.RPCError
	}
	answered := make(chan permResult, 1)
	go func() {
		res, rpcErr := h.OnRequest(ctx, "session/request_permission", permParams)
		answered <- permResult{res, rpcErr}
	}()
	// No turn is attached: the request must wait rather than cancel.
	select {
	case r := <-answered:
		t.Fatalf("permission answered before a sink attached: %+v", r.res)
	case <-time.After(100 * time.Millisecond):
	}

	var mu sync.Mutex
	var asked []valueobject.ApprovalRequest
	approve := func(ctx context.Context, req valueobject.ApprovalRequest) (string, error) {
		mu.Lock()
		asked = append(asked, req)
		mu.Unlock()
		return allowFirst(ctx, req)
	}
	followErr := make(chan error, 1)
	go func() { followErr <- rt.Follow(ctx, followOf(in), nil, approve) }()
	waitFor(t, "the permission to reach the follow's approver", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(asked) == 1
	})

	select {
	case r := <-answered:
		resp, ok := r.res.(acp.PermissionResponse)
		if !ok || r.rpc != nil || resp.Outcome.OptionID != "allow" {
			t.Fatalf("permission result = %+v rpc=%v", r.res, r.rpc)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the held permission was not answered")
	}
	send(heldOrigin)
	if err := <-followErr; err != nil {
		t.Fatal(err)
	}
}

// With no sink ever attaching, the held permission request is cancelled
// after the bounded wait — not left hanging for the agent.
func TestHeldRunPermissionTimesOutUnanswered(t *testing.T) {
	old := heldRequestTimeout
	heldRequestTimeout = 80 * time.Millisecond
	defer func() { heldRequestTimeout = old }()

	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, h, send := heldFixture(t, ctx, rt, in)
	send(heldChunk("working"))

	permParams := json.RawMessage(`{"sessionId":"` + s.acpID + `","toolCall":{"toolCallId":"perm-1","title":"Write file","kind":"edit"},"options":[{"optionId":"allow","name":"Allow once","kind":"allow_once"}]}`)
	start := time.Now()
	res, rpcErr := h.OnRequest(ctx, "session/request_permission", permParams)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	resp, ok := res.(acp.PermissionResponse)
	if !ok || resp.Outcome.Outcome != "cancelled" {
		t.Fatalf("permission result = %+v, want cancelled", res)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("cancelled after %v — the held-run wait never happened", elapsed)
	}
}

// A Prompt that claims the session while a run is held absorbs it: the
// buffered updates replay into the prompt's own message, the held run is
// dropped, and a later Follow finds nothing.
func TestPromptAbsorbsAHeldRun(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	_, _, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call","toolCallId":"held-1","title":"Held call","name":"bash","kind":"execute","status":"in_progress"}`)
	send(heldChunk("held note: "))
	send(heldChunk("task finished"))

	next(t, &in, "what happened?")
	if err := rt.Prompt(ctx, in, nil, allowFirst); err != nil {
		t.Fatal(err)
	}
	last := in.Conversation.Last()
	if !strings.Contains(last.Content(), "held note: task finished") {
		t.Fatalf("absorbed content missing from %q", last.Content())
	}
	found := false
	for _, c := range last.ToolCalls() {
		if c.ID() == "held-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the held tool call was not absorbed: %+v", last.ToolCalls())
	}

	followedID := last.ID()
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().ID(); got != followedID {
		t.Fatal("Follow after an absorbed run appended a message")
	}
}

// A permission held during an agent-started run is answered by the
// approver of the Prompt that absorbs the run — the sink that claimed it.
func TestHeldRunPermissionMovesToTheAbsorbingPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, h, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call","toolCallId":"perm-1","title":"Write file","kind":"edit","status":"in_progress"}`)

	permParams := json.RawMessage(`{"sessionId":"` + s.acpID + `","toolCall":{"toolCallId":"perm-1","title":"Write file","kind":"edit","rawInput":{"file_path":"/tmp/x"}},"options":[{"optionId":"allow","name":"Allow once","kind":"allow_once"},{"optionId":"reject","name":"Reject","kind":"reject_once"}]}`)
	type permResult struct {
		res any
		rpc *acp.RPCError
	}
	answered := make(chan permResult, 1)
	go func() {
		res, rpcErr := h.OnRequest(ctx, "session/request_permission", permParams)
		answered <- permResult{res, rpcErr}
	}()
	// Let the request settle into its wait before the prompt claims.
	time.Sleep(100 * time.Millisecond)
	select {
	case r := <-answered:
		t.Fatalf("permission answered before the prompt attached: %+v", r.res)
	default:
	}

	var mu sync.Mutex
	var asked []valueobject.ApprovalRequest
	promptApprove := func(ctx context.Context, req valueobject.ApprovalRequest) (string, error) {
		mu.Lock()
		asked = append(asked, req)
		mu.Unlock()
		return allowFirst(ctx, req)
	}
	next(t, &in, "carry on")
	if err := rt.Prompt(ctx, in, nil, promptApprove); err != nil {
		t.Fatal(err)
	}

	select {
	case r := <-answered:
		resp, ok := r.res.(acp.PermissionResponse)
		if !ok || r.rpc != nil || resp.Outcome.OptionID != "allow" {
			t.Fatalf("permission result = %+v rpc=%v", r.res, r.rpc)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the held permission was not answered")
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, req := range asked {
		if req.CallID() == "perm-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the prompt's approver never saw perm-1: %+v", asked)
	}
}

// OnAgentRun fires exactly once per agent-started run — not per update.
func TestOnAgentRunFiresOncePerHeldRun(t *testing.T) {
	var mu sync.Mutex
	var convs []string
	opts := Options{ClientName: "nusashell-test", ClientVersion: "0",
		OnAgentRun: func(id string) {
			mu.Lock()
			convs = append(convs, id)
			mu.Unlock()
		}}
	rt, in := setupWith(t, "hello", opts)
	ctx := timeout(t)
	_, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("one"))
	waitFor(t, "the first run notice", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(convs) == 1
	})
	send(heldChunk("two"))
	send(heldOrigin)
	// A closed run's next activity opens a second run — one more notice.
	send(heldChunk("three"))
	waitFor(t, "the second run notice", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(convs) == 2
	})
	send(heldChunk("four"))
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(convs) != 2 || convs[0] != in.Conversation.ID() || convs[1] != in.Conversation.ID() {
		t.Fatalf("OnAgentRun calls = %v, want the room's id twice", convs)
	}
}

// Without an origin marker the run still ends: heldQuietWindow of
// silence with no tool call pending closes it, and a lone usage_update
// never opens one.
func TestHeldRunQuietClose(t *testing.T) {
	old := heldQuietWindow
	heldQuietWindow = 60 * time.Millisecond
	defer func() { heldQuietWindow = old }()

	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"usage_update","used":5,"size":10}`)
	if heldRunOpen(s) {
		t.Fatal("a lone usage_update opened a held run")
	}
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}

	send(heldChunk("partial answer"))
	waitFor(t, "the quiet close", func() bool { return heldRunClosed(s) })
	rec := &recorder{}
	if err := rt.Follow(ctx, followOf(in), rec.handle, nil); err != nil {
		t.Fatal(err)
	}
	last := in.Conversation.Last()
	if !strings.Contains(last.Content(), "partial answer") {
		t.Fatalf("content = %q", last.Content())
	}
}

// The quiet window waits for open tool calls: a run whose last update
// left a call pending stays open past the window until the call settles.
func TestHeldRunQuietWaitsForPendingTools(t *testing.T) {
	old := heldQuietWindow
	heldQuietWindow = 60 * time.Millisecond
	defer func() { heldQuietWindow = old }()

	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call","toolCallId":"tc-open","title":"Long work","name":"bash","kind":"execute","status":"in_progress"}`)
	time.Sleep(3 * heldQuietWindow)
	if !heldRunOpen(s) {
		t.Fatal("the run closed while a tool call was still pending")
	}
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"tc-open","status":"completed","rawOutput":"done"}`)
	waitFor(t, "the quiet close after the call settled", func() bool { return heldRunClosed(s) })
}

// Two agent-initiated runs can finish before anyone follows: the queue
// keeps both, and each Follow records the oldest unclaimed run in order.
func TestFollowRecordsQueuedRunsInOrder(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("first run says "))
	send(heldChunk("one"))
	send(heldOrigin)
	send(heldChunk("second run says "))
	send(heldChunk("two"))
	send(heldOrigin)
	if got := heldCount(s); got != 2 {
		t.Fatalf("held runs = %d, want 2", got)
	}

	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if last := in.Conversation.Last(); !strings.Contains(last.Content(), "first run says one") {
		t.Fatalf("first followed content = %q", last.Content())
	}
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if last := in.Conversation.Last(); !strings.Contains(last.Content(), "second run says two") {
		t.Fatalf("second followed content = %q", last.Content())
	}
	followedID := in.Conversation.Last().ID()
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().ID(); got != followedID {
		t.Fatal("a third Follow appended another message")
	}
}

// A Prompt that finds several held runs drains them all in order into its
// own message — the agent merged them into the turn anyway.
func TestPromptDrainsEveryHeldRun(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("first run says "))
	send(heldChunk("one"))
	send(heldOrigin)
	send(heldChunk("second run says "))
	send(heldChunk("two"))
	send(heldOrigin)
	if got := heldCount(s); got != 2 {
		t.Fatalf("held runs = %d, want 2", got)
	}

	next(t, &in, "status?")
	if err := rt.Prompt(ctx, in, nil, allowFirst); err != nil {
		t.Fatal(err)
	}
	content := in.Conversation.Last().Content()
	first := strings.Index(content, "first run says one")
	second := strings.Index(content, "second run says two")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("drained content out of order or missing: %q", content)
	}
	followedID := in.Conversation.Last().ID()
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().ID(); got != followedID {
		t.Fatal("Follow after a drained queue appended a message")
	}
}

// A cancelled Follow asks the agent to stop and keeps waiting — bounded
// by cancelGrace — for the run to close, so the post-cancel frames land
// on its sink instead of opening a phantom held run.
func TestFollowCancelWaitsForTheRunToClose(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("partial answer"))

	fctx, fcancel := context.WithCancel(context.Background())
	followErr := make(chan error, 1)
	go func() { followErr <- rt.Follow(fctx, followOf(in), nil, nil) }()
	waitFor(t, "the follow to attach", func() bool { return s.activeTurn() != nil })

	fcancel()
	// Give the cancel a moment to reach the wait, then the agent's
	// post-cancel frames: they belong to the still-open run.
	time.Sleep(50 * time.Millisecond)
	send(heldChunk(" after cancel"))
	send(heldOrigin)

	select {
	case err := <-followErr:
		if code := apperror.As(err).StatusCode(); code != 408 {
			t.Fatalf("follow after cancel = %v (status %d), want 408", err, code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled follow did not return")
	}
	if got := heldCount(s); got != 0 {
		t.Fatalf("held runs after the cancelled follow = %d, want 0 — a phantom run opened", got)
	}
	last := in.Conversation.Last()
	if !strings.Contains(last.Content(), "after cancel") {
		t.Fatalf("post-cancel frames missed the sink: %q", last.Content())
	}
	if last.FinishReason() != enum.FinishReasonInterrupted {
		t.Fatalf("finish = %s, want interrupted", last.FinishReason())
	}
}

// The reaper leaves a process alone while a held run waits unclaimed —
// held updates never touch lastUse, and the Follow job has no deadline.
func TestReapIdleHoldsAProcWithAnUnclaimedHeldRun(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("agent working alone"))
	if got := heldCount(s); got != 1 {
		t.Fatalf("held runs = %d, want 1", got)
	}
	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] == nil {
		t.Fatal("the reaper stopped a process holding an unclaimed run")
	}

	// Once a Follow claims and records it, nothing holds the process.
	send(heldOrigin)
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := heldCount(s); got != 0 {
		t.Fatalf("held runs after follow = %d, want 0", got)
	}
	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] != nil {
		t.Fatal("the reaper kept a process whose held run was followed")
	}
}

// The idle reaper leaves a process alone while its session counts an
// agent-launched background task inside the ceiling. Task ids dedupe and
// retire oldest-first — each task-notification terminator names none.
func TestReapIdleHoldsAProcWithAnOpenBackgroundTask(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	bgUpdate := func(taskID string) string {
		return `{"sessionUpdate":"tool_call_update","toolCallId":"tc-` + taskID + `","status":"completed","_meta":{"claudeCode":{"toolResponse":{"backgroundTaskId":"` + taskID + `"}}}}`
	}
	openTasks := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return append([]string(nil), s.bgTasks...)
	}

	send(bgUpdate("task-1"))
	send(bgUpdate("task-1")) // the launch's updates repeat: count once
	send(bgUpdate("task-2"))
	if got := openTasks(); len(got) != 2 || got[0] != "task-1" || got[1] != "task-2" {
		t.Fatalf("open background tasks = %v, want [task-1 task-2]", got)
	}

	// The same frames opened a held run; follow it so only the task set
	// decides the reaper from here.
	send(heldOrigin)
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := openTasks(); len(got) != 1 || got[0] != "task-2" {
		t.Fatalf("open background tasks after one notification = %v, want [task-2]", got)
	}

	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] == nil {
		t.Fatal("the reaper stopped a process whose second task is still open")
	}

	send(heldOrigin)
	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] != nil {
		t.Fatal("the reaper kept a process whose background tasks all finished")
	}
}

// Past the ceiling the reaper stops holding the process even though the
// task count is still open — the agent had its window.
func TestReapIdleReleasesAProcPastTheBackgroundCeiling(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(`{"sessionUpdate":"tool_call_update","toolCallId":"tc-bg","status":"completed","_meta":{"claudeCode":{"toolResponse":{"backgroundTaskId":"task-1"}}}}`)
	// The launch update opened a held run too; clear it so only the task
	// set's age decides the reaper here.
	s.mu.Lock()
	s.held = nil
	s.lastBackground = time.Now().Add(-7 * time.Hour)
	s.mu.Unlock()

	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] != nil {
		t.Fatal("the reaper kept a process past the background-task ceiling")
	}
}

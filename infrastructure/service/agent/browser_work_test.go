package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	workspacerepo "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// browserWorkText is the exact context block the guidance rides in.
func browserWorkText() string {
	return "Browser work from NusaShell — standing context, not part of the owner's message.\n\n" + prompt.SystemPrompt("browser-work")
}

// promptBlockSets returns the text of every prompt_blocks_json line the
// fake traced, one entry per session/prompt call, in wire order.
func promptBlockSets(t *testing.T, trace string) [][]string {
	t.Helper()
	var out [][]string
	for line := range strings.SplitSeq(readTrace(t, trace), "\n") {
		raw, ok := strings.CutPrefix(line, "prompt_blocks_json ")
		if !ok {
			continue
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &blocks); err != nil {
			t.Fatalf("prompt blocks do not decode: %v", err)
		}
		texts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			texts = append(texts, b.Text)
		}
		out = append(out, texts)
	}
	return out
}

// browserWorkIndex answers where the guidance block sits in one prompt's
// block list, or -1.
func browserWorkIndex(blocks []string) int {
	for i, text := range blocks {
		if strings.HasPrefix(text, "Browser work from NusaShell") {
			return i
		}
	}
	return -1
}

// ownerIndex answers where the owner's own text sits — the last block —
// so a test can prove the guidance lands ahead of it.
func ownerIndex(blocks []string, owner string) int {
	for i, block := range slices.Backward(blocks) {
		if block == owner {
			return i
		}
	}
	return -1
}

// browserWorkPrompt builds the ordinary input promptBlocks renders for a
// unit-level session.
func browserWorkPrompt(t *testing.T, text string) dservice.AgentPrompt {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	return dservice.AgentPrompt{Conversation: mustRoom(t), Inputs: []entity.Message{msg}}
}

// A normal prompt on an attachment that has not acknowledged the guidance
// carries it once, ahead of the owner's input; a slash command and a
// one-off instruction override carry nothing and acknowledge nothing.
func TestBrowserWorkBlockRidesNormalPrompts(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Workspace: workspacerepo.NewLocal()})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	s := quietSession()

	blocks, taken := rt.promptBlocks(context.Background(), browserWorkPrompt(t, "hello"), s)
	if !taken.browserWork || taken.browserWorkGeneration != 0 {
		t.Fatalf("taken = %+v, want the guidance taken at generation 0", taken)
	}
	if n := countPrefix(blocks, "Browser work from NusaShell"); n != 1 {
		t.Fatalf("browser-work blocks = %d, want 1", n)
	}
	texts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		texts = append(texts, b.Text)
	}
	workAt, ownerAt := browserWorkIndex(texts), ownerIndex(texts, "hello")
	if workAt < 0 || ownerAt < 0 || workAt > ownerAt {
		t.Fatalf("guidance must precede the owner's input: work=%d owner=%d blocks=%q", workAt, ownerAt, texts)
	}
	if blocks[workAt].Text != browserWorkText() {
		t.Fatalf("browser-work block = %q", blocks[workAt].Text)
	}

	// The agent answered: the attachment has acknowledged the guidance.
	s.mu.Lock()
	s.browserWorkSeen = true
	s.mu.Unlock()
	_, taken = rt.promptBlocks(context.Background(), browserWorkPrompt(t, "again"), s)
	if taken.browserWork {
		t.Fatal("an acknowledged attachment took the guidance again")
	}

	// A slash command and a one-off override on an unseen session take
	// nothing either — the guidance stays owed.
	s.browserWorkSeen = false
	command := browserWorkPrompt(t, "/compact")
	_, taken = rt.promptBlocks(context.Background(), command, s)
	if taken.browserWork {
		t.Fatal("a slash command took the browser-work guidance")
	}
	override := browserWorkPrompt(t, "hello")
	override.Instructions = "CUSTOM INSTRUCTIONS"
	_, taken = rt.promptBlocks(context.Background(), override, s)
	if taken.browserWork {
		t.Fatal("an instruction override took the browser-work guidance")
	}
}

// A completed compaction makes the guidance owed again under a new
// generation; every other status leaves the acknowledged state alone.
func TestBrowserWorkCompactionReset(t *testing.T) {
	_, s, h := compactionRig(t)
	in := browserWorkPrompt(t, "hello")

	s.mu.Lock()
	s.browserWorkSeen = true
	s.mu.Unlock()
	for _, status := range []string{"in_progress", "failed", "cancelled"} {
		deliverCompaction(h, s.acpID, "c-"+status, status)
		s.mu.Lock()
		seen, gen := s.browserWorkSeen, s.browserWorkGeneration
		s.mu.Unlock()
		if !seen || gen != 0 {
			t.Fatalf("%s changed the browser-work state: seen=%v gen=%d", status, seen, gen)
		}
		if _, taken := New(Options{}).promptBlocks(context.Background(), in, s); taken.browserWork {
			t.Fatalf("%s made the guidance owed", status)
		}
	}

	deliverCompaction(h, s.acpID, "c-ok", "completed")
	s.mu.Lock()
	seen, gen := s.browserWorkSeen, s.browserWorkGeneration
	s.mu.Unlock()
	if seen || gen != 1 {
		t.Fatalf("completed compaction: seen=%v gen=%d, want false/1", seen, gen)
	}
	_, taken := New(Options{}).promptBlocks(context.Background(), in, s)
	if !taken.browserWork || taken.browserWorkGeneration != 1 {
		t.Fatalf("taken = %+v, want the guidance owed at generation 1", taken)
	}

	// A completion replayed under an id already folded resets nothing;
	// a new id resets again, and an empty id — no identity to dedupe on —
	// resets every time.
	deliverCompaction(h, s.acpID, "c-ok", "completed")
	s.mu.Lock()
	seen, gen = s.browserWorkSeen, s.browserWorkGeneration
	s.mu.Unlock()
	if seen || gen != 1 {
		t.Fatalf("replayed compaction id: seen=%v gen=%d, want false/1", seen, gen)
	}
	for _, id := range []string{"c-ok2", "", ""} {
		deliverCompaction(h, s.acpID, id, "completed")
	}
	s.mu.Lock()
	gen = s.browserWorkGeneration
	ids := len(s.browserWorkCompactions)
	s.mu.Unlock()
	if gen != 4 || ids != 2 {
		t.Fatalf("gen=%d ids=%d, want 4/2 — c-ok deduped, c-ok2 plus two empty resets", gen, ids)
	}
}

// With system-prompt support the guidance rides prompt blocks — never the
// session/new system prompt — once per attachment.
func TestBrowserWorkReachesSystemPromptSession(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, sys := sessionSystemPrompt(t, trace)
	if strings.Contains(sys, "Browser work from NusaShell") || strings.Contains(sys, "rather than a separate headless browser") {
		t.Fatalf("session/new system prompt carries the browser-work guidance:\n%s", sys)
	}
	sets := promptBlockSets(t, trace)
	if len(sets) != 1 {
		t.Fatalf("prompt block sets = %d, want 1", len(sets))
	}
	if at := browserWorkIndex(sets[0]); at < 0 || at > ownerIndex(sets[0], "hello") {
		t.Fatalf("first prompt lacks the guidance ahead of the owner input: %q", sets[0])
	}

	next(t, &in, "again")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets = promptBlockSets(t, trace)
	if len(sets) != 2 {
		t.Fatalf("prompt block sets = %d, want 2", len(sets))
	}
	if at := browserWorkIndex(sets[1]); at >= 0 {
		t.Fatalf("the acknowledged attachment repeated the guidance: %q", sets[1])
	}
}

// An agent without system-prompt support gets the same block in the same
// place — prompt context ahead of the owner's input.
func TestBrowserWorkReachesPreambleSession(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets := promptBlockSets(t, trace)
	if len(sets) != 1 {
		t.Fatalf("prompt block sets = %d, want 1", len(sets))
	}
	if at := browserWorkIndex(sets[0]); at < 0 || at > ownerIndex(sets[0], "hello") {
		t.Fatalf("first prompt lacks the guidance ahead of the owner input: %q", sets[0])
	}

	next(t, &in, "again")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets = promptBlockSets(t, trace)
	if len(sets) != 2 || browserWorkIndex(sets[1]) >= 0 {
		t.Fatalf("prompt block sets = %v, want the guidance only on the first", sets)
	}
}

// lifecycleParams returns the raw params of the first traced lifecycle
// request for method — session/new, session/load, session/resume.
func lifecycleParams(t *testing.T, trace, method string) string {
	t.Helper()
	for line := range strings.SplitSeq(readTrace(t, trace), "\n") {
		if raw, ok := strings.CutPrefix(line, "lifecycle "+method+" "); ok {
			return raw
		}
	}
	t.Fatalf("no %s request traced", method)
	return ""
}

// lifecycleSystemPrompt decodes the systemPrompt a lifecycle request
// carried, the same shape session/new and session/load share.
func lifecycleSystemPrompt(t *testing.T, params string) (mode, text string) {
	t.Helper()
	var req tracedNewSession
	if err := json.Unmarshal([]byte(params), &req); err != nil {
		t.Fatalf("lifecycle params do not decode: %v", err)
	}
	if req.SystemPrompt == nil || len(req.SystemPrompt.Content) != 1 {
		t.Fatalf("lifecycle system prompt = %+v", req.SystemPrompt)
	}
	return req.SystemPrompt.Mode, req.SystemPrompt.Content[0].Text
}

// A restored or reattached session is a new attachment: unseen, so its
// next ordinary prompt carries the guidance once more. The restore itself
// is a session/load whose system prompt is the same standing instructions
// session/new sent — the guidance rides session/prompt blocks only, never
// the lifecycle payload.
func TestBrowserWorkReachesRestoredSession(t *testing.T) {
	rt, in := setup(t, "hello")
	env := map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"}
	trace1 := traceTo(t, in.Agent, env)
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if in.Conversation.AgentSession() == "" {
		t.Fatal("the first prompt recorded no agent session")
	}
	_, newSys := lifecycleSystemPrompt(t, lifecycleParams(t, trace1, "session/new"))

	trace2 := traceTo(t, in.Agent, env)
	rt2 := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt2.Shutdown(context.Background()) })
	if err := rt2.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}

	// The second runtime could only reach the agent through session/load:
	// the fake advertises loadSession and not resume.
	params := lifecycleParams(t, trace2, "session/load")
	if strings.Contains(params, "Browser work from NusaShell") {
		t.Fatalf("the session/load payload carries the guidance:\n%s", params)
	}
	mode, loadSys := lifecycleSystemPrompt(t, params)
	if mode != "append" || loadSys != newSys {
		t.Fatalf("session/load system prompt changed: mode=%q equal=%v", mode, loadSys == newSys)
	}
	sets := promptBlockSets(t, trace2)
	if len(sets) != 1 {
		t.Fatalf("restored prompt block sets = %d, want 1", len(sets))
	}
	if at := browserWorkIndex(sets[0]); at < 0 {
		t.Fatalf("the reattached session did not receive the guidance: %q", sets[0])
	}
}

// A slash command neither carries nor acknowledges the guidance: the
// ordinary input after it still does.
func TestBrowserWorkWaitsOutACommand(t *testing.T) {
	rt, in := setup(t, "/note")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "hello")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets := promptBlockSets(t, trace)
	if len(sets) != 2 {
		t.Fatalf("prompt block sets = %d, want 2", len(sets))
	}
	if at := browserWorkIndex(sets[0]); at >= 0 {
		t.Fatalf("a slash command carried the guidance: %q", sets[0])
	}
	if at := browserWorkIndex(sets[1]); at < 0 {
		t.Fatalf("the input after the command lost the guidance: %q", sets[1])
	}
}

// A one-off instruction override neither carries nor acknowledges the
// guidance — on the same attachment, twice — and the ordinary input after
// it receives the guidance.
func TestBrowserWorkWaitsOutAnOverride(t *testing.T) {
	rt, in := setup(t, "hello")
	in.Instructions = "CUSTOM INSTRUCTIONS"
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "again")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets := promptBlockSets(t, trace)
	if len(sets) != 2 {
		t.Fatalf("prompt block sets = %d, want 2", len(sets))
	}
	for i, set := range sets {
		if at := browserWorkIndex(set); at >= 0 {
			t.Fatalf("override prompt %d carried the guidance: %q", i, set)
		}
	}
	_, sys := sessionSystemPrompt(t, trace)
	if strings.Contains(sys, "Browser work from NusaShell") {
		t.Fatal("the override's system prompt carried the guidance")
	}

	in.Instructions = ""
	next(t, &in, "back to normal")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets = promptBlockSets(t, trace)
	if len(sets) != 3 || browserWorkIndex(sets[2]) < 0 {
		t.Fatalf("the ordinary input after the overrides lacks the guidance: %v", sets)
	}
}

// A prompt the agent never answered — an error, or a turn the owner
// cancelled — leaves the guidance owed: the next ordinary input carries it
// again.
func TestBrowserWorkFailedAndCancelledStayOwed(t *testing.T) {
	t.Run("error", func(t *testing.T) {
		rt, in := setup(t, "please prompt-fails now")
		trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
		if err := rt.Prompt(timeout(t), in, nil, nil); err == nil {
			t.Fatal("the failing prompt succeeded")
		}
		next(t, &in, "hello")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		sets := promptBlockSets(t, trace)
		if len(sets) != 2 || browserWorkIndex(sets[1]) < 0 {
			t.Fatalf("the prompt after the failure lacks the guidance: %v", sets)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		rt, in := setup(t, "please inspect")
		trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
		ctx, cancel := context.WithCancel(context.Background())
		approve := func(actx context.Context, _ valueobject.ApprovalRequest) (string, error) {
			cancel()
			<-actx.Done()
			return "", actx.Err()
		}
		if err := rt.Prompt(ctx, in, nil, approve); err == nil {
			t.Fatal("the cancelled prompt succeeded")
		}
		next(t, &in, "write a poem")
		allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
			opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
			return opt.ID, nil
		}
		if err := rt.Prompt(timeout(t), in, nil, allow); err != nil {
			t.Fatal(err)
		}
		sets := promptBlockSets(t, trace)
		if len(sets) != 2 || browserWorkIndex(sets[1]) < 0 {
			t.Fatalf("the prompt after the cancel lacks the guidance: %v", sets)
		}
	})
}

// A completed compaction makes the attachment owe the guidance again; a
// failed one does not.
func TestBrowserWorkCompactionRedelivery(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		rt, in := setup(t, "hello")
		trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		next(t, &in, "/compact-ok")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		next(t, &in, "again")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		sets := promptBlockSets(t, trace)
		if len(sets) != 3 {
			t.Fatalf("prompt block sets = %d, want 3", len(sets))
		}
		if at := browserWorkIndex(sets[0]); at < 0 {
			t.Fatalf("first prompt lacks the guidance: %q", sets[0])
		}
		if at := browserWorkIndex(sets[1]); at >= 0 {
			t.Fatalf("the compaction command carried the guidance: %q", sets[1])
		}
		if at := browserWorkIndex(sets[2]); at < 0 {
			t.Fatalf("the prompt after the completed compaction lacks the guidance: %q", sets[2])
		}
	})
	t.Run("failed", func(t *testing.T) {
		rt, in := setup(t, "hello")
		trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		next(t, &in, "/compact-fail")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		next(t, &in, "again")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatal(err)
		}
		sets := promptBlockSets(t, trace)
		if len(sets) != 3 {
			t.Fatalf("prompt block sets = %d, want 3", len(sets))
		}
		if at := browserWorkIndex(sets[2]); at >= 0 {
			t.Fatalf("a failed compaction redelivered the guidance: %q", sets[2])
		}
	})
}

// sessionFor returns the runtime's live session for the prompt's
// conversation — the attachment OnStarted callbacks inspect.
func sessionFor(t *testing.T, rt *Runtime, in dservice.AgentPrompt) *session {
	t.Helper()
	rt.mu.Lock()
	s := rt.sessions[in.Conversation.ID()]
	rt.mu.Unlock()
	if s == nil {
		t.Fatal("no live session for the conversation")
	}
	return s
}

// A compaction that completes while the guidance-carrying prompt is in
// flight bumps the generation: that prompt's answer is stale and must not
// mark the guidance read, so the next ordinary prompt carries it once.
// The failed-status control proves only "completed" resets.
func TestBrowserWorkCompactionDuringPrompt(t *testing.T) {
	run := func(t *testing.T, status string, wantRedelivery bool) {
		rt, in := setup(t, "hello")
		trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
		// OnStarted runs after promptBlocks rendered and the request is on
		// the wire, before the agent's answer is read: the compaction lands
		// inside the prompt's own window, deterministically.
		in.OnStarted = func() {
			rt.mu.Lock()
			s := rt.sessions[in.Conversation.ID()]
			rt.mu.Unlock()
			if s != nil {
				deliverCompaction(&handler{runtime: rt, proc: s.proc}, s.acpID, "cmp-mid-flight", status)
			}
		}
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatalf("first prompt: %v", err)
		}
		s := sessionFor(t, rt, in)
		s.mu.Lock()
		seen, gen := s.browserWorkSeen, s.browserWorkGeneration
		s.mu.Unlock()
		in.OnStarted = nil

		next(t, &in, "again")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatalf("second prompt: %v", err)
		}
		next(t, &in, "once more")
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatalf("third prompt: %v", err)
		}
		sets := promptBlockSets(t, trace)
		if len(sets) != 3 {
			t.Fatalf("prompt block sets = %d, want 3", len(sets))
		}
		if at := browserWorkIndex(sets[0]); at < 0 {
			t.Fatalf("first prompt lacks the guidance: %q", sets[0])
		}
		second := browserWorkIndex(sets[1]) >= 0
		if second != wantRedelivery {
			t.Fatalf("second prompt guidance=%v, want %v: %q", second, wantRedelivery, sets[1])
		}
		if at := browserWorkIndex(sets[2]); at >= 0 {
			t.Fatalf("third prompt repeated the guidance: %q", sets[2])
		}
		if status == "completed" {
			if seen || gen != 1 {
				t.Fatalf("after the race: seen=%v gen=%d, want false/1", seen, gen)
			}
		} else if !seen || gen != 0 {
			t.Fatalf("after %s: seen=%v gen=%d, want true/0", status, seen, gen)
		}
	}
	t.Run("completed", func(t *testing.T) { run(t, "completed", true) })
	t.Run("failed", func(t *testing.T) { run(t, "failed", false) })
}

// An agent that answers stopReason "cancelled" while the caller's context
// stays live did not read the guidance: the next ordinary prompt carries
// it again. The cancel rides the same session/cancel notification the
// runtime itself sends, fired deterministically from OnStarted.
func TestBrowserWorkAgentCancelledStaysOwed(t *testing.T) {
	rt, in := setup(t, "please steer-hold now")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	in.OnStarted = func() {
		rt.mu.Lock()
		s := rt.sessions[in.Conversation.ID()]
		rt.mu.Unlock()
		if s != nil {
			_ = s.proc.client.Cancel(s.acpID)
		}
	}
	ctx := timeout(t)
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("the agent-cancelled prompt returned an error: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("the caller context was cancelled")
	}
	in.OnStarted = nil
	s := sessionFor(t, rt, in)
	s.mu.Lock()
	seen := s.browserWorkSeen
	s.mu.Unlock()
	if seen {
		t.Fatal("a cancelled response marked the guidance read")
	}

	next(t, &in, "hello again")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "once more")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	sets := promptBlockSets(t, trace)
	if len(sets) != 3 {
		t.Fatalf("prompt block sets = %d, want 3", len(sets))
	}
	if at := browserWorkIndex(sets[0]); at < 0 {
		t.Fatalf("first prompt lacks the guidance: %q", sets[0])
	}
	if at := browserWorkIndex(sets[1]); at < 0 {
		t.Fatalf("the prompt after the cancel lacks the guidance: %q", sets[1])
	}
	if at := browserWorkIndex(sets[2]); at >= 0 {
		t.Fatalf("the acknowledged attachment repeated the guidance: %q", sets[2])
	}
}

// Completed compactions dedupe by id: a replayed completion must not owe
// the guidance a second time, a new id owes it again, and an empty id —
// no identity to dedupe on — resets on every completion. The sequence
// runs against the real session through the notification seam while real
// prompts carry and acknowledge the guidance.
func TestBrowserWorkCompactionDedup(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	compact := func(id string) {
		s := sessionFor(t, rt, in)
		deliverCompaction(&handler{runtime: rt, proc: s.proc}, s.acpID, id, "completed")
	}
	prompt := func(text string) {
		t.Helper()
		next(t, &in, text)
		if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
			t.Fatalf("prompt %q: %v", text, err)
		}
	}

	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	compact("c1")
	prompt("again")
	compact("c1") // replayed id: must not reset
	prompt("once more")
	compact("c2")
	prompt("next")
	compact("")
	prompt("after empty")
	compact("") // empty ids always reset
	prompt("final")
	prompt("quiet")

	sets := promptBlockSets(t, trace)
	if len(sets) != 7 {
		t.Fatalf("prompt block sets = %d, want 7", len(sets))
	}
	want := []bool{true, true, false, true, true, true, false}
	for i, set := range sets {
		if got := browserWorkIndex(set) >= 0; got != want[i] {
			t.Fatalf("prompt %d guidance=%v, want %v: %q", i, got, want[i], set)
		}
	}
	s := sessionFor(t, rt, in)
	s.mu.Lock()
	gen, ids := s.browserWorkGeneration, len(s.browserWorkCompactions)
	s.mu.Unlock()
	if gen != 4 || ids != 2 {
		t.Fatalf("gen=%d recorded ids=%d, want 4/2 — c1 deduped, c2 and two empty resets counted", gen, ids)
	}
}

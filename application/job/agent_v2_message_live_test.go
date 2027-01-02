package job

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	appserviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// The strings the fake agent's v2-message-test scenario puts on the wire, in
// order: a thought, then the same answer id three times — first whole, then
// longer, then shorter — bracketed by the plan's own updates.
const (
	v2ThoughtText      = "The whole-message form needs no chunk stream."
	v2FirstAnswerText  = "A whole message arrives in one update."
	v2LongerAnswerText = "A whole message arrives in one update, and a later one can replace it."
	v2LastAnswerText   = "Replaced: a whole message replaces what the same id carried."
)

// v2LiveDeps wires the turn the way production does — the real fake ACP binary
// over real stdio, repo agents, repo conversations, the ACP runtime, and a
// telemetry recorder — so one run can read the stored reply and the model_calls
// row it recorded together.
func v2LiveDeps(t *testing.T, tracePath string) (Deps, *aggregate.Conversation, entity.Message, *telemetryFake) {
	t.Helper()
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ACP_TRACE", tracePath)
	if err := a.SetEnv(map[string]string{"FAKE_ACP_TRACE": "env:FAKE_ACP_TRACE"}); err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("v2-live")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(t.TempDir())
	convs := repoconversation.NewConversationRepository(t.TempDir())
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-v2-live", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	calls := &telemetryFake{}
	user, err := entity.NewMessage(enum.RoleUser, "v2-message-test")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), conv.ID(), user); err != nil {
		t.Fatal(err)
	}
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Agents: agents, AgentRuntime: rt, Convs: convs, Calls: calls}, conv, user, calls
}

// One real v2 turn: the stored reply holds only the latest whole-message
// upsert, once, and the telemetry row estimates that same text once.
func TestAgentV2MessageLiveTurnStoresTheLatestUpsert(t *testing.T) {
	tracePath := filepath.Join(t.TempDir(), "fake-acp-trace.txt")
	d, conv, user, calls := v2LiveDeps(t, tracePath)

	emit := func(event.TurnEvent) {}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, user, emit, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	msg := conv.Last()
	if msg.Role() != enum.RoleAssistant {
		t.Fatalf("role = %v, want assistant", msg.Role())
	}
	if msg.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("finish reason = %v, want stop", msg.FinishReason())
	}
	if msg.Content() != v2LastAnswerText {
		t.Fatalf("content = %q, want only the last upsert %q", msg.Content(), v2LastAnswerText)
	}
	if n := strings.Count(msg.Content(), "Replaced:"); n != 1 {
		t.Fatalf("content counts %q %d times, want once: %q", "Replaced:", n, msg.Content())
	}

	parts := msg.Parts()
	if len(parts) != 3 {
		t.Fatalf("parts = %+v, want exactly plan, reasoning, text", parts)
	}
	wantKinds := []string{entity.MessagePartPlan, entity.MessagePartReasoning, entity.MessagePartText}
	for i, want := range wantKinds {
		if parts[i].Kind != want {
			t.Fatalf("part %d kind = %q, want %q (parts %+v)", i, parts[i].Kind, want, parts)
		}
	}
	if parts[2].Text != v2LastAnswerText {
		t.Fatalf("text part = %q, want %q", parts[2].Text, v2LastAnswerText)
	}
	if parts[1].Text != v2ThoughtText {
		t.Fatalf("reasoning part = %q, want %q", parts[1].Text, v2ThoughtText)
	}
	var planEntries []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(parts[0].Text), &planEntries); err != nil {
		t.Fatalf("plan part does not unmarshal: %v (%q)", err, parts[0].Text)
	}
	if len(planEntries) != 1 || planEntries[0].Content != "Answer in whole messages" || planEntries[0].Status != "completed" {
		t.Fatalf("plan entries = %+v, want the last (completed) plan", planEntries)
	}
	for _, p := range parts {
		if strings.Contains(p.Text, v2FirstAnswerText) || strings.Contains(p.Text, v2LongerAnswerText) {
			t.Fatalf("part %q still carries an earlier upsert: %q", p.Kind, p.Text)
		}
	}

	if len(calls.recs) != 1 {
		t.Fatalf("recorded rows = %d, want exactly one", len(calls.recs))
	}
	rec := calls.recs[0]
	if rec.Runtime != enum.RuntimeAgent || rec.RuntimeID != "fake" || rec.Purpose != enum.CallPurposeTurn || rec.Failed {
		t.Fatalf("row identity: %+v", rec)
	}
	if !rec.OutputEstimated {
		t.Fatalf("output estimated = false, want true (the scenario reports no usage): %+v", rec)
	}
	if want := (len(v2ThoughtText) + len(v2LastAnswerText)) / 4; rec.Output != want {
		t.Fatalf("output estimate = %d, want %d (the last text counted once)", rec.Output, want)
	}
	if rec.ModelMS <= 0 {
		t.Fatalf("output span = %d, want > 0", rec.ModelMS)
	}
	// TTFT is not asserted here: this agent answers within the same
	// millisecond as the prompt write on a fast host, and the row's zero then
	// means "no measurable wait", which is the truth. The measured wait is
	// pinned in turn_telemetry_test.go, where the prompt stamp is set in the
	// past.
	if rec.Input != 0 {
		t.Fatalf("input = %d, want 0 (the scenario reports no usage)", rec.Input)
	}

	dir := os.Getenv("V2_MESSAGE_EVIDENCE_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	traceBytes, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	storedParts := make([]map[string]string, 0, len(parts))
	for _, p := range parts {
		storedParts = append(storedParts, map[string]string{"kind": p.Kind, "text": p.Text})
	}
	storedJSON, err := json.MarshalIndent(map[string]any{
		"role":         msg.Role().String(),
		"content":      msg.Content(),
		"finishReason": msg.FinishReason().String(),
		"parts":        storedParts,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	recJSON, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var wireLines []string
	for line := range strings.SplitSeq(string(traceBytes), "\n") {
		if strings.HasPrefix(line, "v2_update ") {
			wireLines = append(wireLines, line)
		}
	}
	sections := []string{
		"fake ACP wire updates\n=====================\n" + strings.Join(wireLines, "\n"),
		"stored assistant reply (what the room renders)\n=============================================\n" + string(storedJSON),
		"model_calls row\n===============\n" + string(recJSON),
	}
	path := filepath.Join(dir, "v2-message-live.txt")
	if err := os.WriteFile(path, []byte(strings.Join(sections, "\n\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("evidence written to %s", path)
}

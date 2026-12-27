package appcontrol

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// completionCapture is the sink a test installs: every report the sidekick
// settlement makes, in order, with the room it was addressed to.
type completionCapture struct {
	mu   sync.Mutex
	got  []capturedCompletion
	seen map[string]int
}

type capturedCompletion struct {
	room string
	c    dservice.Completion
}

func (s *completionCapture) sink(room string, c dservice.Completion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]int{}
	}
	s.seen[c.Key()]++
	s.got = append(s.got, capturedCompletion{room: room, c: c})
}

func (s *completionCapture) wait(t *testing.T, n int) []capturedCompletion {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if len(s.got) >= n {
			out := append([]capturedCompletion(nil), s.got...)
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("wanted %d completions, got %+v", n, s.got)
	return nil
}

// sidekickInfo registers c_side as c_self's live sidekick and answers its row.
func sidekickInfo(rooms *fakeRooms) {
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_side", SidekickOf: "c_self"})
}

func sidekickFact(turnID string, seq *int) valueobject.TurnFact {
	return valueobject.TurnFact{SidekickOf: "c_self", SidekickTurnID: turnID, SidekickReportSeq: seq}
}

// An ended handoff turn reports to the lead once, under its own turn's
// occurrence, with the report's persisted sequence in the detail — never the
// report's text.
func TestSidekickTurnEndReportsToTheLead(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	seq := 42
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil, sidekickFact("t_1", &seq))
	got := rec.wait(t, 1)
	c := got[0]
	if c.room != "c_self" {
		t.Fatalf("completion went to %q, want the lead c_self", c.room)
	}
	want := dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 42",
	}
	if c.c.Source != want.Source || c.c.ID != want.ID || c.c.Occurrence != want.Occurrence ||
		c.c.Status != want.Status || c.c.Detail != want.Detail {
		t.Fatalf("completion = %+v, want %+v", c.c, want)
	}
}

// A turn that wrote no report says so; a report whose sequence could not be
// established falls back to naming the message, never an invented seq.
func TestSidekickReportFallsBackToMessageID(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil,
		valueobject.TurnFact{SidekickOf: "c_self", SidekickTurnID: "t_2", SidekickReportID: "msg_9"})
	got := rec.wait(t, 1)
	if got[0].c.Detail != "conversationId c_side, report message msg_9" {
		t.Fatalf("detail = %q", got[0].c.Detail)
	}
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil,
		valueobject.TurnFact{SidekickOf: "c_self", SidekickTurnID: "t_3"})
	got = rec.wait(t, 2)
	if got[1].c.Detail != "conversationId c_side, no written report" {
		t.Fatalf("detail = %q", got[1].c.Detail)
	}
}

// Failure, owner stop, and plain completion land as three distinct statuses.
func TestSidekickSettlementStatuses(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, errors.New("provider blew up"),
		sidekickFact("t_f", nil))
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, context.Canceled,
		sidekickFact("t_s", nil))
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil, sidekickFact("t_c", nil))
	got := rec.wait(t, 3)
	want := map[string]string{"turn:t_f": "failed", "turn:t_s": "stopped", "turn:t_c": "completed"}
	for _, g := range got {
		if want[g.c.Occurrence] != g.c.Status {
			t.Fatalf("%s status = %q, want %q", g.c.Occurrence, g.c.Status, want[g.c.Occurrence])
		}
	}
}

// A turn the harness still owes a continuation is not the work ending: the
// resume's own end settles it, so the intermediate stop is never recorded.
func TestSidekickSettlementWaitsOutContinuation(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	rooms.mu.Lock()
	rooms.owed = true
	rooms.mu.Unlock()
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, context.Canceled, sidekickFact("t_owed", nil))
	// The live mark covers the window the durable record cannot see.
	rooms.mu.Lock()
	rooms.owed = false
	rooms.continuing = true
	rooms.mu.Unlock()
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, context.Canceled, sidekickFact("t_live", nil))
	// The continuation's own end settles under the same rule that lets it
	// through: continued turns skip the live-mark check.
	app.SidekickSettled("c_side", valueobject.TurnOrigin{Kind: enum.TurnOriginContinue}, context.Canceled,
		sidekickFact("t_done", nil))
	got := rec.wait(t, 1)
	if got[0].c.Occurrence != "turn:t_done" || got[0].c.Status != "stopped" {
		t.Fatalf("completion = %+v, want only the continuation's settlement", got[0].c)
	}
	// Nothing else may arrive: the two held settlements stay held.
	time.Sleep(100 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 1 {
		t.Fatalf("held settlements leaked: %+v", rec.got)
	}
}

// Rooms that are not a live sidekick — an ordinary room, the lead itself, a
// detached sidekick — report nothing.
func TestSidekickSettlementIgnoresNonSidekicks(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	rooms.mu.Lock()
	rooms.infos = append(rooms.infos,
		drepo.ConversationInfo{ID: "c_detached", SidekickOf: "c_self", SidekickDetachedAt: time.Now()},
		drepo.ConversationInfo{ID: "c_plain"},
	)
	rooms.mu.Unlock()
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	app.SidekickSettled("c_self", valueobject.TurnOrigin{}, nil, sidekickFact("t_lead", nil))
	app.SidekickSettled("c_plain", valueobject.TurnOrigin{}, nil, sidekickFact("t_plain", nil))
	app.SidekickSettled("c_detached", valueobject.TurnOrigin{}, nil, sidekickFact("t_det", nil))
	app.SidekickSettled("c_missing", valueobject.TurnOrigin{}, nil, sidekickFact("t_gone", nil))
	time.Sleep(150 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 0 {
		t.Fatalf("non-sidekick rooms reported: %+v", rec.got)
	}
}

// A fact the job never marked — ordinary turns, owner-typed sidekick turns,
// the sidekick's own wakes — never reaches the room read at all.
func TestSidekickSettlementNeedsTheTurnMark(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil, valueobject.TurnFact{SidekickOf: "c_self"})
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, nil, valueobject.TurnFact{})
	time.Sleep(100 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 0 {
		t.Fatalf("unmarked turns reported: %+v", rec.got)
	}
}

// A permission request and a question park each report once under their own
// occurrence, with the gate's id — the lead can answer through the same id.
// The gate re-reads the room's pending set, so the requests must still be
// open when the report lands.
func TestSidekickGatesReportWaitingStatuses(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	q := sidekickQuestion(t, "eli_1")
	rooms.mu.Lock()
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_side": {req}}
	rooms.questions = map[string][]valueobject.Elicitation{"c_side": {q}}
	rooms.mu.Unlock()
	app.SidekickEvent("c_side", event.NewApprovalEvent(req))
	app.SidekickEvent("c_side", event.NewElicitationEvent(q))
	got := rec.wait(t, 2)
	want := map[string][2]string{
		"permission:apr_1": {"waiting_on_owner", "permission.id apr_1"},
		"question:eli_1":   {"waiting_on_question", "question.id eli_1"},
	}
	for _, g := range got {
		w, ok := want[g.c.Occurrence]
		if !ok {
			t.Fatalf("unexpected occurrence %q", g.c.Occurrence)
		}
		if g.c.Status != w[0] || g.c.Detail != w[1] || g.c.Source != "sidekick" || g.c.ID != "c_side" || g.room != "c_self" {
			t.Fatalf("gate completion = %+v to %q", g.c, g.room)
		}
	}
}

// A nonblocking question parks the sidekick's work the same way — the wait
// answers it after settlement — so the lead hears it under the same rule.
func TestSidekickGateReportsNonblockingQuestion(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	q, err := valueobject.NewQuestionElicitation("eli_nb", "Which region?", enum.AnswerTypeFreeText, nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if q.Blocking() {
		t.Fatal("fixture: the question must be nonblocking")
	}
	rooms.mu.Lock()
	rooms.questions = map[string][]valueobject.Elicitation{"c_side": {q}}
	rooms.mu.Unlock()
	app.SidekickEvent("c_side", event.NewElicitationEvent(q))
	got := rec.wait(t, 1)
	c := got[0].c
	if c.Occurrence != "question:eli_nb" || c.Status != "waiting_on_question" || c.Detail != "question.id eli_nb" {
		t.Fatalf("completion = %+v", c)
	}
}

// A request resolved while its report sat queued is not a wait anyone still
// owes: the gate re-reads the pending set and drops the stale event.
func TestSidekickGateDropsResolvedRequest(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	req, err := valueobject.NewApprovalRequest("apr_gone", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	// No pending entry: the approval resolved before the gate read ran.
	app.SidekickEvent("c_side", event.NewApprovalEvent(req))
	app.SidekickEvent("c_side", event.NewElicitationEvent(sidekickQuestion(t, "eli_gone")))
	time.Sleep(150 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 0 {
		t.Fatalf("resolved requests reported: %+v", rec.got)
	}
}

// A repeated report of the same gate keeps one stable occurrence — the
// sidecar's dedupe folds the repeats into a single record.
func TestSidekickGateRepeatsKeepOneOccurrence(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	req, err := valueobject.NewApprovalRequest("apr_dup", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_side": {req}}
	rooms.mu.Unlock()
	app.SidekickEvent("c_side", event.NewApprovalEvent(req))
	app.SidekickEvent("c_side", event.NewApprovalEvent(req))
	got := rec.wait(t, 2)
	if got[0].c.Occurrence != "permission:apr_dup" || got[1].c.Occurrence != got[0].c.Occurrence ||
		got[0].c.Key() != got[1].c.Key() {
		t.Fatalf("repeats = %+v, want one stable occurrence", got)
	}
}

// The same gates on a room that is not a live sidekick stay silent, and a
// repeated report of the same gate is one record — the sidecar's dedupe,
// exercised here end to end through the real sink path is covered by the
// repository tests; here the occurrence stays stable for it.
func TestSidekickGatesIgnoreNonSidekicks(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	req, err := valueobject.NewApprovalRequest("apr_x", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	// c_plain has no sidekick link at all.
	rooms.mu.Lock()
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_plain"})
	rooms.mu.Unlock()
	app.SidekickEvent("c_plain", event.NewApprovalEvent(req))
	app.SidekickEvent("c_self", event.NewApprovalEvent(req))
	// Tool progress and resolved events are not parks.
	app.SidekickEvent("c_plain", event.TurnEvent{})
	time.Sleep(150 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 0 {
		t.Fatalf("non-sidekick gates reported: %+v", rec.got)
	}
}

// Resolved gates and every other event kind are not parks: only the moment a
// request opens reports a wait.
func TestSidekickResolvedAndOtherEventsStaySilent(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	req, err := valueobject.NewApprovalRequest("apr_r", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	app.SidekickEvent("c_side", event.NewApprovalResolvedEvent(req, "allow"))
	app.SidekickEvent("c_side", event.NewElicitationResolvedEvent(sidekickQuestion(t, "eli_r"), "accept", "owner", nil))
	app.SidekickEvent("c_side", event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}, valueobject.AgentTurnTelemetry{}, nil))
	time.Sleep(150 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.got) != 0 {
		t.Fatalf("non-park events reported: %+v", rec.got)
	}
}

// The 408 refusal the owner sees is a stop, not a failure — same line the
// worker settlement draws.
func TestSidekickSettlementMapsRefusalToStopped(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSidekickCompletions(rec.sink)
	app.SidekickSettled("c_side", valueobject.TurnOrigin{}, apperror.New(408, "send canceled", context.Canceled),
		sidekickFact("t_408", nil))
	got := rec.wait(t, 1)
	if got[0].c.Status != "stopped" {
		t.Fatalf("status = %q, want stopped", got[0].c.Status)
	}
}

package appcontrol

import (
	"context"
	"errors"
	"strings"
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
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_side", Marks: valueobject.RoomMarks{SidekickOf: "c_self"}})
}

// sideInfo registers convID as c_self's live side room of role and answers
// its row — the critic's marks are CriticOf where the sidekick's are
// SidekickOf (#547).
func sideInfo(rooms *fakeRooms, role enum.RoomRole, convID string) {
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: convID, Marks: valueobject.SideMarks(role, "c_self")})
}

func sidekickFact(turnID string, seq *int) valueobject.TurnFact {
	return valueobject.TurnFact{Role: enum.RoomSidekick, HandoffTurnID: turnID, HandoffReportSeq: seq}
}

// An ended handoff turn reports to the lead once, under its own turn's
// occurrence, with the report's persisted sequence in the detail — never the
// report's text.
func TestSidekickTurnEndReportsToTheLead(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	seq := 42
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, sidekickFact("t_1", &seq))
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

// The completion names the report by its persisted sequence — the pointer
// the job now always writes with the id. A fact carrying an id but no
// sequence (which no job produces any more) settles as no written report,
// and so does a turn that wrote none.
func TestSidekickReportNeedsTheSequence(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil,
		valueobject.TurnFact{Role: enum.RoomSidekick, HandoffTurnID: "t_2", HandoffReportID: "msg_9"})
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil,
		valueobject.TurnFact{Role: enum.RoomSidekick, HandoffTurnID: "t_3"})
	got := rec.wait(t, 2)
	if got[0].c.Detail != "conversationId c_side, no written report" {
		t.Fatalf("detail = %q", got[0].c.Detail)
	}
	if got[1].c.Detail != "conversationId c_side, no written report" {
		t.Fatalf("detail = %q", got[1].c.Detail)
	}
}

// Failure, owner stop, and plain completion land as three distinct statuses.
func TestSidekickSettlementStatuses(t *testing.T) {
	app, rooms, _ := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	app.SideSettled("c_side", valueobject.TurnOrigin{}, errors.New("provider blew up"),
		sidekickFact("t_f", nil))
	app.SideSettled("c_side", valueobject.TurnOrigin{}, context.Canceled,
		sidekickFact("t_s", nil))
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, sidekickFact("t_c", nil))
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
	app.UseSideCompletions(rec.sink, nil)
	rooms.mu.Lock()
	rooms.owed = true
	rooms.mu.Unlock()
	app.SideSettled("c_side", valueobject.TurnOrigin{}, context.Canceled, sidekickFact("t_owed", nil))
	// The live mark covers the window the durable record cannot see.
	rooms.mu.Lock()
	rooms.owed = false
	rooms.continuing = true
	rooms.mu.Unlock()
	app.SideSettled("c_side", valueobject.TurnOrigin{}, context.Canceled, sidekickFact("t_live", nil))
	// The continuation's own end settles under the same rule that lets it
	// through: continued turns skip the live-mark check.
	app.SideSettled("c_side", valueobject.TurnOrigin{Kind: enum.TurnOriginContinue}, context.Canceled,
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
		drepo.ConversationInfo{ID: "c_detached",
			SideDetachedAt: time.Now(), Marks: valueobject.RoomMarks{SidekickOf: "c_self"}},
		drepo.ConversationInfo{ID: "c_plain"},
	)
	rooms.mu.Unlock()
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	app.SideSettled("c_self", valueobject.TurnOrigin{}, nil, sidekickFact("t_lead", nil))
	app.SideSettled("c_plain", valueobject.TurnOrigin{}, nil, sidekickFact("t_plain", nil))
	app.SideSettled("c_detached", valueobject.TurnOrigin{}, nil, sidekickFact("t_det", nil))
	app.SideSettled("c_missing", valueobject.TurnOrigin{}, nil, sidekickFact("t_gone", nil))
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
	app.UseSideCompletions(rec.sink, nil)
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, valueobject.TurnFact{Role: enum.RoomSidekick})
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, valueobject.TurnFact{})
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
	app.UseSideCompletions(rec.sink, nil)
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
	app.SideEvent("c_side", event.NewApprovalEvent(req))
	app.SideEvent("c_side", event.NewElicitationEvent(q))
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
	app.UseSideCompletions(rec.sink, nil)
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
	app.SideEvent("c_side", event.NewElicitationEvent(q))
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
	app.UseSideCompletions(rec.sink, nil)
	req, err := valueobject.NewApprovalRequest("apr_gone", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	// No pending entry: the approval resolved before the gate read ran.
	app.SideEvent("c_side", event.NewApprovalEvent(req))
	app.SideEvent("c_side", event.NewElicitationEvent(sidekickQuestion(t, "eli_gone")))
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
	app.UseSideCompletions(rec.sink, nil)
	req, err := valueobject.NewApprovalRequest("apr_dup", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_side": {req}}
	rooms.mu.Unlock()
	app.SideEvent("c_side", event.NewApprovalEvent(req))
	app.SideEvent("c_side", event.NewApprovalEvent(req))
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
	app.UseSideCompletions(rec.sink, nil)
	req, err := valueobject.NewApprovalRequest("apr_x", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	// c_plain has no sidekick link at all.
	rooms.mu.Lock()
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_plain"})
	rooms.mu.Unlock()
	app.SideEvent("c_plain", event.NewApprovalEvent(req))
	app.SideEvent("c_self", event.NewApprovalEvent(req))
	// Tool progress and resolved events are not parks.
	app.SideEvent("c_plain", event.TurnEvent{})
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
	app.UseSideCompletions(rec.sink, nil)
	req, err := valueobject.NewApprovalRequest("apr_r", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	app.SideEvent("c_side", event.NewApprovalResolvedEvent(req, "allow"))
	app.SideEvent("c_side", event.NewElicitationResolvedEvent(sidekickQuestion(t, "eli_r"), "accept", "owner", nil))
	app.SideEvent("c_side", event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}, valueobject.AgentTurnTelemetry{}, nil))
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
	app.UseSideCompletions(rec.sink, nil)
	app.SideSettled("c_side", valueobject.TurnOrigin{}, apperror.New(408, "send canceled", context.Canceled),
		sidekickFact("t_408", nil))
	got := rec.wait(t, 1)
	if got[0].c.Status != "stopped" {
		t.Fatalf("status = %q, want stopped", got[0].c.Status)
	}
}

// readCapture is the read side of the completions wiring a test installs:
// every mark-read the wait makes, in order, with the room it was addressed
// to and the exact keys.
type readCapture struct {
	mu  sync.Mutex
	got []readCall
}

type readCall struct {
	room string
	keys []string
}

func (s *readCapture) read(room string, completions []dservice.Completion) {
	keys := make([]string, 0, len(completions))
	for _, c := range completions {
		keys = append(keys, c.Key())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, readCall{room: room, keys: keys})
}

func (s *readCapture) wait(t *testing.T, n int) []readCall {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if len(s.got) >= n {
			out := append([]readCall(nil), s.got...)
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("wanted %d read calls, got %+v", n, s.got)
	return nil
}

func (s *readCapture) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.got)
}

// A sidekick turn that settles while the lead waits parks its completion;
// the wait that returns that same report marks the record read, so the
// room is not woken for what the lead already holds.
func TestSidekickWaitReadClearsTheSettledReport(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	rec := &completionCapture{}
	reads := &readCapture{}
	app.UseSideCompletions(rec.sink, reads.read)
	type answer struct {
		out map[string]any
		err error
	}
	done := make(chan answer, 1)
	go func() {
		out, err := app.HandOff(context.Background(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false)
		done <- answer{out, err}
	}()
	first := <-turns.runs
	seq := 1
	fact := sidekickFact("t_1", &seq)
	hist, err := rooms.History(t.Context(), first.conv, seq, seq+1)
	if err != nil || len(hist) != 1 {
		t.Fatalf("the sidekick's report was not stored: %v", err)
	}
	fact.HandoffReportID = hist[0].ID()
	turns.mu.Lock()
	turns.finished = map[string]valueobject.TurnFact{first.conv: fact}
	turns.mu.Unlock()
	app.SideSettled(first.conv, valueobject.TurnOrigin{}, nil, fact)
	got := rec.wait(t, 1)
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatal(a.err)
		}
		if a.out["reportSeq"] != seq {
			t.Fatalf("wait reportSeq = %v, want %d", a.out["reportSeq"], seq)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waited handoff never returned")
	}
	calls := reads.wait(t, 1)
	want := dservice.Completion{Source: "sidekick", ID: first.conv, Occurrence: "turn:t_1"}.Key()
	if calls[0].room != "c_self" || len(calls[0].keys) != 1 || calls[0].keys[0] != want {
		t.Fatalf("read = %+v, want c_self clearing exactly %q", calls[0], want)
	}
	_ = got
}

// A question release and a permission release each mark read exactly their
// own parked record — the lead saw the gate itself, so no wake repeats it.
func TestSidekickWaitReadClearsQuestionAndPermission(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	rec := &completionCapture{}
	reads := &readCapture{}
	app.UseSideCompletions(rec.sink, reads.read)
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	side := first.conv
	// The sidekick stays busy so the wait cannot settle into a report: the
	// gate releases are the only exits it can take.
	turns.setBusy(side)
	rooms.mu.Lock()
	rooms.questions = map[string][]valueobject.Elicitation{side: {sidekickQuestion(t, "eli_1")}}
	rooms.mu.Unlock()
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "waiting_on_question" {
		t.Fatalf("wait = %v, want waiting_on_question", out)
	}
	calls := reads.wait(t, 1)
	wantQ := dservice.Completion{Source: "sidekick", ID: side, Occurrence: "question:eli_1"}.Key()
	if calls[0].room != "c_self" || len(calls[0].keys) != 1 || calls[0].keys[0] != wantQ {
		t.Fatalf("question read = %+v, want c_self clearing exactly %q", calls[0], wantQ)
	}

	// A permission that opens after this wait starts releases it — and
	// clears only its own key, never the question's again.
	req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		out map[string]any
		err error
	}
	done := make(chan answer, 1)
	go func() {
		out, err := app.AwaitHandoff(context.Background(), "c_self", enum.RoomSidekick, false)
		done <- answer{out, err}
	}()
	// The wait seeds its already-open set on entry: the request must land
	// after that, inside the first poll.
	time.Sleep(150 * time.Millisecond)
	rooms.mu.Lock()
	rooms.approvals = map[string][]valueobject.ApprovalRequest{side: {req}}
	rooms.mu.Unlock()
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatal(a.err)
		}
		if a.out["released"] != "waiting_on_owner" {
			t.Fatalf("second wait = %v, want waiting_on_owner", a.out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the permission wait never returned")
	}
	calls = reads.wait(t, 2)
	wantP := dservice.Completion{Source: "sidekick", ID: side, Occurrence: "permission:apr_1"}.Key()
	if calls[1].room != "c_self" || len(calls[1].keys) != 1 || calls[1].keys[0] != wantP {
		t.Fatalf("permission read = %+v, want c_self clearing exactly %q", calls[1], wantP)
	}
	time.Sleep(100 * time.Millisecond)
	if n := reads.count(); n != 2 {
		t.Fatalf("read calls = %d, want exactly the two gate clears", n)
	}
}

// A settled report with a different message ID stays pending even if its
// original sequence now names the report the wait delivers.
func TestSidekickWaitReadKeepsADifferentReportsRecord(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	reads := &readCapture{}
	app.UseSideCompletions(rec.sink, reads.read)
	// Five exchanges put the closing reply at sequence 9.
	for i := 0; i < 5; i++ {
		rooms.add("c_side", enum.RoleUser, "brief")
		rooms.add("c_side", enum.RoleAssistant, "report")
	}
	seq := 9
	fact := sidekickFact("t_a", &seq)
	fact.HandoffReportID = "m_replaced_report"
	turns.finished = map[string]valueobject.TurnFact{"c_side": fact}
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, fact)
	rec.wait(t, 1)
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["reportSeq"] != 9 {
		t.Fatalf("wait reportSeq = %v, want 9", out["reportSeq"])
	}
	time.Sleep(100 * time.Millisecond)
	if n := reads.count(); n != 0 {
		t.Fatalf("read calls = %+v, want none for the replaced report", reads.got)
	}
}

// A settled turn that wrote no report settles with a nil sequence; the wait
// that returns "ended without a written report" still marks it read.
func TestSidekickWaitReadClearsAnUnreportedSettlement(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	rec := &completionCapture{}
	reads := &readCapture{}
	app.UseSideCompletions(rec.sink, reads.read)
	rooms.add("c_side", enum.RoleUser, "brief")
	fact := sidekickFact("t_nr", nil)
	turns.finished = map[string]valueobject.TurnFact{"c_side": fact}
	app.SideSettled("c_side", valueobject.TurnOrigin{}, nil, fact)
	rec.wait(t, 1)
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out["report"].(string), "without a written report") {
		t.Fatalf("wait = %v, want the no-report answer", out)
	}
	calls := reads.wait(t, 1)
	want := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_nr"}.Key()
	if calls[0].room != "c_self" || len(calls[0].keys) != 1 || calls[0].keys[0] != want {
		t.Fatalf("read = %+v, want c_self clearing exactly %q", calls[0], want)
	}
}

// The clears belong to deliveries the lead actually received: a canceled
// wait, a wait:false handoff, and the new_input and wait_window releases
// all leave every record pending.
func TestSidekickWaitReadClearsNothingOnEarlyExits(t *testing.T) {
	settle := func(t *testing.T, app *App, rooms *fakeRooms, turns *fakeTurns, rec *completionCapture, side string) {
		t.Helper()
		seq := 1
		app.SideSettled(side, valueobject.TurnOrigin{}, nil, sidekickFact("t_x", &seq))
		rec.wait(t, 1)
		time.Sleep(50 * time.Millisecond)
	}

	t.Run("canceled wait", func(t *testing.T) {
		app, rooms, turns := setupFusion(t, &fakeSteers{})
		sidekickInfo(rooms)
		rooms.add("c_side", enum.RoleUser, "brief")
		rooms.add("c_side", enum.RoleAssistant, "report")
		rec := &completionCapture{}
		reads := &readCapture{}
		app.UseSideCompletions(rec.sink, reads.read)
		turns.setBusy("c_side")
		settle(t, app, rooms, turns, rec, "c_side")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, "c_side", 0, time.Minute, false)
			done <- err
		}()
		time.Sleep(150 * time.Millisecond)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("wait = %v, want context.Canceled", err)
		}
		time.Sleep(50 * time.Millisecond)
		if n := reads.count(); n != 0 {
			t.Fatalf("read calls = %+v, want none", reads.got)
		}
	})

	t.Run("wait false", func(t *testing.T) {
		app, _, turns := setupFusion(t, &fakeSteers{})
		rec := &completionCapture{}
		reads := &readCapture{}
		app.UseSideCompletions(rec.sink, reads.read)
		wait := false
		if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
			t.Fatal(err)
		}
		first := <-turns.runs
		seq := 1
		app.SideSettled(first.conv, valueobject.TurnOrigin{}, nil, sidekickFact("t_wf", &seq))
		rec.wait(t, 1)
		time.Sleep(100 * time.Millisecond)
		if n := reads.count(); n != 0 {
			t.Fatalf("read calls = %+v, want none — the lead never waited", reads.got)
		}
	})

	t.Run("new input", func(t *testing.T) {
		app, rooms, turns, side := setupFusionRooms(t, &fakeSteers{})
		sidekickInfo(rooms)
		rooms.add("c_side", enum.RoleUser, "brief")
		rooms.add("c_side", enum.RoleAssistant, "report")
		rec := &completionCapture{}
		reads := &readCapture{}
		app.UseSideCompletions(rec.sink, reads.read)
		turns.setBusy("c_side")
		settle(t, app, rooms, turns, rec, "c_side")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		done := make(chan map[string]any, 1)
		go func() {
			out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, "c_side", 0, time.Minute, false)
			if err != nil {
				t.Error(err)
			}
			done <- out
		}()
		time.Sleep(150 * time.Millisecond)
		side.arrive("c_self")
		select {
		case out := <-done:
			if out["released"] != "new_input" {
				t.Fatalf("wait = %v, want new_input", out)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the input wait never returned")
		}
		time.Sleep(50 * time.Millisecond)
		if n := reads.count(); n != 0 {
			t.Fatalf("read calls = %+v, want none", reads.got)
		}
	})

	t.Run("wait window", func(t *testing.T) {
		app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
		sidekickInfo(rooms)
		rooms.add("c_side", enum.RoleUser, "brief")
		rooms.add("c_side", enum.RoleAssistant, "report")
		rec := &completionCapture{}
		reads := &readCapture{}
		app.UseSideCompletions(rec.sink, reads.read)
		turns.setBusy("c_side")
		settle(t, app, rooms, turns, rec, "c_side")
		out, err := app.awaitReport(t.Context(), "c_self", enum.RoomSidekick, "c_side", 0, 50*time.Millisecond, false)
		if err != nil {
			t.Fatal(err)
		}
		if out["released"] != "wait_window" {
			t.Fatalf("wait = %v, want wait_window", out)
		}
		time.Sleep(50 * time.Millisecond)
		if n := reads.count(); n != 0 {
			t.Fatalf("read calls = %+v, want none", reads.got)
		}
	})
}

// A question the lead answers is read: its parked record must not wake the room
// for an answer the lead already gave, even when the turn that gave it fails
// before the record is rendered. #547: both side roles take this path.
func TestSideAnswerClearsTheAnsweredQuestionRecord(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			rec := &completionCapture{}
			reads := &readCapture{}
			app.UseSideCompletions(rec.sink, reads.read)
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			rooms.mu.Lock()
			rooms.questions = map[string][]valueobject.Elicitation{first.conv: {sidekickQuestion(t, "eli_1")}}
			rooms.mu.Unlock()
			if _, err := app.AnswerSide(t.Context(), "c_self", role, AnswerInput{ID: "eli_1", Action: "accept", Content: []byte(`{"store":"sqlite"}`)}); err != nil {
				t.Fatal(err)
			}
			calls := reads.wait(t, 1)
			want := dservice.Completion{Source: role.String(), ID: first.conv, Occurrence: "question:eli_1"}.Key()
			if calls[0].room != "c_self" || len(calls[0].keys) != 1 || calls[0].keys[0] != want {
				t.Fatalf("answer read = %+v, want c_self clearing exactly %q", calls[0], want)
			}
		})
	}
}

// A permission or question the owner answers in the side's thread is no
// longer a wait the lead owes. Once the room sees the resolution, its parked
// record is read, so no later turn tells the lead about a settled request. A
// room that is not a live side has no lead to read for. #547: the critic's
// requests read the same way, under Source "critic".
func TestSideResolvedRequestClearsItsRecord(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, _, _, _ := setupSidesFusion(t, &fakeSteers{})
			side := "c_" + role.String()
			sideInfo(rooms, role, side)
			rec := &completionCapture{}
			reads := &readCapture{}
			app.UseSideCompletions(rec.sink, reads.read)
			req, err := valueobject.NewApprovalRequest("apr_done", "call-1", "Run tests", "", enum.ToolActionExecute,
				[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
			if err != nil {
				t.Fatal(err)
			}
			app.SideEvent(side, event.NewApprovalResolvedEvent(req, "allow"))
			app.SideEvent(side, event.NewElicitationResolvedEvent(sidekickQuestion(t, "eli_done"), "accept", "owner", nil))
			app.SideEvent("c_plain", event.NewApprovalResolvedEvent(req, "allow"))
			calls := reads.wait(t, 2)
			got := map[string]bool{}
			for _, c := range calls {
				if c.room != "c_self" || len(c.keys) != 1 {
					t.Fatalf("resolution read = %+v, want c_self clearing one key", c)
				}
				got[c.keys[0]] = true
			}
			for _, occ := range []string{"permission:apr_done", "question:eli_done"} {
				want := dservice.Completion{Source: role.String(), ID: side, Occurrence: occ}.Key()
				if !got[want] {
					t.Fatalf("resolution reads %+v, missing %q", calls, want)
				}
			}
			time.Sleep(100 * time.Millisecond)
			if n := reads.count(); n != 2 {
				t.Fatalf("read calls = %d, want exactly the two resolutions", n)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if len(rec.got) != 0 {
				t.Fatalf("a resolution parked a record: %+v", rec.got)
			}
		})
	}
}

// #547: a critic question that lands while the lead is not waiting parks
// the same completion a sidekick's does — Source "critic", occurrence
// question:<id>, detail the bare question id. The critic_wait that releases
// the question and the lead's critic_answer each mark that record read, so
// no wake repeats a question the lead already handled.
func TestCriticQuestionCompletionIsReadByWaitAndAnswer(t *testing.T) {
	app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
	rec := &completionCapture{}
	reads := &readCapture{}
	app.UseSideCompletions(rec.sink, reads.read)
	if _, err := sideHandoff(app, enum.RoomCritic, "review the plan"); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	q := nativeQuestion(t, "eli_c1", "Which store?", enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{
			questionOption(t, "pg", "Postgres", ""),
			questionOption(t, "lite", "SQLite", ""),
		}, true, true)
	stageQuestions(rooms, first.conv, q)

	// The question's turn event parks the completion the async lead reads.
	app.SideEvent(first.conv, event.NewElicitationEvent(q))
	got := rec.wait(t, 1)
	c := got[0]
	want := dservice.Completion{
		Source: "critic", ID: first.conv, Occurrence: "question:eli_c1",
		Status: "waiting_on_question", Detail: "question.id eli_c1",
	}
	if c.room != "c_self" || c.c.Source != want.Source || c.c.ID != want.ID ||
		c.c.Occurrence != want.Occurrence || c.c.Status != want.Status || c.c.Detail != want.Detail {
		t.Fatalf("completion = %+v to %q, want %+v", c.c, c.room, want)
	}

	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomCritic, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "waiting_on_question" {
		t.Fatalf("wait = %v, want waiting_on_question", out)
	}
	calls := reads.wait(t, 1)
	wantQ := dservice.Completion{Source: "critic", ID: first.conv, Occurrence: "question:eli_c1"}.Key()
	if calls[0].room != "c_self" || len(calls[0].keys) != 1 || calls[0].keys[0] != wantQ {
		t.Fatalf("wait read = %+v, want c_self clearing exactly %q", calls[0], wantQ)
	}

	if _, err := app.AnswerSide(t.Context(), "c_self", enum.RoomCritic, AnswerInput{ID: "eli_c1", Action: "accept", Content: []byte(`{"selected":["pg"]}`)}); err != nil {
		t.Fatal(err)
	}
	calls = reads.wait(t, 2)
	if calls[1].room != "c_self" || len(calls[1].keys) != 1 || calls[1].keys[0] != wantQ {
		t.Fatalf("answer read = %+v, want c_self clearing exactly %q", calls[1], wantQ)
	}
}

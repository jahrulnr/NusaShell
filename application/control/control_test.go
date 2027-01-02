package appcontrol

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

type fakeRooms struct {
	mu        sync.Mutex
	infos     []drepo.ConversationInfo
	msgs      map[string][]entity.Message
	named     map[string]string
	approvals map[string][]valueobject.ApprovalRequest
	// questions are the open requests for input per room; answers records
	// each one answered, by id.
	questions map[string][]valueobject.Elicitation
	answers   map[string]valueobject.ElicitationAnswer
	// activity is each room's live tool-call record, as the job layer keeps
	// it for the room's active turn.
	activity map[string][]appjob.LiveToolCall
	// histErr makes one room's history unreadable.
	histErr map[string]error
	// env is where the target's workspace runs; the zero value is "", which the
	// attachment path treats as remote/unknown.
	env enum.Environment
	// self is where the calling thread works, "" for this machine; files is
	// what OpenFile finds there.
	self  enum.Environment
	files map[string]string
	// ws is each room's resolved workspace, as the real implementation reads
	// it from the room's binding or its driver's fallback root.
	ws map[string]string
	// continuing and owed stand in for the live continuation mark and the
	// durable owed verdict, so settlement tests can hold either one.
	continuing bool
	owed       bool
	// clears records each room a side's room mode emptied, in order.
	clears []string
	// clearErr, when set, is the error Clear answers instead of clearing.
	clearErr error
}

func (f *fakeRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]drepo.ConversationInfo(nil), f.infos...)
	for i := range out {
		out[i].MessageCount = storedCount(out[i].MessageCount, len(f.msgs[out[i].ID]))
	}
	return out, nil
}

func (f *fakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, i := range f.infos {
		if i.ID == id {
			i.MessageCount = storedCount(i.MessageCount, len(f.msgs[id]))
			return i, nil
		}
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}

func (f *fakeRooms) Exists(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, i := range f.infos {
		if i.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// storedCount keeps a count the meta already recorded when the loaded
// messages are shorter. That is an unreadable tail, not an empty room.
func storedCount(stored, loaded int) int {
	if stored > loaded {
		return stored
	}
	return loaded
}

func (f *fakeRooms) Continuing(string) bool { return f.continuing }

func (f *fakeRooms) ContinuationOwed(drepo.ConversationInfo) bool { return f.owed }

func (f *fakeRooms) OpenFile(_ context.Context, p appconversation.Place, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[path]
	if !ok || p.ConversationID != "c_self" {
		return nil, nil, "", fs.ErrNotExist
	}
	file, err := fstest.MapFS{"f": {Data: []byte(data)}}.Open("f")
	if err != nil {
		return nil, nil, "", err
	}
	info, err := file.Stat()
	return file, info, "/remote/" + path, err
}

func (f *fakeRooms) Environment(_ context.Context, convID string) (enum.Environment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if convID == "c_self" {
		return cmp.Or(f.self, enum.EnvironmentLocal), nil
	}
	return f.env, nil
}

func (f *fakeRooms) Workspace(_ context.Context, convID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ws[convID], nil
}

func (f *fakeRooms) PendingApprovals(convID string) []valueobject.ApprovalRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approvals == nil {
		return nil
	}
	return f.approvals[convID]
}

func (f *fakeRooms) PendingElicitations(convID string) []valueobject.Elicitation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.questions[convID]
}

func (f *fakeRooms) LiveActivity(convID string) []appjob.LiveToolCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appjob.LiveToolCall(nil), f.activity[convID]...)
}

// AnswerElicitation records the answer and closes the question, like the
// broker: 400 for an unknown action or content the question refuses, 404
// for none open under id, 409 once answered.
func (f *fakeRooms) AnswerElicitation(convID, id string, a valueobject.ElicitationAnswer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !a.Valid() {
		return apperror.New(400, "action must be accept, decline, or cancel", nil)
	}
	if a.Action != "accept" {
		a.Content = nil
	}
	if f.answers[id].Action != "" {
		return apperror.New(409, "elicitation "+id+" was already answered", nil)
	}
	open := f.questions[convID]
	for i, q := range open {
		if q.ID() == id {
			if a.Action == "accept" {
				if err := q.Check(a.Content); err != nil {
					return apperror.New(400, err.Error(), err)
				}
			}
			if f.answers == nil {
				f.answers = map[string]valueobject.ElicitationAnswer{}
			}
			f.answers[id] = a
			f.questions[convID] = append(open[:i:i], open[i+1:]...)
			return nil
		}
	}
	return apperror.New(404, "no pending elicitation "+id, nil)
}

func (f *fakeRooms) History(_ context.Context, id string, start, end int) ([]entity.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.histErr[id]; err != nil {
		return nil, err
	}
	msgs := f.msgs[id]
	if start < 0 {
		start = 0
	}
	if end > len(msgs) {
		end = len(msgs)
	}
	if start > end {
		start = end
	}
	return append([]entity.Message(nil), msgs[start:end]...), nil
}

func (f *fakeRooms) Annotate(_ context.Context, id string, a appconversation.Annotation) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.named[id] = *a.Title
	return false, nil
}

func (f *fakeRooms) add(id string, role enum.Role, text string) {
	m, _ := entity.NewMessage(role, text)
	f.mu.Lock()
	f.msgs[id] = append(f.msgs[id], m)
	f.mu.Unlock()
}

// addHandoff is add with the fusion handoff record the send's options
// carry — the production turn persists it on the accepted line, and the
// side opening's admission check reads exactly that.
func (f *fakeRooms) addHandoff(id string, role enum.Role, text string, h *valueobject.Handoff) {
	m, _ := entity.NewMessage(role, text)
	if h != nil {
		m.SetHandoff(*h)
	}
	f.mu.Lock()
	f.msgs[id] = append(f.msgs[id], m)
	f.mu.Unlock()
}

type run struct {
	conv, provider, model, agent, project, text string
	origin                                      valueobject.TurnOrigin
	attachments                                 []valueobject.Attachment
	relay                                       *valueobject.Relay
	opts                                        appjob.SendOptions
}

type fakeTurns struct {
	mu    sync.Mutex
	runs  chan run
	busy  map[string]bool
	held  map[string]bool
	rooms *fakeRooms
	gate  chan struct{}
	// fail ends the turn before a room exists.
	fail error
	// cancelled lists the rooms Cancel was asked to stop.
	cancelled []string
	// active maps a room to its live transport turn for ActiveTurn.
	active map[string][2]string
	// finished maps a sidekick room to the fact published by its turn.
	finished map[string]valueobject.TurnFact
	// spawnLabel is the @label the fake store assigns a spawned room; empty
	// leaves it unlabelled, the state SpawnThread refuses.
	spawnLabel string
	// endErr models a sidekick turn that terminates after the gate opens.
	endErr error
}

func (f *fakeTurns) Run(_ context.Context, convID, provider, model, text string, attachments []valueobject.Attachment, opts appjob.SendOptions, _ event.TurnEventHandler) (string, appconversation.SendResult, error) {
	f.mu.Lock()
	fail := f.fail
	if f.busy == nil {
		f.busy = map[string]bool{}
	}
	if fail == nil {
		f.busy[convID] = true
	}
	f.mu.Unlock()
	if fail != nil {
		return "", appconversation.SendResult{}, fail
	}
	defer func() {
		f.mu.Lock()
		delete(f.busy, convID)
		f.mu.Unlock()
	}()
	f.rooms.mu.Lock()
	known := false
	for _, i := range f.rooms.infos {
		known = known || i.ID == convID
	}
	if !known {
		// A creation title names the fresh room from its first save —
		// the send job's Title option mirrors that ordering here.
		f.rooms.infos = append(f.rooms.infos, drepo.ConversationInfo{ID: convID,
			AgentID:    opts.Agent,
			ProviderID: provider,
			ModelID:    model,
			ProjectID:  opts.Project,
			Title:      opts.Title,
			Label:      f.spawnLabel,
			FusionID:   opts.Fusion,
			Effort:     opts.Effort.String(), Marks: opts.Marks})
	}
	f.rooms.mu.Unlock()
	f.rooms.addHandoff(convID, enum.RoleUser, text, opts.Handoff)
	f.rooms.add(convID, enum.RoleAssistant, "done: "+text)
	f.rooms.mu.Lock()
	if msgs := f.rooms.msgs[convID]; len(msgs) > 0 {
		msgs[len(msgs)-1].SetFinishReason(enum.FinishReasonStop)
	}
	f.rooms.mu.Unlock()
	f.runs <- run{convID, provider, model, opts.Agent, opts.Project, text, opts.Origin, attachments, opts.Relay, opts}
	f.mu.Lock()
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if f.endErr != nil {
		f.rooms.mu.Lock()
		for i := range f.rooms.infos {
			if f.rooms.infos[i].ID == convID {
				f.rooms.infos[i].Terminal = "failed"
				f.rooms.infos[i].Failure = &valueobject.TurnFailure{Status: 502, Message: f.endErr.Error()}
				break
			}
		}
		f.rooms.mu.Unlock()
	}
	return convID, appconversation.SendResult{}, f.endErr
}

func (f *fakeTurns) Cancel(convID string) bool {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, convID)
	f.mu.Unlock()
	return f.Busy(convID)
}

func (f *fakeTurns) cancels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelled...)
}

func (f *fakeTurns) Busy(convID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy[convID] || f.held[convID]
}

func (f *fakeTurns) ActiveTurn(convID string) (string, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.active[convID]
	if !ok {
		return "", "", false
	}
	return t[0], t[1], true
}

func (f *fakeTurns) LastFinishedTurn(convID string) valueobject.TurnFact {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.finished[convID]
}

// setBusy stages a room as one whose turn is still running. The hold is the
// test's, not the turn's: the fake queue starts a turn on its own goroutine, and
// that goroutine clears the run it started — a test that wrote the map directly
// raced it, and a mark that could be cleared under the test was no stage at all.
func (f *fakeTurns) setBusy(convID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held == nil {
		f.held = map[string]bool{}
	}
	f.held[convID] = true
}

// fakeQueue stands in for the room worker's FIFO: it accepts while the room is
// busy and counts what waits, so the four outcomes can be driven without a
// real worker.
type fakeQueue struct {
	mu       sync.Mutex
	enqueued []string
	full     bool
	stopping bool
	// accepted keeps the depth the way the worker's queue does: it grows on
	// each accepted message and resets when a test drains it.
	depth int
	// kept is what each accepted message carried, so a queued attachment can
	// be judged without a real worker.
	kept [][]valueobject.Attachment
	// relays is the provenance each accepted message carried.
	relays []*valueobject.Relay
	// accepted is the already-written acceptance row each message carried.
	accepted []*entity.Message
	// events and origins are the provenance each accepted message carried.
	events  []*valueobject.SystemEvent
	origins []valueobject.TurnOrigin
	// onIdle starts what a real worker starts when nothing waits. It keeps this
	// fake honest about the production contract: position zero means the turn
	// was posted, not that it is sitting in a queue.
	onIdle   func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions)
	canStart func(convID string) bool
	// drains also starts what waited, once its room stops working. Without it
	// a message that meets a busy room waits until the test ends.
	drains bool
	// seenInputs is the durable-input dedupe QueueInput honors; enqueued
	// still records every accepted text for assertions.
	seenInputs map[string]bool
}

func (q *fakeQueue) Enqueue(ctx context.Context, convID, provider, model, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.enqueueLocked(convID, text, attachments, opts)
}

// enqueueLocked is Enqueue's body for callers already holding q.mu.
func (q *fakeQueue) enqueueLocked(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) (int, error) {
	if q.stopping {
		return 0, apperror.New(503, "conversation application is shutting down", nil)
	}
	if q.full {
		return 0, apperror.New(429, "conversation queue full", nil)
	}
	q.enqueued = append(q.enqueued, convID+": "+text)
	q.kept = append(q.kept, attachments)
	q.relays = append(q.relays, opts.Relay)
	q.accepted = append(q.accepted, opts.AcceptedRecord)
	q.events = append(q.events, opts.Event)
	q.origins = append(q.origins, opts.Origin)
	if q.depth == 0 && q.onIdle != nil && (q.canStart == nil || q.canStart(convID)) {
		// An idle worker takes the first accepted message immediately; it is a
		// running turn, not FIFO position one, and the waiting depth stays zero.
		go q.onIdle(convID, text, attachments, opts)
		return 0, nil
	}
	q.depth++
	if q.drains {
		go q.startWhenIdle(convID, text, attachments, opts)
	}
	return q.depth, nil
}

func (q *fakeQueue) startWhenIdle(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
	for !q.canStart(convID) {
		time.Sleep(time.Millisecond)
	}
	q.mu.Lock()
	q.depth--
	q.mu.Unlock()
	q.onIdle(convID, text, attachments, opts)
}

func (q *fakeQueue) QueueInput(_ context.Context, convID, _, _, text string, attachments []valueobject.Attachment, opts appjob.SendOptions, inputID string) (int, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.seenInputs == nil {
		q.seenInputs = map[string]bool{}
	}
	if q.seenInputs[inputID] {
		return 0, false, nil
	}
	q.seenInputs[inputID] = true
	position, err := q.enqueueLocked(convID, text, attachments, opts)
	return position, true, err
}

func (q *fakeQueue) QueueDepth(string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.depth
}

// perRoomQueue answers the depth per room, the way the worker does — the
// shared fake answers one number for every room.
type perRoomQueue struct {
	*fakeQueue
	waits map[string]int
}

func (q perRoomQueue) QueueDepth(convID string) int { return q.waits[convID] }

type fakeProjects struct{ drepo.Project }

func (fakeProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	if id == "p1" {
		return aggregate.NewProject("p1", "Site", []string{"/tmp/site"}, time.Now())
	}
	return nil, apperror.NewNotFoundError("project", nil)
}

func (f fakeProjects) List(ctx context.Context) ([]aggregate.Project, error) {
	p, _ := f.Get(ctx, "p1")
	return []aggregate.Project{*p}, nil
}

func setup(t *testing.T) (*App, *fakeRooms, *fakeTurns) {
	t.Helper()
	return setupWith(t, nil, nil)
}

// setupWith builds the app through New with the queue and upload store the
// caller names, so a branch is exercised through the composition: a parameter
// New drops fails these tests instead of passing silently. A nil queue gets
// the fake one; nil uploads wires none.
func setupWith(t *testing.T, queue Queue, uploads drepo.Uploads) (*App, *fakeRooms, *fakeTurns) {
	return setupSteer(t, queue, uploads, &fakeSteers{})
}

// setupSteer is setupWith with the steering seam the caller names: the busy-room
// path is a steer first, and the queue is only the fallback for a turn that
// takes no input.
func setupSteer(t *testing.T, queue Queue, uploads drepo.Uploads, steers Steers) (*App, *fakeRooms, *fakeTurns) {
	t.Helper()
	rooms := &fakeRooms{msgs: map[string][]entity.Message{}, named: map[string]string{}, infos: []drepo.ConversationInfo{
		{ID: "c_self", Label: "otter", Title: "Planner", ProviderID: "prov", ModelID: "m1"},
		{ID: "c_other", Label: "crow", Title: "Builder", AgentID: "claude", ProjectID: "p1"},
	}}
	rooms.add("c_other", enum.RoleUser, "build it")
	rooms.add("c_other", enum.RoleAssistant, "built")
	turns := &fakeTurns{runs: make(chan run, 4), busy: map[string]bool{}, rooms: rooms}
	if queue == nil {
		queue = &fakeQueue{}
	}
	if q, ok := queue.(*fakeQueue); ok && q.onIdle == nil {
		q.onIdle = func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
			_, _, _ = turns.Run(context.Background(), convID, "", "", text, attachments, opts, nil)
		}
		q.canStart = func(convID string) bool { return !turns.Busy(convID) }
	}
	app := New(context.Background(), rooms, turns, nil, queue, steers, uploads, fakeProjects{}, nil, nil, nil, nil, nil, nil)
	// Production always wires the owner's thread default; the fixture
	// mirrors c_self's runtime so spawns that name none resolve as before.
	app.UseThreadDefault(func() (ThreadDefault, error) {
		return ThreadDefault{Provider: "prov", Model: "m1"}, nil
	})
	return app, rooms, turns
}

type fakeChats struct {
	origin map[string]valueobject.ChatRef
	sent   []string
}

func (f *fakeChats) Origin(convID string) (valueobject.ChatRef, bool) {
	c, ok := f.origin[convID]
	return c, ok
}

func (f *fakeChats) Send(_ context.Context, chat valueobject.ChatRef, text string) error {
	f.sent = append(f.sent, chat.Key()+": "+text)
	return nil
}

func TestSearchScansMostRecentlyActiveThreadsEvenWhenPinnedLeadsTheList(t *testing.T) {
	app, rooms, _ := setup(t)
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	rooms.mu.Lock()
	rooms.infos = []drepo.ConversationInfo{
		{ID: "c_pinned_old", Label: "pin", Title: "Pinned old", Pinned: true, UpdatedAt: base},
		{ID: "c_recent", Label: "new", Title: "Recent", UpdatedAt: base.Add(time.Hour)},
	}
	rooms.mu.Unlock()
	rooms.add("c_pinned_old", enum.RoleAssistant, "needle in the old pin")
	rooms.add("c_recent", enum.RoleAssistant, "needle in the recent room")

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 2 || hits[0].ThreadID != "c_recent" || hits[1].ThreadID != "c_pinned_old" {
		t.Fatalf("hits = %+v, want the recent room before the older pinned room", hits)
	}
}

func TestSearchExportReport(t *testing.T) {
	_, rooms, turns := setup(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "c_self"), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	chat, _ := valueobject.NewChatRef("telegram", "42", "")
	chats := &fakeChats{origin: map[string]valueobject.ChatRef{"c_self": chat}}
	app := New(context.Background(), rooms, turns, nil, &fakeQueue{}, &fakeSteers{}, nil, fakeProjects{}, nil, chats, outputs, nil, nil, nil)
	ctx := context.Background()

	out, err := app.Search(ctx, "c_self", SearchInput{Query: "BUILT"})
	if err != nil {
		t.Fatal(err)
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].ThreadID != "c_other" || hits[0].Seq != 1 || hits[0].Snippet != "built" {
		t.Fatalf("hits = %+v", hits)
	}
	if out, _ := app.Search(ctx, "c_self", SearchInput{Query: "nothing like this"}); len(out["hits"].([]Hit)) != 0 {
		t.Fatalf("no-match hits = %v", out["hits"])
	}

	exp, err := app.Export(ctx, "c_self", ExportInput{Project: "Site"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exp["path"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(raw)), "\n"); len(lines) != 2 || !strings.Contains(lines[1], `"text":"built"`) {
		t.Fatalf("export = %s", raw)
	}

	if r, err := app.Report(ctx, "c_self", "halfway there"); err != nil || r["sent"] != true || len(chats.sent) != 1 {
		t.Fatalf("report = %v, %v, sent %v", r, err, chats.sent)
	}
	if _, err := app.Report(ctx, "c_self", "again"); apperror.As(err).StatusCode() != 429 {
		t.Fatalf("second report within a minute = %v", err)
	}
	if r, _ := app.Report(ctx, "c_other", "hi"); r["sent"] != false {
		t.Fatalf("report from a web turn = %v", r)
	}
}

func TestListAndRead(t *testing.T) {
	app, _, _ := setup(t)
	ctx := context.Background()
	out, err := app.List(ctx, "c_self", ListInput{Project: "Site"})
	if err != nil {
		t.Fatal(err)
	}
	threads := out["threads"].([]Thread)
	if len(threads) != 1 || threads[0].ID != "c_other" || threads[0].Runtime != "agent claude" {
		t.Fatalf("list by project = %+v", threads)
	}
	out, _ = app.List(ctx, "c_self", ListInput{})
	if all := out["threads"].([]Thread); len(all) != 2 || !all[0].IsSelf {
		t.Fatalf("list = %+v", all)
	}

	read, err := app.Read(ctx, "c_self", ReadInput{Thread: "@crow"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := read["messages"].([]Message)
	if len(msgs) != 2 || msgs[1].Text != "built" || msgs[1].Seq != 1 {
		t.Fatalf("read by label = %+v", msgs)
	}
	after := 0
	read, _ = app.Read(ctx, "c_self", ReadInput{Thread: "c_other", AfterSeq: &after})
	if msgs := read["messages"].([]Message); len(msgs) != 1 || msgs[0].Seq != 1 {
		t.Fatalf("read after 0 = %+v", msgs)
	}
	if _, err := app.Read(ctx, "c_self", ReadInput{Thread: "@nobody"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown thread = %v", err)
	}
}

func TestReadIncludesFailedOrInterruptedOutcome(t *testing.T) {
	app, rooms, _ := setup(t)
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	status, afterText, attempted := 502, true, false
	rooms.infos = append(rooms.infos,
		drepo.ConversationInfo{ID: "c_failed", Terminal: appconversation.TerminalFailed, Failure: &valueobject.TurnFailure{
			Status: status, Code: "upstream_error", Message: "provider timed out", At: at, AfterText: afterText,
		}},
		drepo.ConversationInfo{ID: "c_stopped", Terminal: appconversation.TerminalInterrupted, Interruption: &valueobject.TurnInterruption{
			Cause: enum.InterruptCauseUser, At: at, Attempted: attempted,
		}},
	)

	failed, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_failed"})
	if err != nil {
		t.Fatal(err)
	}
	failure, ok := failed["outcome"].(*ReadOutcome)
	if !ok || failure.Kind != appconversation.TerminalFailed || failure.Status == nil || *failure.Status != status ||
		failure.Code != "upstream_error" || failure.Message != "provider timed out" || !failure.At.Equal(at) ||
		failure.AfterText == nil || *failure.AfterText != afterText {
		t.Fatalf("failed outcome = %+v, want the stored failure", failed["outcome"])
	}
	encodedFailure, err := json.Marshal(failed)
	if err != nil {
		t.Fatal(err)
	}
	var failureWire struct {
		Outcome struct {
			Kind      string `json:"kind"`
			Status    *int   `json:"status"`
			Code      string `json:"code"`
			Message   string `json:"message"`
			AfterText *bool  `json:"afterText"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(encodedFailure, &failureWire); err != nil {
		t.Fatal(err)
	}
	if failureWire.Outcome.Kind != appconversation.TerminalFailed || failureWire.Outcome.Status == nil || *failureWire.Outcome.Status != status ||
		failureWire.Outcome.Code != "upstream_error" || failureWire.Outcome.Message != "provider timed out" ||
		failureWire.Outcome.AfterText == nil || *failureWire.Outcome.AfterText != afterText {
		t.Fatalf("wire failure outcome = %+v, want the stored failure", failureWire.Outcome)
	}

	stopped, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_stopped"})
	if err != nil {
		t.Fatal(err)
	}
	interruption, ok := stopped["outcome"].(*ReadOutcome)
	if !ok || interruption.Kind != appconversation.TerminalInterrupted || interruption.Cause != enum.InterruptCauseUser ||
		!interruption.At.Equal(at) || interruption.Attempted == nil || *interruption.Attempted != attempted {
		t.Fatalf("interrupted outcome = %+v, want the stored cause", stopped["outcome"])
	}
	encoded, err := json.Marshal(stopped)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Outcome struct {
			Kind      string `json:"kind"`
			Cause     string `json:"cause"`
			Attempted *bool  `json:"attempted"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Outcome.Kind != appconversation.TerminalInterrupted || wire.Outcome.Cause != string(enum.InterruptCauseUser) ||
		wire.Outcome.Attempted == nil || *wire.Outcome.Attempted != attempted {
		t.Fatalf("wire outcome = %+v, want user interruption cause", wire.Outcome)
	}

	ordinary, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ordinary["outcome"]; ok {
		t.Fatalf("completed thread has an outcome field: %+v", ordinary["outcome"])
	}
}

func TestSendIdentifiesOnlyResidentNusaBoss(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resident bool
		watchOf  string
		wantBoss bool
	}{
		{name: "resident", resident: true, wantBoss: true},
		{name: "same label without resident status"},
		{name: "watch room", resident: true, watchOf: "c_boss"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, rooms, turns := setup(t)
			rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_sender",
				Label: "nusaboss",
				Title: "NusaBoss", Marks: valueobject.RoomMarks{Resident: tc.resident, WatchOf: tc.watchOf}})
			if _, err := app.Send(t.Context(), "c_sender", SendInput{Thread: "c_other", Text: "Sanity-check the feature"}); err != nil {
				t.Fatal(err)
			}
			r := <-turns.runs
			if r.relay == nil || strings.HasPrefix(r.relay.Head(), "[From resident NusaBoss (c_sender)]\n") != tc.wantBoss || r.text != "Sanity-check the feature" {
				t.Fatalf("relay = %+v, text = %q, want resident header %t", r.relay, r.text, tc.wantBoss)
			}
		})
	}
}

func TestSendStopAndSpawn(t *testing.T) {
	app, rooms, turns := setup(t)
	ctx := context.Background()

	if _, err := app.Send(ctx, "c_self", SendInput{Thread: "c_self", Text: "hi"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("send to self = %v", err)
	}
	if _, err := app.Send(ctx, "c_self", SendInput{Thread: "@crow", Text: "ship it"}); err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.conv != "c_other" || r.provider != "" || r.agent != "" || r.text != "ship it" {
		t.Fatalf("send ran %+v — the body must be the owner's text alone", r)
	}
	if r.relay == nil || r.relay.ID != "c_self" || r.relay.Label != "otter" || r.relay.Title != "Planner" {
		t.Fatalf("relay = %+v, want the sending thread's identity", r.relay)
	}
	if r.origin.Kind != enum.TurnOriginConversation {
		t.Fatalf("send origin = %+v, want another thread", r.origin)
	}

	// A busy thread takes the message into its queue, never into the running
	// turn: the relay provenance only exists on a stored user-role message.
	turns.setBusy("c_other")
	out, err := app.Send(ctx, "c_self", SendInput{Thread: "c_other", Text: "also this"})
	if err != nil || out["delivery"] != "queued" {
		t.Fatalf("send to busy = %v, %v, want queued", out, err)
	}
	stop, _ := app.Stop(ctx, "c_self", StopInput{Thread: "c_other"})
	if stop["stopped"] != true {
		t.Fatalf("stop = %v", stop)
	}

	// Spawn runs on the owner's thread default unless told otherwise, in a
	// project — and the name is already on the thread while its first
	// turn still runs, not after the turn ends.
	gate := make(chan struct{})
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	out, err = app.Spawn(ctx, "c_self", SpawnInput{Prompt: "research", Title: "Research", Project: "Site"})
	if err != nil {
		t.Fatal(err)
	}
	if out["started"] != true {
		t.Fatalf("spawn success = %+v, want started true", out)
	}
	spawned := out["thread"].(Thread)
	if spawned.Lifecycle != "running" || (spawned.Runtime == "none" && !spawned.Busy && spawned.Messages == 0) {
		t.Fatalf("spawn returned the unadmitted row: %+v", spawned)
	}
	r = <-turns.runs
	if r.conv != out["threadId"] || r.provider != "prov" || r.model != "m1" || r.project != "p1" {
		t.Fatalf("spawn ran %+v (out %v)", r, out)
	}
	// The run is still blocked — the title must already be visible.
	info, err := rooms.Info(ctx, r.conv)
	if err != nil || info.Title != "Research" {
		t.Fatalf("spawned thread's title during its turn = %+v, %v", info, err)
	}
	close(turns.gate)
	turns.mu.Lock()
	turns.gate = nil
	turns.mu.Unlock()
}

// SpawnThread is the board's new-agent spawn: board origin, no relay
// provenance, the caller's effort on a provider-model runtime — and it
// answers the admitted room's id, label, and title. A room admitted
// without a label breaks the harness contract and is a 500.
func TestSpawnThreadBoardOrigin(t *testing.T) {
	app, _, turns := setup(t)
	ctx := context.Background()
	turns.spawnLabel = "newbie"

	boardDispatch := valueobject.NewBoardDispatch("tk_1", "#1", "Work", "p1", valueobject.OwnerActor())
	spawned, err := app.SpawnThread(ctx, appboard.ThreadSpawn{
		Prompt: "You have been assigned ticket #1: Work", Title: "Board #1: Work",
		Project: "Site", Provider: "prov", Model: "m1", Effort: enum.EffortHigh, Dispatch: boardDispatch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if spawned.ID == "" || spawned.Label != "newbie" || spawned.Title != "Board #1: Work" {
		t.Fatalf("spawned = %+v", spawned)
	}
	r := <-turns.runs
	if r.origin.Kind != enum.TurnOriginBoard {
		t.Fatalf("spawn origin = %+v, want board", r.origin)
	}
	if r.relay != nil {
		t.Fatalf("board spawn carried relay provenance: %+v", r.relay)
	}
	if r.opts.Dispatch == nil || r.opts.Dispatch.Source != valueobject.DispatchSourceBoard {
		t.Fatalf("board spawn dispatch = %+v", r.opts.Dispatch)
	}
	if r.opts.Effort != enum.EffortHigh {
		t.Fatalf("spawn effort = %q, want high", r.opts.Effort)
	}
	if r.project != "p1" || r.provider != "prov" || r.model != "m1" {
		t.Fatalf("spawn ran %+v", r)
	}
	if entries := app.Activity(ActivityFilter{}); len(entries) != 0 {
		t.Fatalf("internal spawn wrote cross-thread activity: %+v", entries)
	}

	// The same spawn with no label on the admitted row is refused.
	turns.spawnLabel = ""
	if _, err := app.SpawnThread(ctx, appboard.ThreadSpawn{Prompt: "x", Provider: "prov", Model: "m1"}); apperror.As(err).StatusCode() != 500 {
		t.Fatalf("unlabelled spawn err = %v", err)
	}
	<-turns.runs
}

// A board spawn may carry the owner's fusion default instead of a runtime:
// self is empty so no caller inheritance is consulted, an incomplete
// runtime is no refusal, and the first send resolves the lead — the spawn
// only has to carry the id.
func TestSpawnThreadFusionCarriesNoRuntime(t *testing.T) {
	app, _, turns := setup(t)
	ctx := context.Background()
	turns.spawnLabel = "newbie"

	spawned, err := app.SpawnThread(ctx, appboard.ThreadSpawn{
		Prompt: "You have been assigned ticket #1: Work", Title: "Board #1: Work",
		Project: "Site", Fusion: "fusion_pair",
	})
	if err != nil {
		t.Fatal(err)
	}
	if spawned.Label != "newbie" {
		t.Fatalf("spawned = %+v", spawned)
	}
	r := <-turns.runs
	if r.opts.Fusion != "fusion_pair" || r.agent != "" || r.provider != "" || r.model != "" {
		t.Fatalf("fusion spawn ran %+v", r)
	}
	if r.origin.Kind != enum.TurnOriginBoard || r.relay != nil {
		t.Fatalf("fusion spawn origin/relay = %+v / %+v", r.origin, r.relay)
	}
}

// Spawn opens ordinary threads only. A thread still holding an older tool list
// may ask for lifecycle "worker" (or anything else): the request is refused
// before any room exists or runtime resolves, because ignoring it would open a
// thread with full tools.
func TestSpawnRefusesNonThreadLifecycle(t *testing.T) {
	app, rooms, turns := setup(t)
	ctx := context.Background()
	rooms.mu.Lock()
	before := len(rooms.infos)
	rooms.mu.Unlock()
	for _, given := range []string{"worker", " Worker ", "foo"} {
		_, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "x", Lifecycle: given})
		if err == nil {
			t.Fatalf("lifecycle %q was accepted", given)
		}
		want := fmt.Sprintf("lifecycle %q is not available: spawn opens ordinary threads only. Leave lifecycle out to open one.", given)
		if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != want {
			t.Fatalf("lifecycle %q err = %v (status %d), want 400 %q", given, err, ae.StatusCode(), want)
		}
	}
	rooms.mu.Lock()
	after := len(rooms.infos)
	rooms.mu.Unlock()
	if after != before {
		t.Fatalf("a refused spawn created a room: %d -> %d", before, after)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
	for _, given := range []string{"", "thread", "Thread"} {
		out, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Lifecycle: given})
		if err != nil {
			t.Fatalf("lifecycle %q: %v", given, err)
		}
		thread, ok := out["thread"].(Thread)
		if !ok || thread.ID == "" {
			t.Fatalf("lifecycle %q spawn = %+v, want a thread", given, out)
		}
		select {
		case <-turns.runs:
		case <-time.After(2 * time.Second):
			t.Fatalf("lifecycle %q spawn never ran", given)
		}
	}
}

func TestRelayHeadNeverEchoesAPromptTitle(t *testing.T) {
	// A room whose default title was a relayed spawn prompt: it leads with an
	// embedded relay head and drags the prompt's lines behind. The record keeps
	// one bounded line; the head renders from it alone.
	noisy := "[From thread @bear Nested echo (c_W1ABC)]\n" +
		"[Your answer here does not reach that thread. If it needs a reply, send one to c_W1ABC with the conversation MCP tool send.]\n\n" +
		"A long spawn prompt spanning " + strings.Repeat("many ", 40) + "lines\nlast"
	relay := valueobject.NewRelay("c_echo", "", noisy)
	head := relay.Head()
	first, body, _ := strings.Cut(head, "\n")
	if !strings.HasPrefix(first, "[From thread ") || !strings.HasSuffix(first, " (c_echo)]") {
		t.Fatalf("head shape: %q", first)
	}
	if strings.Count(head, "[From thread") != 1 || strings.Count(head, "[Your answer") != 1 || len([]rune(first)) > 110 {
		t.Fatalf("head carries an echo: %q", head)
	}
	if !strings.Contains(body, "Your answer here does not reach that thread") {
		t.Fatalf("the reply notice is part of the head: %q", head)
	}
	// A title that is nothing but a head leaves no name behind: the id names it.
	void := valueobject.NewRelay("c_void", "", "[From thread x (c_1)]")
	if first, _, _ := strings.Cut(void.Head(), "\n"); first != "[From thread c_void (c_void)]" {
		t.Fatalf("a title that is only a head must fall back to the id: %q", first)
	}
}

func TestWait(t *testing.T) {
	app, rooms, _ := setup(t)
	ctx := context.Background()
	after := 1
	go func() {
		time.Sleep(300 * time.Millisecond)
		rooms.add("c_other", enum.RoleAssistant, "later")
	}()
	out, err := app.Wait(ctx, "c_self", WaitInput{Thread: "c_other", AfterSeq: &after, Timeout: 5})
	if err != nil {
		t.Fatal(err)
	}
	if out["timedOut"] != false || len(out["messages"].([]Message)) != 1 {
		t.Fatalf("wait = %v", out)
	}
	after = 2
	start := time.Now()
	out, _ = app.Wait(ctx, "c_self", WaitInput{Thread: "c_other", AfterSeq: &after, Timeout: 1})
	if out["timedOut"] != true || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("wait timeout = %v after %s", out, time.Since(start))
	}
}

// A busy room is not a refusal, and a relayed prompt never folds into the
// running turn: steer writes no user-role record, so the provenance that tells
// a tab where the message came from would be lost with it. The message waits in
// the room's own queue — arrival order, and the surface already shows how many
// wait.
func TestSendQueuesOnABusyThread(t *testing.T) {
	q := &fakeQueue{}
	app, _, turns := setupWith(t, q, nil)
	ctx := context.Background()
	turns.setBusy("c_other")

	out, err := app.Send(ctx, "c_self", SendInput{Thread: "c_other", Text: "and this"})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "queued" || out["position"] != 1 {
		t.Fatalf("busy send = %v, want queued at position 1", out)
	}
	if _, ok := out["afterSeq"]; ok {
		t.Fatalf("queued carries afterSeq %v — an acceptance is not a promise", out["afterSeq"])
	}
	if len(q.enqueued) != 1 || q.enqueued[0] != "c_other: and this" {
		t.Fatalf("enqueued = %v, want the sender's text alone", q.enqueued)
	}
	if len(q.relays) != 1 || q.relays[0] == nil || q.relays[0].ID != "c_self" {
		t.Fatalf("relays = %v, want the provenance carried beside the text", q.relays)
	}

	// A second message queues behind the first: arrival order, not a race.
	out, err = app.Send(ctx, "c_self", SendInput{Thread: "c_other", Text: "third"})
	if err != nil || out["delivery"] != "queued" || out["position"] != 2 {
		t.Fatalf("second queued = %v, %v, want position 2", out, err)
	}
}

// A thread waiting on the owner's permission answer is refused, not queued:
// a queue would wait behind a human.
func TestSendRefusesAWaitingApproval(t *testing.T) {
	app, rooms, _ := setup(t)
	rooms.mu.Lock()
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_other": {{}}}
	rooms.mu.Unlock()
	_, err := app.Send(context.Background(), "c_self", SendInput{Thread: "c_other", Text: "hello"})
	if code := apperror.As(err).StatusCode(); code != 409 {
		t.Fatalf("waiting approval = %v (status %d), want 409", err, code)
	}
	if !strings.Contains(err.Error(), "permission answer") {
		t.Fatalf("refusal = %v, want it to name the reason", err)
	}
}

// A full queue is refused with the depth, and nothing is written.
func TestSendRefusesAFullQueue(t *testing.T) {
	q := &fakeQueue{full: true, depth: 7}
	app, _, turns := setupWith(t, q, nil)
	turns.setBusy("c_other")
	_, err := app.Send(context.Background(), "c_self", SendInput{Thread: "c_other", Text: "hello"})
	if code := apperror.As(err).StatusCode(); code != 429 {
		t.Fatalf("full queue = %v (status %d), want 429", err, code)
	}
	if !strings.Contains(err.Error(), "7 waiting") {
		t.Fatalf("refusal = %v, want the depth named", err)
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("a refused message was written: %v", q.enqueued)
	}
}

// A stopping server refuses instead of accepting a message it cannot keep.
func TestSendRefusesWhileStopping(t *testing.T) {
	app, _, turns := setupWith(t, &fakeQueue{stopping: true}, nil)
	turns.setBusy("c_other")
	_, err := app.Send(context.Background(), "c_self", SendInput{Thread: "c_other", Text: "hello"})
	if code := apperror.As(err).StatusCode(); code != 503 {
		t.Fatalf("stopping = %v (status %d), want 503", err, code)
	}
}

// Stop cuts the live turn only: accepted messages keep waiting, and the count
// says so — a Stop that silently dropped them would be the bigger surprise.
func TestStopKeepsTheQueueAndReportsIt(t *testing.T) {
	q := &fakeQueue{depth: 3}
	app, _, turns := setupWith(t, q, nil)
	turns.setBusy("c_other")
	out, err := app.Stop(context.Background(), "c_self", StopInput{Thread: "c_other"})
	if err != nil {
		t.Fatal(err)
	}
	if out["stopped"] != true || out["waiting"] != 3 {
		t.Fatalf("stop = %v, want stopped with 3 waiting", out)
	}
	// The thread row counts through the same queue, so the two can never
	// disagree about what survived the Stop.
	if th, ok := out["thread"].(Thread); !ok || th.Waiting != 3 {
		t.Fatalf("stop thread = %v, want the same 3 waiting", out["thread"])
	}
	if q.QueueDepth("c_other") != 3 {
		t.Fatal("Stop dropped the queue")
	}
}

// Every thread row names the room's wait, so a caller that never saw a
// conversation.queued frame still reads the count; an idle room carries no
// field at all.
func TestThreadRowsCarryTheRoomsWait(t *testing.T) {
	app, _, _ := setupWith(t, perRoomQueue{&fakeQueue{}, map[string]int{"c_other": 2}}, nil)
	out, err := app.List(context.Background(), "c_self", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	rows := out["threads"].([]Thread)
	if len(rows) != 2 {
		t.Fatalf("threads = %v", rows)
	}
	for _, row := range rows {
		want := 0
		if row.ID == "c_other" {
			want = 2
		}
		if row.Waiting != want {
			t.Fatalf("%s waiting = %d, want %d", row.ID, row.Waiting, want)
		}
	}
	// The wire form is the contract: nothing waiting means no field.
	raw, err := json.Marshal(Thread{ID: "c_self", Title: "Planner"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "waiting") {
		t.Fatalf("an idle thread row carries a waiting field: %s", raw)
	}
}

// An idle room with someone already waiting queues behind them instead of
// starting a second turn ahead of the queue.
func TestSendQueuesBehindWaitingMessages(t *testing.T) {
	app, _, _ := setupWith(t, &fakeQueue{depth: 1}, nil)
	out, err := app.Send(context.Background(), "c_self", SendInput{Thread: "c_other", Text: "hello"})
	if err != nil || out["delivery"] != "queued" || out["position"] != 2 {
		t.Fatalf("idle with a queue = %v, %v", out, err)
	}
}

// fakeSteers stands in for a room's running turn: taken decides whether a live
// turn accepts the input, err is the refusal it answers with (a full mailbox).
type fakeSteers struct {
	mu     sync.Mutex
	taken  bool
	err    error
	record *entity.Message
	inputs []valueobject.UserInput
}

func (f *fakeSteers) SteerInput(_ context.Context, _ string, in valueobject.UserInput) (bool, *entity.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, nil, f.err
	}
	if !f.taken {
		return false, f.record, nil
	}
	f.inputs = append(f.inputs, in)
	return true, f.record, nil
}

// A busy room takes the prompt through its running turn: the tool reports a
// steer, and nothing is written to the queue behind it.
func TestSendToBusyRoomSteers(t *testing.T) {
	steers := &fakeSteers{taken: true}
	q := &fakeQueue{}
	app, _, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	out, err := app.Send(t.Context(), "c_self", SendInput{Thread: "c_other", Text: "status please"})
	if err != nil || out["delivery"] != "steer" {
		t.Fatalf("send to a busy room = %v, %v, want a steer", out, err)
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("a steer also queued %v", q.enqueued)
	}
	if len(steers.inputs) != 1 || steers.inputs[0].Text != "status please" || steers.inputs[0].Relay == nil || steers.inputs[0].Relay.ID != "c_self" {
		t.Fatalf("steered inputs = %+v, want the text with its sender's record", steers.inputs)
	}
}

// A full steering mailbox is a refusal with nothing written: the message is not
// in the room and not in its queue.
func TestSendToBusyRoomWithAFullMailboxRefuses(t *testing.T) {
	steers := &fakeSteers{err: apperror.New(429, "that thread's steering mailbox is full", nil)}
	q := &fakeQueue{}
	app, rooms, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	before, err := rooms.History(t.Context(), "c_other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "c_self", SendInput{Thread: "c_other", Text: "too much"}); apperror.As(err).StatusCode() != 429 {
		t.Fatalf("full mailbox = %v, want 429", err)
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("a refused steer was queued: %v", q.enqueued)
	}
	after, err := rooms.History(t.Context(), "c_other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("a refused steer wrote %d messages", len(after)-len(before))
	}
}

// When a live steer wrote the acceptance line but lost the end-of-turn race,
// the queue fallback carries that same row. Nothing downstream gets the chance
// to write a second provenance line for the same prompt.
func TestSteerFallbackCarriesTheSameAcceptanceRecord(t *testing.T) {
	rec, err := entity.NewUserMessage(valueobject.UserInput{Text: "status please"})
	if err != nil {
		t.Fatal(err)
	}
	steers := &fakeSteers{record: &rec}
	q := &fakeQueue{}
	app, _, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	out, err := app.Send(t.Context(), "c_self", SendInput{Thread: "c_other", Text: "status please"})
	if err != nil || out["delivery"] != "queued" {
		t.Fatalf("fallback = %v, %v, want queued", out, err)
	}
	if len(q.accepted) != 1 || q.accepted[0] == nil || q.accepted[0].ID() != rec.ID() {
		t.Fatalf("fallback accepted records = %+v, want the steer's row", q.accepted)
	}
}

// A turn that took no input leaves the message to the queue: the fallback is
// still there for the race between "busy" and "the turn just ended".
func TestSendFallsBackToTheQueueWhenNoTurnTakesIt(t *testing.T) {
	steers := &fakeSteers{}
	q := &fakeQueue{}
	app, _, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	out, err := app.Send(t.Context(), "c_self", SendInput{Thread: "c_other", Text: "and this"})
	if err != nil || out["delivery"] != "queued" {
		t.Fatalf("no live turn took it: %v, %v, want queued", out, err)
	}
	if len(q.enqueued) != 1 {
		t.Fatalf("enqueued = %v, want one", q.enqueued)
	}
}

// negotiatedCatalog is the model list the server's handshake recorded.
type negotiatedCatalog struct {
	models map[string][]dservice.AgentModel
}

func (c negotiatedCatalog) Catalog(_ context.Context, id string) (drepo.AgentCatalog, error) {
	return drepo.AgentCatalog{Models: c.models[id]}, nil
}

func TestSpawnRejectsAModelOutsideTheNegotiatedCatalog(t *testing.T) {
	app, rooms, turns := setup(t)
	app.models = negotiatedCatalog{models: map[string][]dservice.AgentModel{
		"cursor": {
			{ID: "grok-4.7", Name: "Grok 4.7", Current: true},
			{ID: "grok-4.6", Name: "Grok 4.6"},
		},
	}}
	ctx := context.Background()

	out, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor", Model: "grok-4.7-high"})
	if err == nil {
		t.Fatalf("spawn accepted a model the catalog does not offer: %+v", out)
	}
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "grok-4.7") || !strings.Contains(err.Error(), "grok-4.6") {
		t.Fatalf("refusal = %v, want 400 naming the offered ids", err)
	}
	_, err = app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor", Model: "unknown-4.7[context=256k,reasoning_effort=high,fast=true]"})
	if err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("composite id with an unknown base accepted: %v", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused model started a turn: %+v", r)
	default:
	}
	rooms.mu.Lock()
	n := len(rooms.infos)
	rooms.mu.Unlock()
	if n != 2 {
		t.Fatalf("a refused spawn left %d rooms, want the two that already existed", n)
	}

	// No catalog yet: a named model is still refused, and an empty model
	// is the agent's own default.
	app.models = negotiatedCatalog{}
	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor", Model: "grok-4.7"}); err == nil || !strings.Contains(err.Error(), "not been negotiated") {
		t.Fatalf("unnegotiated catalog = %v", err)
	}
	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor"}); err != nil {
		t.Fatalf("empty model = %v, want the agent default", err)
	}
	r := <-turns.runs
	if r.agent != "cursor" || r.model != "" {
		t.Fatalf("default spawn = %+v", r)
	}

	app.models = negotiatedCatalog{models: map[string][]dservice.AgentModel{
		"cursor": {{ID: "grok-4.7", Name: "Grok 4.7", Current: true}},
	}}
	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor", Model: "grok-4.7"}); err != nil {
		t.Fatal(err)
	}
	r = <-turns.runs
	if r.agent != "cursor" || r.model != "grok-4.7" {
		t.Fatalf("offered model = %+v", r)
	}

	// A catalog that was never wired refuses a named model instead of storing it.
	app.models = nil
	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "go", Agent: "cursor", Model: "grok-4.7[max]"}); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("unwired catalog = %v, want 503", err)
	}
}

// Interrupted and an unreadable terminal are never idle. The list and the
// detail row both say so, through the same constructor the server uses.
func TestLifecycleNeverMapsInterruptedOrUnreadableToIdle(t *testing.T) {
	app, rooms, turns := setup(t)
	cut, err := entity.NewMessage(enum.RoleAssistant, "cut off")
	if err != nil {
		t.Fatal(err)
	}
	cut.SetFinishReason(enum.FinishReasonInterrupted)
	rooms.infos = append(rooms.infos,
		drepo.ConversationInfo{ID: "c_cut"},
		drepo.ConversationInfo{ID: "c_bad", Terminal: "not-a-terminal"},
		drepo.ConversationInfo{ID: "c_fail", Terminal: "failed"},
		drepo.ConversationInfo{ID: "c_dark"},
		drepo.ConversationInfo{ID: "c_live"},
	)
	rooms.msgs["c_cut"] = []entity.Message{cut}
	rooms.msgs["c_dark"] = []entity.Message{cut}
	rooms.histErr = map[string]error{"c_dark": apperror.New(500, "history unreadable", nil)}
	turns.setBusy("c_live")
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_live": {{}}}

	out, err := app.List(context.Background(), "c_self", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range out["threads"].([]Thread) {
		got[row.ID] = row.Lifecycle
		if row.Lifecycle == "" {
			t.Fatalf("%s omitted lifecycle", row.ID)
		}
	}
	if got["c_cut"] != "interrupted" || got["c_cut"] == "idle" {
		t.Fatalf("interrupted room = %q, want interrupted", got["c_cut"])
	}
	if got["c_bad"] != "unknown" || got["c_bad"] == "idle" {
		t.Fatalf("unreadable terminal = %q, want unknown", got["c_bad"])
	}
	if got["c_dark"] != "unknown" || got["c_dark"] == "idle" {
		t.Fatalf("unreadable history = %q, want unknown", got["c_dark"])
	}
	if got["c_fail"] != "failed" || got["c_fail"] == "idle" {
		t.Fatalf("failed room = %q, want failed", got["c_fail"])
	}
	if got["c_live"] != "approval" {
		t.Fatalf("live approval = %q, want approval", got["c_live"])
	}
	read, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_cut"})
	if err != nil {
		t.Fatal(err)
	}
	if read["thread"].(Thread).Lifecycle != "interrupted" {
		t.Fatalf("detail = %+v, want interrupted", read["thread"])
	}
}

// A stored "completed" does not make the room idle when the history it
// names cannot be read. An empty tail against a positive count is that case.
func TestStoredCompletedIsUnknownWhenHistoryIsEmpty(t *testing.T) {
	app, rooms, _ := setup(t)
	done, err := entity.NewMessage(enum.RoleAssistant, "ok")
	if err != nil {
		t.Fatal(err)
	}
	done.SetFinishReason(enum.FinishReasonStop)
	rooms.infos = append(rooms.infos,
		drepo.ConversationInfo{ID: "c_gone", Terminal: "completed", MessageCount: 5, ActiveCount: 5},
		drepo.ConversationInfo{ID: "c_done", Terminal: "completed", MessageCount: 1, ActiveCount: 1},
	)
	rooms.msgs["c_done"] = []entity.Message{done}
	out, err := app.List(context.Background(), "c_self", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range out["threads"].([]Thread) {
		got[row.ID] = row.Lifecycle
	}
	if got["c_gone"] != "unknown" {
		t.Fatalf("unreadable history = %q, want unknown", got["c_gone"])
	}
	if got["c_done"] != "idle" {
		t.Fatalf("readable completed history = %q, want idle", got["c_done"])
	}
}

func TestSpawnThatDoesNotAdmitIsAnError(t *testing.T) {
	app, rooms, turns := setup(t)
	turns.fail = apperror.New(503, "server is shutting down", nil)
	if _, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "go"}); apperror.As(err).StatusCode() != 503 || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("unadmitted start = %v, want the cause", err)
	}
	rooms.mu.Lock()
	n := len(rooms.infos)
	rooms.mu.Unlock()
	if n != 2 {
		t.Fatalf("a start that did not admit left %d rooms", n)
	}
}

// A window cuts long text; asking for one seq answers it whole, with the
// call's output.
func TestReadOneMessageWhole(t *testing.T) {
	app, rooms, _ := setup(t)
	long := strings.Repeat("a", maxText+10) + "END"
	reply, err := entity.NewMessage(enum.RoleAssistant, long)
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("t1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetOutput("OUTPUT")
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	reply.SetAuthor(valueobject.Author{AgentID: "devin"})
	rooms.msgs["c_other"] = []entity.Message{reply}
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_other" {
			rooms.infos[i].MessageCount = 1
		}
	}
	read := func(in ReadInput) Message {
		t.Helper()
		in.Thread = "c_other"
		out, err := app.Read(context.Background(), "c_self", in)
		if err != nil {
			t.Fatal(err)
		}
		return out["messages"].([]Message)[0]
	}
	if got := read(ReadInput{}); strings.HasSuffix(got.Text, "END") || got.Calls != nil || got.By == nil || got.By.Agent != "devin" {
		t.Fatalf("window row = %+v", got)
	}
	// Without the tools flag a call reads by what it did, not by its raw
	// input; with the flag the exact input is still what crosses.
	if got := read(ReadInput{}); len(got.Tools) != 1 || got.Tools[0] != "exec: Ran ls" {
		t.Fatalf("window tools = %q, want the activity line", got.Tools)
	}
	if got := read(ReadInput{IncludeToolData: true}); len(got.Tools) != 1 || got.Tools[0] != `exec {"command":"ls"}` {
		t.Fatalf("window tools with the flag = %q", got.Tools)
	}
	seq := 0
	if got := read(ReadInput{Seq: &seq}); got.Text != long || len(got.Calls) != 1 || got.Calls[0].Output != "OUTPUT" {
		t.Fatalf("whole row calls = %+v, text %d bytes", got.Calls, len(got.Text))
	}
	if got := read(ReadInput{Seq: &seq}); got.Calls[0].Description != "Ran ls" || got.Calls[0].Name != "exec" {
		t.Fatalf("whole row description = %q (name %q)", got.Calls[0].Description, got.Calls[0].Name)
	}
	missing := 5
	if _, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_other", Seq: &missing}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("err = %v, want 404", err)
	}
}

// A whole-message read answers even an oversized message and oversized
// tool payloads uncut — the turn boundary's spill file is what bounds the
// model's view, not this read.
func TestReadSeqReturnsOversizedMessageWhole(t *testing.T) {
	app, rooms, _ := setup(t)
	long := strings.Repeat("b", 100*1024) + "TAIL"
	bigIn := strings.Repeat("i", 50*1024)
	bigOut := strings.Repeat("o", 90*1024)
	reply, err := entity.NewMessage(enum.RoleAssistant, long)
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("t1", "exec", bigIn, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetOutput(bigOut)
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	rooms.msgs["c_other"] = []entity.Message{reply}
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_other" {
			rooms.infos[i].MessageCount = 1
		}
	}
	seq := 0
	out, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_other", Seq: &seq})
	if err != nil {
		t.Fatal(err)
	}
	msgs := out["messages"].([]Message)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	got := msgs[0]
	if got.Text != long {
		t.Fatalf("text = %d bytes ending %q, want the whole %d-byte message", len(got.Text), got.Text[max(0, len(got.Text)-8):], len(long))
	}
	if len(got.Calls) != 1 || got.Calls[0].Input != bigIn || got.Calls[0].Output != bigOut {
		t.Fatalf("calls = %+v, want input and output whole", got.Calls)
	}
}

// T8 (#285 design B): the spawn gate accepts what the catalog offers — a
// plain row id, a group row id, or a member id inside a group's Members —
// and refuses anything else, naming the row and member ids it does offer.
func TestOfferedModelAcceptsGroupKeysAndMembers(t *testing.T) {
	app, _, _ := setup(t)
	app.models = negotiatedCatalog{models: map[string][]dservice.AgentModel{
		"cursor": {
			{ID: "default[]", Name: "Default"},
			{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Members: []dservice.AgentModelMember{
				{ID: "claude-opus-5-5[context=300k,effort=medium,fast=false]"},
				{ID: "claude-opus-5-5[context=300k,effort=max,fast=true]"},
			}},
			{ID: "gpt-6.2-sol", Name: "gpt-6.2-sol"},
		},
	}}
	ctx := context.Background()

	for _, m := range []string{
		"",                // the agent's own default
		"default[]",       // a plain row id, unusable bracket and all
		"claude-opus-5-5", // a group row id — resolves to a member at send
		"gpt-6.2-sol",     // another plain row id
		"claude-opus-5-5[context=300k,effort=medium,fast=false]", // an advertised member id
		"claude-opus-5-5[context=300k,effort=max,fast=true]",     // another member id
	} {
		if err := app.offeredModel(ctx, "cursor", m); err != nil {
			t.Fatalf("offeredModel(%q) = %v, want accepted", m, err)
		}
	}

	for _, m := range []string{
		"claude-opus-5-5[context=999k,effort=max,fast=true]", // same base, not advertised
		"gemini-3[high]", // a different base entirely
	} {
		err := app.offeredModel(ctx, "cursor", m)
		if err == nil || apperror.As(err).StatusCode() != 400 {
			t.Fatalf("offeredModel(%q) = %v, want a 400 refusal", m, err)
		}
	}
	err := app.offeredModel(ctx, "cursor", "gemini-3[high]")
	if !strings.Contains(err.Error(), "claude-opus-5-5[") || !strings.Contains(err.Error(), "gpt-6.2-sol") {
		t.Fatalf("refusal = %v, want it to name the row and member ids offered", err)
	}
}

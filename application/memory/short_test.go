package appmemory

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repomemorymaintenance "github.com/jahrulnr/nusashell/infrastructure/repository/memorymaintenance"
	repomemoryshort "github.com/jahrulnr/nusashell/infrastructure/repository/memoryshort"
	repomessagefeedback "github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// shortRooms is the rooms fake for the short-memory pass: the threads
// UpdatedSince reports (newest first), the ones kept out of memory, and
// each thread's history. It records the since it was asked with.
type shortRooms struct {
	updated   []string
	off       map[string]bool
	sandboxed map[string]bool
	projects  map[string]string
	gates     map[string][2]bool
	msgs      map[string][]entity.Message
	since     []time.Time
}

func (r *shortRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{ID: id,
		ProjectID:   r.projects[id],
		MemoryOff:   r.off[id],
		Environment: enum.EnvironmentLocal, Marks: valueobject.RoomMarks{Sandboxed: r.sandboxed[id]}}, nil
}

func (r *shortRooms) LoadAt(_ context.Context, convID string, _, _ int) ([]entity.Message, error) {
	return r.msgs[convID], nil
}

func (r *shortRooms) UpdatedSince(_ context.Context, since time.Time) ([]string, error) {
	r.since = append(r.since, since)
	return r.updated, nil
}

// shortFixture is a pass-ready app with the short-memory port wired:
// real repositories on a scratch database, a controllable clock, and a
// rooms fake the test fills.
type shortFixture struct {
	app   *App
	now   time.Time
	on    bool
	rooms *shortRooms
	short drepo.ShortMemories
	model *fakeModel
}

func shortSetup(t *testing.T, rooms *shortRooms) *shortFixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &shortFixture{
		now:   time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC),
		on:    true,
		rooms: rooms,
		short: repomemoryshort.New(db),
		model: &fakeModel{reply: ops()},
	}
	f.app = New(Deps{
		Memories:      repomemory.New(db),
		Projects:      testProjects{gates: rooms.gates},
		Proposals:     repomemory.NewProposals(db),
		Rooms:         rooms,
		Redact:        redact.String,
		Enabled:       func() bool { return f.on },
		Consolidation: func() string { return "suggest" },
		MaintainAt:    func() string { return "03:00" },
		Maintenance:   repomemorymaintenance.New(db),
		Feedbacks:     repomessagefeedback.New(db),
		Short:         f.short,
	})
	f.app.now = func() time.Time { return f.now }
	f.app.UseGenerator(f.model.generate)
	return f
}

// shortT0 is a message time inside the first pass's window.
var shortT0 = time.Date(2026, 3, 10, 3, 0, 0, 0, time.UTC)

// ownerLine is one owner message stamped at a chosen time — the owner's
// own web chat, the only provenance the pass windows count.
func ownerLine(t *testing.T, id, text string, at time.Time) entity.Message {
	t.Helper()
	m := msg(t, enum.RoleUser, id, text)
	m.SetOrigin(enum.TurnOriginWeb)
	m.SetCreatedAt(at)
	return m
}

// seed stores topics directly, label → summary, the way an earlier pass
// left them.
func (f *shortFixture) seed(t *testing.T, topics map[string]string) {
	t.Helper()
	sm := aggregate.NewShortMemory()
	for label, summary := range topics {
		topic, err := entity.NewShortTopic("", label, summary, "2026-03-09", f.now.Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		topic.SetWeight(1)
		sm.Hydrate(topic)
	}
	if err := f.short.Save(t.Context(), sm); err != nil {
		t.Fatal(err)
	}
}

func (f *shortFixture) topics(t *testing.T) *aggregate.ShortMemory {
	t.Helper()
	sm, err := f.short.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

func (f *shortFixture) status(t *testing.T) MaintenanceView {
	t.Helper()
	v, err := f.app.Maintenance(t.Context(), f.now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestShortStepEmptyWindowStillDecays(t *testing.T) {
	rooms := &shortRooms{updated: []string{"c_web"}, msgs: map[string][]entity.Message{"c_web": {}}}
	f := shortSetup(t, rooms)

	// First pass: records ok, asks nothing.
	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceOK {
		t.Fatalf("first pass: %+v", v)
	}
	f.seed(t, map[string]string{"deploys": "ship on fridays"})

	// A week later, still nothing said: the topic halves and stays.
	f.now = f.now.Add(7 * 24 * time.Hour)
	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if f.model.calls != 0 {
		t.Fatalf("the generator was called %d times on empty windows", f.model.calls)
	}
	topics := f.topics(t).Topics()
	if len(topics) != 1 || topics[0].Weight() != 0.5 {
		t.Fatalf("decay did not run: %+v", topics)
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceOK {
		t.Fatalf("second pass: %+v", v)
	}
}

func TestShortStepWindowStartsAtLastOK(t *testing.T) {
	rooms := &shortRooms{updated: []string{"c_web"}, msgs: map[string][]entity.Message{"c_web": {}}}
	f := shortSetup(t, rooms)
	first := f.now
	if err := f.app.RunMaintenance(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	// One line before the ok stamp, one after: only the later is read.
	f.now = first.Add(48 * time.Hour)
	rooms.msgs["c_web"] = []entity.Message{
		ownerLine(t, "m_old", "talked about the old thing", first.Add(-time.Hour)),
		ownerLine(t, "m_new", "talked about the new thing", first.Add(time.Hour)),
	}
	f.model.reply = ops()

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.model.input, "[owner #m_new]") || !strings.Contains(f.model.input, "new thing") {
		t.Fatalf("the in-window line is missing:\n%s", f.model.input)
	}
	if strings.Contains(f.model.input, "old thing") {
		t.Fatalf("a line before last ok reached the model:\n%s", f.model.input)
	}
	if got := rooms.since[len(rooms.since)-1]; !got.Equal(first) {
		t.Fatalf("UpdatedSince got %v, want the last ok %v", got, first)
	}
}

func TestShortStepSkipsMemoryOffThreads(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web", "c_off"},
		off:     map[string]bool{"c_off": true},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "we ship the release on fridays", shortT0)},
			"c_off": {ownerLine(t, "m_2", "secret words from the off thread", shortT0)},
		},
	}
	f := shortSetup(t, rooms)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.model.input, "ship the release") {
		t.Fatalf("the on thread's line is missing:\n%s", f.model.input)
	}
	if strings.Contains(f.model.input, "secret words") {
		t.Fatalf("a memory-off thread's line reached the model:\n%s", f.model.input)
	}
}

func TestShortStepAppliesOps(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "we ship the release on fridays", shortT0)},
		},
	}
	f := shortSetup(t, rooms)
	f.seed(t, map[string]string{"deploys": "ship days"})
	id := f.topics(t).Topics()[0].ID()
	f.model.reply = ops(
		`{"op":"seen","id":"`+id+`","evidence":"ship the release on fridays"}`,
		`{"op":"add","label":"Release train","summary":"weekly ship","evidence":"ship the release on fridays"}`,
		`{"op":"add","label":"Imagined","summary":"never said","evidence":"words never written"}`,
		`{"op":"add","label":"Too long","summary":"`+strings.Repeat("x", entity.ShortTopicSummaryMax+1)+`","evidence":"ship the release on fridays"}`,
		`{"op":"seen","id":"stt_missing","evidence":"ship the release on fridays"}`,
		`{"op":"teleport","id":"`+id+`","evidence":"ship the release on fridays"}`,
	)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	got := f.topics(t).Topics()
	if len(got) != 2 {
		t.Fatalf("ops applied wrong: %+v", got)
	}
	var bumped, added *entity.ShortTopic
	for _, topic := range got {
		if topic.ID() == id {
			bumped = topic
		} else {
			added = topic
		}
	}
	// First pass decays by the cap (14 days → ×0.25), then the seen bumps.
	if bumped == nil || bumped.Weight() != 1.25 || bumped.DaysSeen() != 2 {
		t.Fatalf("seen did not bump once: %+v", bumped)
	}
	if want := f.now.Local().Format("2006-01-02"); bumped.LastSeen() != want {
		t.Fatalf("last seen %q, want %q", bumped.LastSeen(), want)
	}
	if added == nil || added.Label() != "Release train" || added.Weight() != 1 {
		t.Fatalf("add did not create: %+v", added)
	}
}

var errShort = errors.New("utility down")

func TestShortStepGeneratorErrorKeepsTopics(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "we ship the release on fridays", shortT0)},
		},
	}
	f := shortSetup(t, rooms)
	f.seed(t, map[string]string{"deploys": "ship days"})
	want := f.topics(t).Topics()[0].Weight()
	f.model.err = errShort

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceFailed {
		t.Fatalf("status %+v", v)
	}
	got := f.topics(t).Topics()
	if len(got) != 1 || got[0].Weight() != want {
		t.Fatalf("a failed step saved: %+v", got)
	}
}

func TestForgetTopicWaitsForPass(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "we ship the release on fridays", shortT0)},
		},
	}
	f := shortSetup(t, rooms)
	f.seed(t, map[string]string{"deploys": "ship days"})
	id := f.topics(t).Topics()[0].ID()

	entered := make(chan struct{})
	release := make(chan struct{})
	f.app.UseGenerator(func(context.Context, appconversation.TextCall) (appconversation.TextAnswer, error) {
		close(entered)
		<-release
		return appconversation.TextAnswer{Text: ops()}, nil
	})
	runDone := make(chan error, 1)
	go func() { runDone <- f.app.RunMaintenance(t.Context(), f.now) }()
	<-entered

	forgot := make(chan bool, 1)
	go func() {
		ok, err := f.app.ForgetTopic(t.Context(), id)
		if err != nil {
			t.Error(err)
		}
		forgot <- ok
	}()
	select {
	case <-forgot:
		t.Fatal("ForgetTopic returned while the pass ran")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}
	if !<-forgot {
		t.Fatal("ForgetTopic answered false for a stored topic")
	}
	if got := f.topics(t).Topics(); len(got) != 0 {
		t.Fatalf("the forgotten topic came back: %+v", got)
	}
}

func TestShortIndexSectionOnlyInHydration(t *testing.T) {
	rooms := &shortRooms{
		updated:  nil,
		projects: map[string]string{"c_web": "p_web"},
		gates:    map[string][2]bool{"p_web": {false, true}},
		msgs:     map[string][]entity.Message{},
	}
	f := shortSetup(t, rooms)
	f.seed(t, map[string]string{"deploys": "ship days"})

	idx, err := f.app.Index(t.Context(), "c_web")
	if err != nil {
		t.Fatal(err)
	}
	// Short memory is not a global-scope memory row. The project gate for
	// global scope removes those rows, while this separate owner-activity
	// section remains part of hydration.
	if !strings.Contains(idx, "Short memory — what the owner has been working on lately") ||
		!strings.Contains(idx, "- deploys — ship days") {
		t.Fatalf("the hydration index lacks the section:\n%s", idx)
	}
	// Consolidation renders the plain long-memory index: a topic there
	// would read as a memory to update.
	if _, err := f.app.Consolidate(t.Context(), "c_web", sealed(t)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.model.input, "Short memory —") {
		t.Fatalf("consolidation saw the short-memory section:\n%s", f.model.input)
	}
}

func TestShortStepSkippedWhenMemoryOff(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "we ship the release on fridays", shortT0)},
		},
	}
	f := shortSetup(t, rooms)
	f.on = false

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceSkipped {
		t.Fatalf("status %+v", v)
	}
	if f.model.calls != 0 || len(rooms.since) != 0 {
		t.Fatalf("the step ran with memory off: calls %d since %v", f.model.calls, rooms.since)
	}
}

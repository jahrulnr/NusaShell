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
	repolearned "github.com/jahrulnr/nusashell/infrastructure/repository/learned"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repomemorymaintenance "github.com/jahrulnr/nusashell/infrastructure/repository/memorymaintenance"
	repomemoryshort "github.com/jahrulnr/nusashell/infrastructure/repository/memoryshort"
	repomessagefeedback "github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// learnModel answers the pass's utility calls by system prompt: the
// learn prompt gets learnReply, everything else gets shortReply. It
// records the order the steps ran and keeps both inputs.
type learnModel struct {
	shortReply string
	learnReply string
	shortErr   error
	learnErr   error
	calls      []string
	shortIn    string
	learnIn    string
}

func (m *learnModel) generate(_ context.Context, call appconversation.TextCall) (appconversation.TextAnswer, error) {
	if call.Task != enum.TextTaskMemory {
		return appconversation.TextAnswer{}, errors.New("memory ran the " + call.Task.String() + " task")
	}
	if call.Variant == "learn" {
		m.calls = append(m.calls, "learn")
		m.learnIn = call.User
		return appconversation.TextAnswer{Text: m.learnReply}, m.learnErr
	}
	m.calls = append(m.calls, "short")
	m.shortIn = call.User
	return appconversation.TextAnswer{Text: m.shortReply}, m.shortErr
}

// learnFixture is a pass-ready app with the learned-lines port wired on
// top of the short-memory fixture's shape.
type learnFixture struct {
	app     *App
	now     time.Time
	on      bool
	learnOn bool
	rooms   *shortRooms
	learned drepo.LearnedLines
	model   *learnModel
}

func learnSetup(t *testing.T, rooms *shortRooms) *learnFixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &learnFixture{
		now:     time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC),
		on:      true,
		learnOn: true,
		rooms:   rooms,
		learned: repolearned.New(db),
		model:   &learnModel{shortReply: ops(), learnReply: ops()},
	}
	f.app = New(Deps{
		Memories:      repomemory.New(db),
		Projects:      testProjects{},
		Proposals:     repomemory.NewProposals(db),
		Rooms:         rooms,
		Redact:        redact.String,
		Enabled:       func() bool { return f.on },
		Consolidation: func() string { return "suggest" },
		MaintainAt:    func() string { return "03:00" },
		Maintenance:   repomemorymaintenance.New(db),
		Feedbacks:     repomessagefeedback.New(db),
		Short:         repomemoryshort.New(db),
		Learned:       f.learned,
		Learn:         func() bool { return f.learnOn },
	})
	f.app.now = func() time.Time { return f.now }
	f.app.UseGenerator(f.model.generate)
	return f
}

// learnRooms is one on thread with one owner line inside the window.
func learnRooms(t *testing.T) *shortRooms {
	t.Helper()
	return &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "I always deploy on Fridays, never on Mondays, and I write in casual Indonesian.", t0)},
		},
	}
}

var t0 = shortT0

func (f *learnFixture) lines(t *testing.T) []valueobject.LearnedLine {
	t.Helper()
	lines, err := f.learned.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func (f *learnFixture) seed(t *testing.T, kind enum.LearnedKind, text string) string {
	t.Helper()
	p := aggregate.NewLearnedProfile()
	for _, l := range f.lines(t) {
		p.Hydrate(l)
	}
	if err := p.Add(kind, text, "seeded evidence", "m_seed", f.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.learned.Save(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	return p.Lines()[len(p.Lines())-1].ID()
}

func TestLearnStepAppliesOps(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	aboutID := f.seed(t, enum.LearnedKindAbout, "Writes formally.")
	styleID := f.seed(t, enum.LearnedKindStyle, "Keep it formal.")
	f.model.learnReply = ops(
		`{"op":"add","kind":"about","text":"Writes in casual Indonesian.","evidence":"casual Indonesian"}`,
		`{"op":"update","id":"`+aboutID+`","text":"Deploys on Fridays only.","evidence":"deploy on Fridays"}`,
		`{"op":"drop","id":"`+styleID+`","evidence":"never on Mondays"}`,
	)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	lines := f.lines(t)
	if len(lines) != 2 {
		t.Fatalf("lines = %+v", lines)
	}
	var updated, added bool
	for _, l := range lines {
		switch {
		case l.ID() == aboutID && l.Text() == "Deploys on Fridays only." && l.Kind() == enum.LearnedKindAbout:
			updated = true
			if l.EvidenceMessageID() != "m_1" {
				t.Fatalf("evidence message id = %q", l.EvidenceMessageID())
			}
		case l.Text() == "Writes in casual Indonesian." && l.Kind() == enum.LearnedKindAbout:
			added = true
		default:
			t.Fatalf("unexpected line %+v", l)
		}
	}
	if !updated || !added {
		t.Fatalf("ops not applied: %+v", lines)
	}
}

func TestLearnStepDropsBadOps(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	seedID := f.seed(t, enum.LearnedKindAbout, "Writes formally.")
	f.model.learnReply = ops(
		`{"op":"add","kind":"about","text":"Invented fact.","evidence":"words never written"}`,
		`{"op":"update","id":"ll_missing","text":"New text.","evidence":"deploy on Fridays"}`,
		`{"op":"add","kind":"bogus","text":"Bad kind.","evidence":"deploy on Fridays"}`,
		`{"op":"add","kind":"about","text":"`+strings.Repeat("x", 201)+`","evidence":"deploy on Fridays"}`,
		`{"op":"teleport","id":"`+seedID+`","evidence":"deploy on Fridays"}`,
	)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	lines := f.lines(t)
	if len(lines) != 1 || lines[0].ID() != seedID || lines[0].Text() != "Writes formally." {
		t.Fatalf("bad ops changed the set: %+v", lines)
	}
}

// A merge's text is scrubbed like any other op text: a credential in it
// refuses the whole merge and both lines stay.
func TestLearnStepMergeWithCredentialRefused(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	keepID := f.seed(t, enum.LearnedKindAbout, "Likes Go.")
	fromID := f.seed(t, enum.LearnedKindAbout, "Likes Go a lot.")
	f.model.learnReply = ops(
		`{"op":"merge","id":"` + keepID + `","from":"` + fromID + `","text":"Likes Go; token sk-abcdef123456"}`,
	)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	lines := f.lines(t)
	if len(lines) != 2 {
		t.Fatalf("lines = %+v, want both originals kept", lines)
	}
	var keep, from bool
	for _, l := range lines {
		switch l.ID() {
		case keepID:
			keep = l.Text() == "Likes Go."
		case fromID:
			from = l.Text() == "Likes Go a lot."
		}
	}
	if !keep || !from {
		t.Fatalf("the refused merge changed a line: %+v", lines)
	}
}

func TestLearnStepOpsCapped(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	var list []string
	for i := range aggregate.LearnedOpsMax + 3 {
		list = append(list, `{"op":"add","kind":"about","text":"fact number `+string(rune('a'+i))+`","evidence":"deploy on Fridays"}`)
	}
	f.model.learnReply = ops(list...)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if got := len(f.lines(t)); got != aggregate.LearnedOpsMax {
		t.Fatalf("applied %d lines, want the %d-op cap", got, aggregate.LearnedOpsMax)
	}
}

func TestLearnStepLearnOffSkips(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	f.learnOn = false

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.model.calls {
		if c == "learn" {
			t.Fatal("the learn step ran with memory.learn off")
		}
	}
	if got := len(f.lines(t)); got != 0 {
		t.Fatalf("learned %d lines with learning off", got)
	}
}

func TestLearnStepMemoryOffSkipsPass(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	f.on = false

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if len(f.model.calls) != 0 {
		t.Fatalf("the pass called the model %v with memory off", f.model.calls)
	}
}

func TestLearnStepSkipsMemoryOffThreads(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web", "c_off"},
		off:     map[string]bool{"c_off": true},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "I write in casual Indonesian.", t0)},
			"c_off": {ownerLine(t, "m_2", "secret words from the off thread", t0)},
		},
	}
	f := learnSetup(t, rooms)
	f.model.learnReply = ops(`{"op":"add","kind":"about","text":"Writes casually.","evidence":"casual Indonesian"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.model.learnIn, "secret words") {
		t.Fatalf("a memory-off thread's line reached the learn prompt:\n%s", f.model.learnIn)
	}
	if !strings.Contains(f.model.learnIn, "casual Indonesian") {
		t.Fatalf("the on thread's line is missing:\n%s", f.model.learnIn)
	}
	// And the learned line came from real evidence only.
	if got := len(f.lines(t)); got != 1 {
		t.Fatalf("learned %d lines", got)
	}
}

var errLearn = errors.New("learn utility down")

func TestLearnStepGeneratorErrorKeepsLines(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	seedID := f.seed(t, enum.LearnedKindAbout, "Writes formally.")
	f.model.learnErr = errLearn

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	v, err := f.app.Maintenance(t.Context(), f.now)
	if err != nil {
		t.Fatal(err)
	}
	if v.LastRunStatus != enum.MaintenanceFailed {
		t.Fatalf("status = %s, want failed", v.LastRunStatus)
	}
	lines := f.lines(t)
	if len(lines) != 1 || lines[0].ID() != seedID {
		t.Fatalf("a failed learn step changed the set: %+v", lines)
	}
}

func TestLearnStepEmptyWindowAsksNothing(t *testing.T) {
	rooms := &shortRooms{updated: []string{"c_web"}, msgs: map[string][]entity.Message{"c_web": {}}}
	f := learnSetup(t, rooms)
	f.model.learnReply = ops(`{"op":"add","kind":"about","text":"Invented.","evidence":"nothing"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.model.calls {
		if c == "learn" {
			t.Fatal("the learn step called the model on an empty window")
		}
	}
	if got := len(f.lines(t)); got != 0 {
		t.Fatalf("learned %d lines on an empty window", got)
	}
}

func TestLearnStepRunsAfterShortOnSameWindow(t *testing.T) {
	f := learnSetup(t, learnRooms(t))
	f.model.learnReply = ops()

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	want := []string{"short", "learn"}
	if len(f.model.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", f.model.calls, want)
	}
	for i := range want {
		if f.model.calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", f.model.calls, want)
		}
	}
	// Both steps read the same window: the owner_messages block is
	// identical, and UpdatedSince was asked the same `since`.
	shortMsgs := between(f.model.shortIn, "<owner_messages>", "</owner_messages>")
	learnMsgs := between(f.model.learnIn, "<owner_messages>", "</owner_messages>")
	if shortMsgs != learnMsgs || !strings.Contains(learnMsgs, "[owner #m_1]") {
		t.Fatalf("the steps read different windows:\nshort:%s\nlearn:%s", shortMsgs, learnMsgs)
	}
	if !strings.Contains(f.model.learnIn, "<learned about=") || !strings.Contains(f.model.learnIn, "<owner_messages>") {
		t.Fatalf("the learn prompt lacks its blocks:\n%s", f.model.learnIn)
	}
	// The learn step's activity scan asks UpdatedSince once more, with the
	// activity window's own start — the two message windows still match.
	if len(f.rooms.since) < 2 || !f.rooms.since[0].Equal(f.rooms.since[1]) {
		t.Fatalf("UpdatedSince asks differ: %v", f.rooms.since)
	}
}

func between(s, open, close string) string {
	i := strings.Index(s, open)
	j := strings.Index(s, close)
	if i < 0 || j < i {
		return ""
	}
	return s[i:j]
}

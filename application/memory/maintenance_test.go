package appmemory

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repomemorymaintenance "github.com/jahrulnr/nusashell/infrastructure/repository/memorymaintenance"
	repomessagefeedback "github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// maintRooms is the rooms fake with histories: the project map plus each
// thread's messages for the pass's LoadAt.
type maintRooms struct {
	rooms
	msgs map[string][]entity.Message
}

func (r maintRooms) LoadAt(_ context.Context, convID string, _, _ int) ([]entity.Message, error) {
	return r.msgs[convID], nil
}

// maintFixture is a pass-ready app: real repositories on a scratch
// database, controllable clock, switches, and schedule.
type maintFixture struct {
	app   *App
	now   *time.Time
	on    *bool
	mode  *string
	at    *string
	fb    drepo.MessageFeedbacks
	model *fakeModel
}

func maintSetup(t *testing.T, msgs map[string][]entity.Message) *maintFixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &maintFixture{
		now: new(time.Time), on: new(bool), mode: new(string), at: new(string),
		fb:    repomessagefeedback.New(db),
		model: &fakeModel{},
	}
	*f.now = time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC) // past the 03:00 default
	*f.on, *f.mode, *f.at = true, "suggest", "03:00"
	f.app = New(Deps{
		Memories: repomemory.New(db), Proposals: repomemory.NewProposals(db),
		Projects:      testProjects{},
		Rooms:         maintRooms{rooms: rooms{"c_web": "", "c_proj": "p_1", "c_off": "off", "c_sbx": "sandboxed"}, msgs: msgs},
		Redact:        redact.String,
		Enabled:       func() bool { return *f.on },
		Consolidation: func() string { return *f.mode },
		MaintainAt:    func() string { return *f.at },
		Maintenance:   repomemorymaintenance.New(db),
		Feedbacks:     f.fb,
	})
	f.app.now = func() time.Time { return *f.now }
	return f
}

// maintThread is one owner prompt and the assistant reply the owner rated.
func maintThread(t *testing.T) []entity.Message {
	t.Helper()
	owner := msg(t, enum.RoleUser, "m_1", "Jawaban panjang tolong jangan pakai bullet list ya.")
	reply := msg(t, enum.RoleAssistant, "m_2", "Baik, saya akan jawab dengan paragraf.")
	return []entity.Message{owner, reply}
}

func (f *maintFixture) rate(t *testing.T, convID, msgID, verdict, reason string) {
	t.Helper()
	fb, err := valueobject.NewMessageFeedback(verdict, reason, *f.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.fb.Set(t.Context(), drepo.MessageFeedbackKey{ConversationID: convID, MessageID: msgID}, fb); err != nil {
		t.Fatal(err)
	}
}

func (f *maintFixture) pending(t *testing.T) int {
	t.Helper()
	rows, err := f.fb.Pending(t.Context(), 50)
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func (f *maintFixture) status(t *testing.T) MaintenanceView {
	t.Helper()
	v, err := f.app.Maintenance(t.Context(), *f.now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

const noBullets = "Jangan pakai bullet list di jawaban panjang"

func TestMaintenanceStoresSuggestionFromReason(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	f.model.reply = ops(`{"op":"add","type":"feedback","scope":"global","name":"prose-answers","description":"Owner wants prose","body":"Answer in paragraphs, not lists.","evidence":"` + noBullets + `"}`)

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	pl, err := f.app.Proposals(t.Context(), "pending", 0, 10)
	if err != nil || pl.Pending != 1 {
		t.Fatalf("proposals %+v %v", pl, err)
	}
	p := pl.Items[0]
	if p.MessageID != "m_2" || p.Evidence != noBullets || p.Type != "feedback" {
		t.Fatalf("proposal %+v", p)
	}
	if f.pending(t) != 0 {
		t.Fatal("the rating stayed pending")
	}
	v := f.status(t)
	if v.LastRunStatus != enum.MaintenanceOK || !v.LastRunAt.Equal(*f.now) || v.LastRunError != "" {
		t.Fatalf("view %+v", v)
	}
	// The model read the index, the rating, the owner's reason, and the
	// clipped context lines.
	for _, want := range []string{"<memory_index>", "[reply #m_2 dislike]", noBullets, "[context] message: Jawaban panjang", "[context] reply: Baik, saya akan"} {
		if !strings.Contains(f.model.input, want) {
			t.Fatalf("input missing %q:\n%s", want, f.model.input)
		}
	}
}

func TestMaintenanceSkipsWhenOffOrModeless(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)

	*f.on = false
	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceSkipped || f.model.calls != 0 {
		t.Fatalf("memory off: %v calls %d", v.LastRunStatus, f.model.calls)
	}
	*f.on = true

	// No generator wired: the pass records skipped, not failed.
	f2 := maintSetup(t, nil)
	f2.rate(t, "c_web", "m_2", "dislike", noBullets)
	if err := f2.app.RunMaintenance(t.Context(), *f2.now); err != nil {
		t.Fatal(err)
	}
	if v := f2.status(t); v.LastRunStatus != enum.MaintenanceSkipped {
		t.Fatalf("no model: %v", v.LastRunStatus)
	}
}

func TestMaintenanceRecordsFailureAndKeepsRows(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	f.model.err = errors.New("utility down")

	// The failure is recorded on the state row, not returned.
	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	v := f.status(t)
	if v.LastRunStatus != enum.MaintenanceFailed || !strings.Contains(v.LastRunError, "utility down") {
		t.Fatalf("view %+v", v)
	}
	if f.pending(t) != 1 {
		t.Fatal("a failed pass consumed the rating")
	}
	if v.At != "03:00" || v.NextRunAt.IsZero() {
		t.Fatalf("schedule %+v", v)
	}
}

func TestMaintenanceThreadOptOutAndGoneReply(t *testing.T) {
	msgs := map[string][]entity.Message{
		"c_off": maintThread(t),
		"c_web": maintThread(t),
	}
	f := maintSetup(t, msgs)
	f.rate(t, "c_off", "m_2", "dislike", noBullets)
	f.rate(t, "c_web", "m_gone", "like", "bagus sekali")
	f.app.UseGenerator(f.model.generate)
	f.model.reply = ops()

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if f.model.calls != 0 {
		t.Fatalf("the model was asked %d times", f.model.calls)
	}
	if f.pending(t) != 0 {
		t.Fatal("opted-out or gone rows stayed pending")
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceOK {
		t.Fatalf("view %+v", v)
	}
}

func TestMaintenanceConsolidationOffKeepsRows(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	*f.mode = "off"

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if f.model.calls != 0 || f.pending(t) != 1 {
		t.Fatalf("calls %d pending %d", f.model.calls, f.pending(t))
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceOK {
		t.Fatalf("view %+v", v)
	}
}

func TestMaintenanceRefusedEvidenceStillProcessed(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	// The quote is not the owner's reason: suggest() refuses it, the pass
	// still counts the rating as read.
	f.model.reply = ops(`{"op":"add","type":"feedback","scope":"global","name":"prose","description":"d","body":"b","evidence":"avoid lists entirely"}`)

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if pl, _ := f.app.Proposals(t.Context(), "pending", 0, 10); pl.Pending != 0 {
		t.Fatalf("a refused op was stored: %+v", pl.Items)
	}
	if f.pending(t) != 0 {
		t.Fatal("the rating stayed pending")
	}
	if v := f.status(t); v.LastRunStatus != enum.MaintenanceOK {
		t.Fatalf("view %+v", v)
	}
}

func TestMaintenanceDueOnceADay(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	f.model.reply = ops()

	due, err := f.app.MaintenanceDue(t.Context(), *f.now)
	if err != nil || !due {
		t.Fatalf("due before the pass: %v %v", due, err)
	}
	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	// The scheduler asks again a minute later: the day's attempt is on
	// record, so Due answers no — the try-lock was never the gate.
	due, err = f.app.MaintenanceDue(t.Context(), *f.now)
	if err != nil || due {
		t.Fatalf("due after the pass: %v %v", due, err)
	}
	// Tomorrow it is due again.
	tomorrow := f.now.AddDate(0, 0, 1)
	due, err = f.app.MaintenanceDue(t.Context(), tomorrow)
	if err != nil || !due {
		t.Fatalf("due tomorrow: %v %v", due, err)
	}
	// Off means never due.
	*f.at = "off"
	if due, _ = f.app.MaintenanceDue(t.Context(), tomorrow); due {
		t.Fatal("due while off")
	}
	if v := f.status(t); v.At != "off" || !v.NextRunAt.IsZero() {
		t.Fatalf("off view %+v", v)
	}
}

func TestMaintenanceRunConflict(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_web": maintThread(t)})
	f.rate(t, "c_web", "m_2", "dislike", noBullets)
	release := make(chan struct{})
	f.app.UseGenerator(func(context.Context, appconversation.TextCall) (appconversation.TextAnswer, error) {
		<-release
		return appconversation.TextAnswer{Text: ops()}, nil
	})

	if err := f.app.StartMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.app.RunMaintenance(t.Context(), *f.now); !errors.Is(err, ErrMaintenanceRunning) {
		t.Fatalf("second run: %v", err)
	}
	close(release)
	// Wait for the background pass to record its finish.
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, err := f.app.Maintenance(t.Context(), *f.now)
		if err == nil && v.LastRunStatus == enum.MaintenanceOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pass did not finish: %+v %v", v, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

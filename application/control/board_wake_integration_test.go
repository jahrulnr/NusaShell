package appcontrol

// Integration evidence for #100: a burst of real board mutations must reach a
// busy room as ONE steered event, through the real board store, the real
// coalescing timer, and the real delivery ladder in this package. Only the
// room's liveness and the queue are fakes — no model turn runs here.

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

func TestBoardBurstSteersOneEventIntoABusyRoom(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := repoupload.New(filepath.Join(dir, "uploads"))
	if err != nil {
		t.Fatal(err)
	}

	record, err := entity.NewMessage(enum.RoleAssistant, "board wake")
	if err != nil {
		t.Fatal(err)
	}
	rooms := &fakeRooms{infos: []drepo.ConversationInfo{{ID: "c_room", ProjectID: "p_1", Label: "emu", Title: "Emu room", ProviderID: "prov", ModelID: "m1"}}}
	turns := &fakeTurns{busy: map[string]bool{"c_room": true}}
	queue := &fakeQueue{}
	steers := &fakeSteers{taken: true, record: &record}

	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctl := New(ctx, rooms, turns, nil, queue, steers, nil, nil, nil, nil, nil, log, nil, nil)

	repo := repoboard.New(db)
	// Wide enough that five database writes on a slow machine stay one burst.
	const wakeDelay = 500 * time.Millisecond
	board := appboard.New(repo, rooms, files, ctl, appboard.Options{
		WakeDelay: wakeDelay,
		Log:       log,
	})
	t.Cleanup(board.Close)

	owner := valueobject.OwnerActor()
	tickets := make([]appboard.TicketView, 0, 5)
	for i := range 5 {
		v, err := board.Create(ctx, "p_1", owner, appboard.CreateInput{Title: "Watched " + string(rune('A'+i))})
		if err != nil {
			t.Fatal(err)
		}
		// The room watches the ticket: the same call board_watch makes.
		if err := board.Watch(ctx, "p_1", "c_room", v.Ref); err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, v)
	}

	// Five real mutations while the room runs one turn.
	for _, v := range tickets {
		if _, err := board.Update(ctx, "p_1", owner, v.Ref, appboard.UpdateInput{Status: new("in_progress")}); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		steers.mu.Lock()
		n := len(steers.inputs)
		steers.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the coalesced wake to be delivered; logs:\n%s", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Give the board a moment to prove it did not send a second delivery.
	time.Sleep(wakeDelay + 200*time.Millisecond)

	steers.mu.Lock()
	got := append([]valueobject.UserInput(nil), steers.inputs...)
	steers.mu.Unlock()
	queue.mu.Lock()
	enqueued := append([]string(nil), queue.enqueued...)
	queue.mu.Unlock()

	if len(got) != 1 {
		t.Fatalf("steers = %d, want one steered event for the whole burst", len(got))
	}
	if len(enqueued) != 0 {
		t.Fatalf("queue = %v, want nothing queued while the turn runs", enqueued)
	}
	if got[0].Event == nil || got[0].Event.Source != valueobject.EventSourceBoard {
		t.Fatalf("event provenance = %+v, want a board SystemEvent", got[0].Event)
	}
	for _, v := range tickets {
		if !strings.Contains(got[0].Text, v.Ref) && !strings.Contains(got[0].Text, "Watched") {
			t.Fatalf("steered text does not name %s: %q", v.Ref, got[0].Text)
		}
	}
	// The wake log line is written by the board worker after the steer
	// lands, so poll for it rather than reading the buffer once.
	var text string
	for deadline := time.Now().Add(2 * time.Second); ; {
		text = logs.String()
		if strings.Contains(text, "delivery=steer") || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(text, "delivery=steer") {
		t.Fatalf("log has no delivery=steer: %s", text)
	}
	if !strings.Contains(text, "tickets=") || !strings.Contains(text, "#5") {
		t.Fatalf("log does not name the tickets: %s", text)
	}
	t.Logf("steered event text:\n%s", got[0].Text)
	t.Logf("delivery log line: %s", lineWith(text, "wake delivered"))
}

func lineWith(text, needle string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}

// syncBuffer is a bytes.Buffer that the board worker can write while the
// test reads it: slog calls Write from the worker goroutine.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

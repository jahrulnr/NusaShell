package toolexec

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// runSession calls exec_session the way a model does.
func runSession(t *testing.T, tool dservice.Tool, convID, input string) (dservice.ToolResult, error) {
	t.Helper()
	call, err := entity.NewToolCall("call_1", "exec_session", input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithConversationID(t.Context(), convID)
	return tool.Execute(ctx, call, nil)
}

// readBook is a room's completion book in miniature, with the store's rules: a
// finish parks unless its key was read before, and a read drops the parked
// record and keeps the key, so a replayed exit is never parked again.
type readBook struct {
	mu      sync.Mutex
	pending []dservice.Completion
	read    map[string]bool
}

func newReadBook() *readBook { return &readBook{read: map[string]bool{}} }

// sink is the OnExit side: an exit the room has not read parks.
func (b *readBook) sink(_ string, c dservice.Completion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.read[c.Key()] {
		return
	}
	b.pending = append(b.pending, c)
}

// ack is the OnRead side: the named finishes are read and their records drop.
func (b *readBook) ack(_ string, list []dservice.Completion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range list {
		b.read[c.Key()] = true
		kept := b.pending[:0]
		for _, p := range b.pending {
			if p.Key() != c.Key() {
				kept = append(kept, p)
			}
		}
		b.pending = kept
	}
}

func (b *readBook) parked() []dservice.Completion {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]dservice.Completion(nil), b.pending...)
}

// waitParked waits until the book holds n parked records.
func waitParked(t *testing.T, b *readBook, n int) []dservice.Completion {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := b.parked(); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("parked records = %+v, want %d", b.parked(), n)
	return nil
}

// The tool surface is the opt-in: `wake: true` in the call is what makes the exit
// a record, and the default call makes none. An exit the call itself returned is
// read by that call, so it parks nothing.
func TestExecSessionWakeOptsTheSessionIn(t *testing.T) {
	store := NewSessionStore(nil, nil)
	book := newReadBook()
	store.OnExit(book.sink)
	store.OnRead(book.ack)
	tool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	defer store.TerminateConversation("c_tool")

	// A clean exit the call returns: the model has it, so nothing parks.
	res, err := runSession(t, tool, "c_tool", `{"command":"echo from-tool","wake":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Process exited with code 0") {
		t.Fatalf("clean exit not returned: %q", res.Text)
	}
	time.Sleep(300 * time.Millisecond)
	if got := book.parked(); len(got) != 0 {
		t.Fatalf("an exit the call already returned parked: %+v", got)
	}

	// A failing exit the call did not wait for parks for the room, as failed with its code.
	if _, err := runSession(t, tool, "c_tool", `{"command":"sleep 0.3; exit 7","wake":true,"yield_time_ms":250}`); err != nil {
		t.Fatal(err)
	}
	got := waitParked(t, book, 1)
	if got[0].Status != "failed" || !strings.Contains(got[0].Detail, "exit 7") {
		t.Fatalf("failed exit = %+v", got[0])
	}

	// The same call without `wake` reports nothing at all.
	if _, err := runSession(t, tool, "c_tool", `{"command":"sleep 0.3; echo quiet","yield_time_ms":250}`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if got := book.parked(); len(got) != 1 {
		t.Fatalf("a call without wake parked: %+v", got)
	}
}

// A session the call left running parks its exit for the room. A later
// write_stdin poll that returns the exit reads it, so the parked record clears
// and no wake repeats an exit the model already holds.
func TestWriteStdinPollReadingAnExitClearsItsRecord(t *testing.T) {
	store := NewSessionStore(nil, nil)
	book := newReadBook()
	store.OnExit(book.sink)
	store.OnRead(book.ack)
	execTool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	pollTool, err := NewWriteStdinTool(store)
	if err != nil {
		t.Fatal(err)
	}
	defer store.TerminateConversation("c_poll")

	res, err := runSession(t, execTool, "c_poll", `{"command":"sleep 0.3; echo late; exit 3","wake":true,"yield_time_ms":250}`)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`session ID (\d+)`).FindStringSubmatch(res.Text)
	if m == nil {
		t.Fatalf("no session id in %q", res.Text)
	}
	if _, err := strconv.Atoi(m[1]); err != nil {
		t.Fatal(err)
	}
	// Nothing read the exit yet, so it parks for the room.
	waitParked(t, book, 1)

	call, err := entity.NewToolCall("call_2", "write_stdin", `{"session_id":`+m[1]+`,"chars":""}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithConversationID(t.Context(), "c_poll")
	poll, err := pollTool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(poll.Text, "Process exited with code 3") {
		t.Fatalf("poll did not return the exit: %q", poll.Text)
	}
	time.Sleep(300 * time.Millisecond)
	if got := book.parked(); len(got) != 0 {
		t.Fatalf("the poll read the exit and its record stayed parked: %+v", got)
	}
}

// A start canceled before its id reached the model kills the session the call
// opened. The model never learned that id, so the kill must not park a record
// that would wake the room about a session nobody can act on.
func TestCanceledExecSessionStartReportsNothing(t *testing.T) {
	store := NewSessionStore(nil, nil)
	book := newReadBook()
	store.OnExit(book.sink)
	store.OnRead(book.ack)
	tool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(dservice.WithConversationID(t.Context(), "c_cancel"))
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)
	call, err := entity.NewToolCall("call_cancel", "exec_session", `{"command":"sleep 5","wake":true,"yield_time_ms":5000}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, call, nil); err == nil {
		t.Fatal("a canceled start returned a result")
	}
	time.Sleep(400 * time.Millisecond)
	if got := book.parked(); len(got) != 0 {
		t.Fatalf("a session the model never heard of parked a record: %+v", got)
	}
}

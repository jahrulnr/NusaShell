package wsconversation

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// hookLog is the test-side record of desktop-room hook calls.
type hookLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *hookLog) add(convID string) {
	l.mu.Lock()
	l.calls = append(l.calls, convID)
	l.mu.Unlock()
}

func (l *hookLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

func (l *hookLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.calls)
}

// runTurnCommand sends one command and drains frames to its terminal.
func runTurnCommand(t *testing.T, ws *websocket.Conn, cmd string) {
	t.Helper()
	sendCommand(t, ws, cmd)
	for f := readFrame(t, ws); ; f = readFrame(t, ws) {
		switch f.Type {
		case "turn.completed":
			return
		case "error", "turn.failed":
			t.Fatalf("turn rejected: %+v", f)
		}
	}
}

// A turn admitted on a desktop socket binds its room — minted id
// included — before the job runs; the same turn on a web socket does
// not. Edit and resume bind too.
func TestDesktopSocketBindsRoom(t *testing.T) {
	log := &hookLog{}
	// The send stub proves ordering on the first desktop turn: the hook
	// must already have recorded its room when the job starts.
	first := make(chan struct{})
	var once sync.Once
	h := newHub(t, stubSender{
		fn: func(_ context.Context, convID, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			once.Do(func() {
				if log.len() == 0 {
					t.Error("turn ran before the desktop-room hook")
				}
				close(first)
			})
			return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
		},
		efn: func(context.Context, string, string, string, string,
			valueobject.UserInput, *[]int, appjob.SendOptions, event.TurnEventHandler) error {
			return nil
		},
		rfn: func(context.Context, string, string, string,
			appjob.SendOptions, event.TurnEventHandler) error {
			return nil
		},
	})
	h.UseDesktopRoom(log.add)

	desktop := dialClient(t, h, ClientDesktop)
	web := dialClient(t, h, ClientWeb)

	// turn.send with no conversationId mints one — the hook sees the
	// minted id.
	runTurnCommand(t, desktop, `{"type":"turn.send","requestId":"s1","payload":{"content":"hi"}}`)
	<-first
	calls := log.snapshot()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "c_") {
		t.Fatalf("hook calls = %v, want one minted c_ id", calls)
	}

	// turn.edit and turn.resume name their room — the hook gets it.
	runTurnCommand(t, desktop, `{"type":"turn.edit","requestId":"e1","conversationId":"c_1","payload":{"messageId":"m_1","content":"x"}}`)
	runTurnCommand(t, desktop, `{"type":"turn.resume","requestId":"r1","conversationId":"c_1","payload":{}}`)
	calls = log.snapshot()
	if len(calls) != 3 || calls[1] != "c_1" || calls[2] != "c_1" {
		t.Fatalf("hook calls = %v, want [minted, c_1, c_1]", calls)
	}

	// A web socket's turns never reach the hook.
	runTurnCommand(t, web, `{"type":"turn.send","requestId":"w1","payload":{"content":"hi"}}`)
	if got := log.snapshot(); len(got) != 3 {
		t.Fatalf("web turn fired the hook: %v", got)
	}
}

// With no hook configured a desktop socket behaves like any other —
// turns run, nothing binds.
func TestDesktopSocketWithoutHook(t *testing.T) {
	h := newHub(t, stubSender{
		fn: func(_ context.Context, convID, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
		},
	})
	desktop := dialClient(t, h, ClientDesktop)
	runTurnCommand(t, desktop, `{"type":"turn.send","requestId":"s1","payload":{"content":"hi"}}`)
}

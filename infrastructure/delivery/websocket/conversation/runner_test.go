package wsconversation

import (
	"context"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// An externally opened turn is a normal hub turn: the web hears it
// open, the caller observes its events, it can be steered and cancelled,
// and the finished hook fires marked external.
func TestRunIsAWebVisibleTurn(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{
		fn: func(ctx context.Context, id, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
			onEvent(event.NewDeltaEvent("hi"))
			select {
			case <-release:
			case <-ctx.Done():
				return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, apperror.New(408, "turn canceled", ctx.Err())
			}
			return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, nil
		},
	})
	// The worker owns the input; the hub only forwards it. This records what
	// the forward carried, which is the whole contract a caller sees.
	var steered []string
	h.UseJobControl(nil, func(convID, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool, error) {
		steered = append(steered, in.Text)
		return &appjob.SteeringReceipt{}, true, nil
	}, nil)
	ws := dial(t, h)
	finished := make(chan bool, 2)
	h.OnFinished(func(_, _ string, _ valueobject.TurnOrigin, external bool, _ error, _ valueobject.TurnFact) {
		finished <- external
	})

	var seen []enum.TurnEventKind
	done := make(chan error, 1)
	go func() {
		_, _, err := h.Run(context.Background(), "c_ext", "", "", "hello", nil, appjob.SendOptions{}, func(ev event.TurnEvent) {
			seen = append(seen, ev.Kind())
		})
		done <- err
	}()
	// The web hears the room open.
	for f := readAnyFrame(t, ws); f.Type != "conversation.activity"; f = readAnyFrame(t, ws) {
	}
	waitUntil(t, func() bool { return h.Busy("c_ext") })
	steeredOK, steerErr := h.Steer("c_ext", valueobject.UserInput{Text: "also this"})
	if !steeredOK || steerErr != nil {
		t.Fatalf("a running external turn must take steering: %v %v", steeredOK, steerErr)
	}
	if len(steered) != 1 || steered[0] != "also this" {
		t.Fatalf("steering = %q", steered)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != enum.TurnEventDelta {
		t.Fatalf("observed = %v", seen)
	}
	if ext := <-finished; !ext {
		t.Fatal("the finished hook must mark the turn external")
	}
	steeredLate, steerErr := h.Steer("c_ext", valueobject.UserInput{Text: "late"})
	if h.Busy("c_ext") || steeredLate || steerErr != nil {
		t.Fatal("a finished turn is neither busy nor steerable")
	}

	// Cancel stops a running external turn.
	release = make(chan struct{})
	go func() {
		_, _, err := h.Run(context.Background(), "c_ext", "", "", "again", nil, appjob.SendOptions{}, nil)
		done <- err
	}()
	waitUntil(t, func() bool { return h.Busy("c_ext") })
	if !h.Cancel("c_ext") {
		t.Fatal("cancel found no turn")
	}
	if err := <-done; apperror.As(err).StatusCode() != 408 {
		t.Fatalf("cancelled run err = %v", err)
	}
}

// The origin carried in SendOptions reaches the finished hook unchanged.
// NusaBoss depends on this to recognize its event turns; losing it at the
// Hub.Run admission boundary makes delivery look like an anonymous send.
func TestRunFinishedCarriesSendOptionsOrigin(t *testing.T) {
	h := newHub(t, stubSender{
		fn: func(_ context.Context, id, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, nil
		},
	})
	calls := finishRecorder(h)
	done := make(chan error, 1)
	go func() {
		_, _, err := h.Run(context.Background(), "c_event", "", "", "report", nil,
			appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}}, nil)
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	c := oneCall(t, calls)
	if c.origin.Kind != enum.TurnOriginEvent || c.origin.Name != "disk" {
		t.Fatalf("origin = %+v, want event/disk from the Hub.Run send options", c.origin)
	}
	if !c.external {
		t.Fatal("Hub.Run turns are external to the web")
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The finished hook names the command that opened the turn — edit and
// resume listeners can tell a regenerated reply from a new answer.
func TestFinishedReportsTheTurnKind(t *testing.T) {
	h := newHub(t, stubSender{
		efn: func(context.Context, string, string, string, string, valueobject.UserInput, *[]int, appjob.SendOptions, event.TurnEventHandler) error {
			return nil
		},
	})
	ws := dial(t, h)
	kind := make(chan string, 1)
	h.OnFinished(func(_, k string, _ valueobject.TurnOrigin, _ bool, _ error, _ valueobject.TurnFact) { kind <- k })
	sendCommand(t, ws, `{"type":"turn.edit","requestId":"e","conversationId":"c_1","payload":{"messageId":"m_1","content":"redo"}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.Type == "error" || f.Type == "turn.failed" {
			t.Fatalf("turn rejected: %+v", f)
		}
	}
	if k := <-kind; k != "edit" {
		t.Fatalf("kind = %q, want edit", k)
	}
}

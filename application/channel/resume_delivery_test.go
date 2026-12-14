package appchannel

// Ticket #245 regression evidence: a web-initiated retry of a failed
// channel turn delivers the final answer to the originating chat as well
// as the web transcript. The room, the jobs, the guard, and the channel
// app are real; the chat transport and the provider are the fixture's
// fakes.

import (
	"context"
	"errors"
	"sync"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// chanMsg is the inbound shape every transport delivers: the chat ref
// names the channel and the sender identities carry the same channel.
func chanMsg(channel, chatID, id, text string) dservice.InboundMessage {
	chat, _ := valueobject.NewChatRef(channel, chatID, "")
	return dservice.InboundMessage{Chat: chat, MessageID: id, SenderName: "Ana", ChatName: "Ana",
		Text: text, Sender: []valueobject.ContactIdentity{{Channel: channel, ExternalID: "ana"}}}
}

// turnSurface is the job side's TurnSurface, reduced to what the retry
// tests need: it hands out a live handler and records every published
// fact, the way the hub's journal does for a socket-admitted turn.
type turnSurface struct {
	mu    sync.Mutex
	facts []valueobject.TurnFact
}

func (s *turnSurface) Open(string, string, valueobject.TurnOrigin) (event.TurnEventHandler, func(bool, error), string) {
	return func(event.TurnEvent) {}, func(bool, error) {}, "t_live"
}

func (s *turnSurface) PublishTurnFact(_ string, fact valueobject.TurnFact) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.facts = append(s.facts, fact)
	return true
}

func (s *turnSurface) last(t *testing.T) valueobject.TurnFact {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.facts) == 0 {
		t.Fatal("the retried turn published no fact")
	}
	return s.facts[len(s.facts)-1]
}

// retryRoom leaves a room in the state a web retry picks up: a channel
// turn answered, then a second channel turn the provider failed — its
// input is the room's last real user line and carries the chat.
func retryRoom(t *testing.T, channel string) (*guardE2E, *fakeChannel) {
	t.Helper()
	e := newGuardE2E(t, func(checkpoint, subject string) stubAnswer {
		return stubAnswer{choice: "allow", confidence: confE2E(0.9)}
	}, "first answer")
	ch := e.ch
	if channel != "telegram" {
		ch = &fakeChannel{}
		e.app.Register(&namedChannel{fakeChannel: ch, name: channel})
	}
	ctx := context.Background()
	e.app.process(ctx, chanMsg(channel, "chat-1", channel+"-1", "first"))
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: first answer" {
		t.Fatalf("first turn sent = %q, want the scripted answer", got)
	}
	e.app.process(ctx, chanMsg(channel, "chat-1", channel+"-2", "second"))
	ch.take() // the failure notice — drained, not asserted
	return e, ch
}

// scriptRetry queues the provider answers the retried turn reads. Every
// provider call — failed ones included — spends a script slot, so the
// padding covers the calls already made and the first scripted reply
// lands on the resume's first call.
func scriptRetry(e *guardE2E, replies ...string) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	for len(e.svc.steps) < e.svc.calls {
		e.svc.steps = append(e.svc.steps, "skipped")
	}
	e.svc.steps = append(e.svc.steps, replies...)
}

// finishRetry runs the retry the way its surface dispatches it — a Resume
// job carrying the asking origin — and returns the fact the job published
// for the ordered finish hook.
func finishRetry(t *testing.T, e *guardE2E, surface *turnSurface, opts appjob.SendOptions, onEvent event.TurnEventHandler) (valueobject.TurnFact, error) {
	t.Helper()
	e.runner.deps.TurnSurface = surface
	j := &appjob.Resume{Deps: e.runner.deps, Ctx: context.Background(), Opts: opts, OnEvent: onEvent}
	j.Bind(e.runner.convID, nil)
	err := j.Execute(context.Background())
	if err != nil {
		return valueobject.TurnFact{}, err
	}
	return surface.last(t), nil
}

var webRetry = valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

// The retried answer reaches the originating chat exactly once, and the
// room's transcript holds it too — on every registered channel, through
// the same mechanism.
func TestWebRetryDeliversRetriedChannelAnswer(t *testing.T) {
	for _, channel := range []string{"telegram", "whatsapp", "markup"} {
		t.Run(channel, func(t *testing.T) {
			e, ch := retryRoom(t, channel)
			scriptRetry(e, "the retried answer")
			surface := &turnSurface{}
			fact, err := finishRetry(t, e, surface,
				appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
			if err != nil {
				t.Fatal(err)
			}
			if fact.Channel == nil || fact.Channel.ReplyText != "the retried answer" || fact.Channel.Declined {
				t.Fatalf("resumed fact = %+v, want the retried answer on the channel", fact.Channel)
			}
			e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
			if got := ch.take(); len(got) != 1 || got[0] != "chat-1: the retried answer" {
				t.Fatalf("chat sent = %q, want the retried answer once", got)
			}
			// The web transcript holds the same answer.
			conv, err := e.convs.Load(context.Background(), e.runner.convID)
			if err != nil {
				t.Fatal(err)
			}
			last := conv.Last()
			if last == nil || last.Role() != enum.RoleAssistant || last.Content() != "the retried answer" {
				t.Fatalf("room tail = %+v, want the retried answer", last)
			}
		})
	}
}

// A retry whose newest input is the owner's own web line delivers nowhere
// near a channel — the fact carries none.
func TestWebRetryWithoutChannelInputDeliversNothing(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	ctx := context.Background()
	// A web send fails the same way; its input — no chat — becomes the
	// room's last real user line.
	send := &appjob.Send{Deps: e.runner.deps, Ctx: ctx, Receipt: appjob.NewPersistenceReceipt(),
		ProviderID: "gw1", ModelID: "m1", Message: "web question",
		Opts:    appjob.SendOptions{Origin: webRetry},
		OnEvent: func(event.TurnEvent) {}}
	send.Result = make(chan error, 1)
	send.Bind(e.runner.convID, nil)
	_ = send.Execute(ctx) // the provider fails — the persisted input is what matters
	scriptRetry(e, "the retried web answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	if fact.Channel != nil {
		t.Fatalf("web-input retry published a channel fact: %+v", fact.Channel)
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("chat sent = %q, want nothing", got)
	}
}

// Routing off is routing off: the fact still names the chat, but the
// room's routing snapshot says nowhere to send.
func TestWebRetryHonorsDisabledRouting(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	ctx := context.Background()
	conv, err := e.convs.Load(ctx, e.runner.convID)
	if err != nil {
		t.Fatal(err)
	}
	off := valueobject.Routing{}
	conv.SetRouting(&off)
	if err := e.convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	scriptRetry(e, "the retried answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	if fact.Channel == nil {
		t.Fatal("want the channel fact — routing decides delivery, not its presence")
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("chat sent = %q, want nothing while routing is off", got)
	}
}

// A destination whose admission no longer resolves still gets the text —
// the re-resolve scopes delivery, it does not block it.
func TestWebRetryDeliversTextWhenDestinationUnauthorized(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	e.contacts.refuse = true
	scriptRetry(e, "the retried answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: the retried answer" {
		t.Fatalf("chat sent = %q, want text-only delivery", got)
	}
}

// A chat that is gone records the delivery failure and is not retried.
func TestWebRetryRecordsDeliveryFailure(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	ch.sendErrs = []error{errors.New("connection lost")}
	scriptRetry(e, "the retried answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	// The one attempted send is all the chat saw; nothing retried it.
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: the retried answer" {
		t.Fatalf("chat sent = %q, want the single failed attempt", got)
	}
	if len(e.rooms.failures) != 1 {
		t.Fatalf("delivery failures = %+v, want one", e.rooms.failures)
	}
	f := e.rooms.failures[0]
	if f.convID != e.runner.convID || f.msgID != fact.Channel.ReplyID ||
		f.failure.Channel != "telegram" || f.failure.Chat != "chat-1" {
		t.Fatalf("delivery failure = %+v", f)
	}
}

// The same finished fact delivered twice sends once — the receipt the
// first delivery wrote is the dedupe.
func TestWebRetryDeliversOnceAcrossRepeatedFinish(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	scriptRetry(e, "the retried answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: the retried answer" {
		t.Fatalf("chat sent = %q, want exactly one delivery", got)
	}
}

// Auto-continue resumes through the same job shape — no socket, no live
// turn id — so its fact carries the channel and delivers the same way.
func TestAutoContinueDeliversChannelAnswer(t *testing.T) {
	e, ch := retryRoom(t, "telegram")
	scriptRetry(e, "the retried answer")
	surface := &turnSurface{}
	continueOrigin := valueobject.TurnOrigin{Kind: enum.TurnOriginContinue}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: continueOrigin}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.app.TurnFinished(e.runner.convID, "resume", continueOrigin, false, nil, fact)
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: the retried answer" {
		t.Fatalf("chat sent = %q", got)
	}
}

// The reply guard judges the retried answer exactly as it judges a
// channel send's: a denied reply is withheld, the model gets its one
// replacement round, and the chat gets the fixed refusal — never the
// withheld text.
func TestWebRetryReplyDenyDeliversFixedRefusal(t *testing.T) {
	e := newGuardE2E(t, func(checkpoint, subject string) stubAnswer {
		switch checkpoint {
		case "input":
			return stubAnswer{choice: "allow", confidence: confE2E(0.9)}
		case "reply":
			if subject == "first answer" {
				return stubAnswer{choice: "allow", confidence: confE2E(0.9)}
			}
			return stubAnswer{choice: "deny"}
		}
		return stubAnswer{choice: "deny"}
	}, "first answer")
	ch := e.ch
	ctx := context.Background()
	e.app.process(ctx, chanMsg("telegram", "chat-1", "tg-1", "first"))
	ch.take()
	e.app.process(ctx, chanMsg("telegram", "chat-1", "tg-2", "second"))
	ch.take()
	scriptRetry(e, "the retried answer", "replacement answer")
	surface := &turnSurface{}
	fact, err := finishRetry(t, e, surface,
		appjob.SendOptions{Origin: webRetry, LiveTurn: "t_retry"}, func(event.TurnEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	if fact.Channel == nil || !fact.Channel.Declined {
		t.Fatalf("resumed fact = %+v, want a declined reply", fact.Channel)
	}
	e.app.TurnFinished(e.runner.convID, "resume", webRetry, false, nil, fact)
	if got := ch.take(); len(got) != 1 || got[0] != "chat-1: Sorry, I can't share that." {
		t.Fatalf("chat sent = %q, want only the fixed refusal", got)
	}
	// The guard judged the retried reply and its replacement — the first
	// turn's allowed reply aside, both were denied.
	var replySubjects []string
	for _, r := range e.stub.seen() {
		if r.checkpoint == "reply" {
			replySubjects = append(replySubjects, r.subject)
		}
	}
	if len(replySubjects) != 3 || replySubjects[1] != "the retried answer" || replySubjects[2] != "replacement answer" {
		t.Fatalf("reply checkpoints = %q", replySubjects)
	}
}

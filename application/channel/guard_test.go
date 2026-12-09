package appchannel

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// guardPollChannel records which chat each poll went to.
type guardPollChannel struct {
	*fakeChannel
	mu    sync.Mutex
	polls []guardPoll
}

type guardPoll struct {
	chat     string
	question string
	options  []string
}

func (p *guardPollChannel) SendPoll(_ context.Context, chat valueobject.ChatRef, question string, options []string, maxSelectable int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.polls = append(p.polls, guardPoll{chat: chat.ChatID(), question: question, options: options})
	return fmt.Sprintf("gpoll%d", len(p.polls)), nil
}

func (p *guardPollChannel) taken() []guardPoll {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.polls
}

func linkChat(t *testing.T, repo interface {
	Save(context.Context, aggregate.ChannelLink) error
}, chatID, convID string) {
	t.Helper()
	chat, err := valueobject.NewChatRef("telegram", chatID, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := aggregate.NewChannelLink(chat, convID, "", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

// A declined reply fact reaches the chat only as the decline — never
// the reply text — through both delivery paths (the run's captured
// answer is covered by the same branch).
func TestDeclinedReplyNeverReachesChat(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	linkChat(t, repo, "42", "room1")
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := valueobject.TurnFact{Channel: &valueobject.ChannelTurnFact{
		Source:    src,
		ReplyID:   "m1",
		ReplyText: "the key is sk-test-123",
		Declined:  true,
	}}
	app.TurnFinished("room1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}, false, nil, fact)
	got := ch.take()
	if len(got) != 1 || got[0] != "42: Sorry, I can't share that." {
		t.Fatalf("sent = %q, want only the decline", got)
	}
	for _, s := range got {
		if strings.Contains(s, "sk-test-123") {
			t.Fatalf("secret reached the chat: %q", got)
		}
	}
}

// AskOwnerGuard polls the owner's DM — never the contact's chat — a
// non-owner vote is ignored, and the owner's vote answers the approval.
// The turn's own observe path never forwards a guard approval to the
// contact chat.
func TestAskOwnerGuardPollsOwnerDMOnly(t *testing.T) {
	app, ch, _, rooms, repo := setup(t)
	pc := &guardPollChannel{fakeChannel: ch}
	app.Register(pc)
	ctx := context.Background()
	linkChat(t, repo, "42", "room1")
	linkChat(t, repo, "owner", "convOwner")

	req, err := valueobject.NewApprovalRequest("apr_GUARD1", "", "Guard: Ana — input: test verdict", "secret-plan", enum.ToolActionOther, []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	})
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithGuardEscalation(valueobject.GuardEscalation{Checkpoint: enum.GuardInput, Contact: "Ana", Reason: "test verdict"})
	app.AskOwnerGuard(ctx, "room1", req)

	polls := pc.taken()
	if len(polls) != 1 {
		t.Fatalf("polls = %+v, want one to the owner DM", polls)
	}
	if polls[0].chat != "owner" {
		t.Fatalf("poll went to chat %q, want the owner's DM", polls[0].chat)
	}
	if !strings.Contains(polls[0].question, "Guard: Ana — input: test verdict") {
		t.Fatalf("poll question = %q", polls[0].question)
	}
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("contact chat received %q", got)
	}

	// A non-owner vote in the owner's DM changes nothing.
	app.vote(ctx, vote("owner", "intruder", "gpoll1", "Allow"))
	app.wg.Wait()
	if len(rooms.approved) != 0 {
		t.Fatalf("non-owner vote answered: %q", rooms.approved)
	}
	// The owner's vote answers the approval with the picked option.
	own := vote("owner", "owner", "gpoll1", "Allow")
	own.FromOwner = true
	app.vote(ctx, own)
	app.wg.Wait()
	if len(rooms.approved) != 1 || rooms.approved[0] != "apr_GUARD1=allow" {
		t.Fatalf("owner vote approved = %q", rooms.approved)
	}
	// GuardResolved drops a fresh escalation's poll.
	app.AskOwnerGuard(ctx, "room1", req)
	if len(pc.taken()) != 2 {
		t.Fatalf("second poll missing: %+v", pc.taken())
	}
	app.GuardResolved("apr_GUARD1")
	app.mu.Lock()
	left := len(app.polls)
	app.mu.Unlock()
	if left != 0 {
		t.Fatalf("polls left after GuardResolved = %d", left)
	}
}

// A guard approval event during a contact's turn is not forwarded to
// the contact's chat by observe, even with notifications on.
func TestObserveSkipsGuardApprovals(t *testing.T) {
	app, ch, runner, _, _ := setup(t)
	pc := &guardPollChannel{fakeChannel: ch}
	app.Register(pc)
	ctx := context.Background()
	req, err := valueobject.NewApprovalRequest("apr_GUARD2", "", "Guard: Ana — reply: test verdict", "the reply", enum.ToolActionOther, []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	})
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithGuardEscalation(valueobject.GuardEscalation{Checkpoint: enum.GuardReply, Contact: "Ana", Reason: "test verdict"})
	runner.events = []event.TurnEvent{event.NewApprovalEvent(req)}
	app.process(ctx, msg("42", "1", "hello"))
	if len(pc.taken()) != 0 {
		t.Fatalf("guard approval polled the contact chat: %+v", pc.taken())
	}
	for _, s := range ch.take() {
		if strings.Contains(s, "Guard:") || strings.Contains(s, "asks to run") {
			t.Fatalf("guard approval leaked to the chat: %q", s)
		}
	}
}

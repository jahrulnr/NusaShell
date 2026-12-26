package appconversation

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// senderContacts authorizes each channel sender by its external id — the
// contact store the fold gate and the channel turns of these tests share.
type senderContacts struct {
	byID map[string]aggregate.Admission
}

func (s senderContacts) AuthorizeTurn(_ context.Context, src valueobject.ChatSource) (aggregate.Admission, error) {
	if src.Actor == nil || len(src.Actor.Identities) == 0 {
		return aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "sender could not be verified", nil)
	}
	adm, ok := s.byID[src.Actor.Identities[0].ExternalID]
	if !ok {
		return aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "sender is not a contact", nil)
	}
	return adm, nil
}

func (senderContacts) ClaimTurn(context.Context, valueobject.ChatSource, aggregate.Admission) error {
	return nil
}

func (senderContacts) SpeakerBriefs(context.Context, []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	return map[string]valueobject.SpeakerNote{}, nil
}

func channelAdmission(t *testing.T, id, name string, policy valueobject.PolicyID, rules valueobject.AccessRules) aggregate.Admission {
	t.Helper()
	c, err := aggregate.NewContact(id, name, policy, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	adm := aggregate.AdmitSender("telegram", c, false, nil, enum.UnknownSenderRefuse)
	adm.Access = rules
	return adm
}

func channelSender(extID, name string) *valueobject.ChatSource {
	s := valueobject.NewChatSource("telegram", name, false, "", 0)
	s.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: extID}}}
	return &s
}

// withQueue wires the durable acceptance queue onto a stack that was built
// without one.
func withQueue(t *testing.T, app *ConversationApp) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	WithInputs(repoinputqueue.New(db))(app)
}

// chatLines answers the room's user lines that carry a chat source, in order.
func chatLines(conv *aggregate.Conversation) []aggregateLine {
	var out []aggregateLine
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Chat().Set() {
			out = append(out, aggregateLine{text: m.Content(), chat: m.Chat(), steer: m.Steer()})
		}
	}
	return out
}

type aggregateLine struct {
	text  string
	chat  valueobject.ChatSource
	steer bool
}

// A channel steer the running turn refuses is not taken, and the durable
// acceptance it wrote is withdrawn: the queue never keeps words the caller
// was told fell back (ADR-0015 §7, ADR-0006).
func TestSteerGateRefusalRecallsAcceptance(t *testing.T) {
	app, convs, tool, _ := gatedStack(t)
	withQueue(t, app)
	// The running turn is the owner's (unscoped): a trusted contact is not
	// within it, so its message cannot fold.
	trustedPolicy, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyTrusted)
	trusted := channelAdmission(t, "contact_ana", "Ana", valueobject.ContactPolicyTrusted, trustedPolicy.Rules())
	WithContacts(senderContacts{byID: map[string]aggregate.Admission{"ana": trusted}})(app)

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "start", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	<-tool.entered

	gen, err := convs.RoomGeneration(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	queue := func() (waiting, claimed int) {
		rows, err := app.deps.Inputs.Queue(t.Context(), "room", gen, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		claimedRows, err := app.deps.Inputs.Claimed(t.Context(), "room", gen)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows), len(claimedRows)
	}
	if w, c := queue(); w != 0 || c != 0 {
		t.Fatalf("before the steer: waiting=%d claimed=%d", w, c)
	}

	taken, record, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{Text: "let me in", Chat: channelSender("ana", "Ana")})
	if err != nil {
		t.Fatal(err)
	}
	if taken || record != nil {
		t.Fatalf("a refused fold = taken=%v record=%v", taken, record)
	}
	close(tool.release)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	// Nothing of the refused steer is left waiting or claimed; the words
	// were withdrawn with the fold.
	if w, c := queue(); w != 0 || c != 0 {
		t.Fatalf("after the refusal: waiting=%d claimed=%d", w, c)
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range chatLines(conv) {
		if line.text == "let me in" {
			t.Fatal("a refused steer reached the room")
		}
	}
}

// Five channel senders writing to one busy room: in queue mode every message
// becomes its own durable input and runs in order; in steer mode the turn
// folds the senders it admits and the rest queue. Either way every message
// appears exactly once and keeps its sender.
func TestConcurrentChannelInputsOnOneRoom(t *testing.T) {
	ownerPolicy, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	trustedPolicy, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyTrusted)

	t.Run("queue", func(t *testing.T) {
		app, convs, tool, _ := gatedStack(t)
		withQueue(t, app)
		byID := map[string]aggregate.Admission{}
		for i := 1; i <= 5; i++ {
			id := fmt.Sprintf("s%d", i)
			byID[id] = channelAdmission(t, "contact_"+id, fmt.Sprintf("Sender %d", i), valueobject.ContactPolicyTrusted, trustedPolicy.Rules())
		}
		WithContacts(senderContacts{byID: byID})(app)

		sent := make(chan error, 1)
		go func() {
			_, err := app.Send(t.Context(), "room", "gw1", "m1", "busy", nil, appjob.SendOptions{}, nil)
			sent <- err
		}()
		<-tool.entered

		var wg sync.WaitGroup
		var mu sync.Mutex
		ids := map[string]string{} // message text → its durable input id
		errs := make([]error, 0, 5)
		for i := 1; i <= 5; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				text := fmt.Sprintf("message %d", i)
				res, err := app.Send(t.Context(), "room", "gw1", "m1", text, nil,
					appjob.SendOptions{Chat: channelSender(fmt.Sprintf("s%d", i), fmt.Sprintf("Sender %d", i)), Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}}, nil)
				mu.Lock()
				errs = append(errs, err)
				if res.InputID != "" {
					ids[text] = res.InputID
				}
				mu.Unlock()
			}(i)
		}
		close(tool.release)
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil && apperror.As(err).StatusCode() != 408 {
				t.Fatalf("a concurrent send failed: %v", err)
			}
		}
		if len(ids) != 5 {
			t.Fatalf("durable inputs = %d, want five: %v", len(ids), ids)
		}
		// Five lines, each with its own sender, exactly once each — the queue
		// drains the five acceptances after the busy turn ends.
		conv := waitForChatLines(t, convs, "room", 5)
		lines := chatLines(conv)
		if len(lines) != 5 {
			t.Fatalf("chat lines = %d, want five channel messages", len(lines))
		}
		// Every acceptance ran: five durable inputs, all persisted.
		for text, id := range ids {
			rec, err := app.deps.Inputs.Get(t.Context(), id)
			if err != nil {
				t.Fatalf("%q acceptance: %v", text, err)
			}
			if rec.Status() != enum.InputStatusPersisted {
				t.Fatalf("%q input = %s, want persisted", text, rec.Status())
			}
		}
		seen := map[string]int{}
		for _, line := range lines {
			seen[line.text]++
		}
		for i := 1; i <= 5; i++ {
			text := fmt.Sprintf("message %d", i)
			if seen[text] != 1 {
				t.Fatalf("%q appeared %d times: %v", text, seen[text], seen)
			}
		}
		for _, line := range lines {
			if line.chat.Actor == nil || len(line.chat.Actor.Identities) == 0 {
				t.Fatalf("a line lost its sender: %+v", line)
			}
		}
		// FIFO: the room's line order follows the durable sequence order.
		type accepted struct {
			text string
			seq  int64
		}
		records := make([]accepted, 0, 5)
		for text, id := range ids {
			rec, err := app.deps.Inputs.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			records = append(records, accepted{text: text, seq: rec.Sequence()})
		}
		sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })
		for i, rec := range records {
			if lines[i].text != rec.text {
				t.Fatalf("line %d = %q, want %q (record order %v)", i, lines[i].text, rec.text, records)
			}
		}
	})

	t.Run("steer", func(t *testing.T) {
		app, convs, tool, _ := gatedStack(t)
		withQueue(t, app)
		byID := map[string]aggregate.Admission{}
		// The busy turn is the owner's: only an unrestricted sender folds.
		byID["open"] = channelAdmission(t, "contact_open", "Open", valueobject.ContactPolicyOwner, ownerPolicy.Rules())
		for i := 1; i <= 4; i++ {
			id := fmt.Sprintf("s%d", i)
			byID[id] = channelAdmission(t, "contact_"+id, fmt.Sprintf("Sender %d", i), valueobject.ContactPolicyTrusted, trustedPolicy.Rules())
		}
		WithContacts(senderContacts{byID: byID})(app)

		sent := make(chan error, 1)
		go func() {
			_, err := app.Send(t.Context(), "room", "gw1", "m1", "busy", nil, appjob.SendOptions{}, nil)
			sent <- err
		}()
		<-tool.entered

		// Five senders at once: the owner folds, the four contacts queue.
		var wg sync.WaitGroup
		var mu sync.Mutex
		var refused []string
		steered := make(chan struct{}, 5)
		for i := 1; i <= 5; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				ext, name := "open", "Open"
				if i > 1 {
					ext, name = fmt.Sprintf("s%d", i-1), fmt.Sprintf("Sender %d", i-1)
				}
				text := fmt.Sprintf("message %d", i)
				taken, _, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{Text: text, Chat: channelSender(ext, name)})
				// The attempt is done either way: a steer that lands after the
				// turn seals reads as a refusal the gate never made.
				steered <- struct{}{}
				if err != nil {
					t.Errorf("steer %d: %v", i, err)
					return
				}
				if taken {
					return
				}
				// The channel's fallback: a refused fold queues its own input.
				mu.Lock()
				refused = append(refused, text)
				mu.Unlock()
				if _, err := app.Send(t.Context(), "room", "gw1", "m1", text, nil,
					appjob.SendOptions{Chat: channelSender(ext, name), Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}}, nil); err != nil && apperror.As(err).StatusCode() != 408 {
					t.Errorf("queued fallback %d: %v", i, err)
				}
			}(i)
		}
		// Every steer attempt reaches the mailbox while the gated tool still
		// holds the turn open — no sleep races the turn's seal.
		for i := 0; i < 5; i++ {
			<-steered
		}
		close(tool.release)
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if len(refused) != 4 {
			t.Fatalf("refused folds = %v, want four", refused)
		}

		conv := waitForChatLines(t, convs, "room", 5)
		lines := chatLines(conv)
		seen := map[string]int{}
		for _, line := range lines {
			seen[line.text]++
		}
		for i := 1; i <= 5; i++ {
			text := fmt.Sprintf("message %d", i)
			if seen[text] != 1 {
				t.Fatalf("%q appeared %d times: %v", text, seen[text], seen)
			}
		}
		// Each line kept its own sender.
		for _, line := range lines {
			if line.chat.Actor == nil || len(line.chat.Actor.Identities) == 0 {
				t.Fatalf("a line lost its sender: %+v", line)
			}
			want := "open"
			if n := line.text[len("message "):]; n != "1" {
				want = fmt.Sprintf("s%s", string(n[0]-1))
			}
			if got := line.chat.Actor.Identities[0].ExternalID; got != want {
				t.Fatalf("%q came from %s, want %s", line.text, got, want)
			}
		}
		// The owner's message folded; the contacts' queued as their own turns.
		if !slices.ContainsFunc(lines, func(l aggregateLine) bool { return l.text == "message 1" && l.steer }) {
			t.Fatal("the owner's fold is not marked as a steer")
		}
		for _, line := range lines {
			if line.text != "message 1" && line.steer {
				t.Fatalf("%q folded although its sender had less access than the turn", line.text)
			}
		}
	})
}

// waitForChatLines loads the room until it holds want chat lines, bounded.
func waitForChatLines(t *testing.T, convs interface {
	Load(context.Context, string) (*aggregate.Conversation, error)
}, convID string, want int) *aggregate.Conversation {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		conv, err := convs.Load(t.Context(), convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(chatLines(conv)) >= want || time.Now().After(deadline) {
			return conv
		}
		time.Sleep(20 * time.Millisecond)
	}
}

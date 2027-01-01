package appconversation

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// storedUser finds the stored user line with the given text and reports
// whether the owner's-own-chat rule counts it.
func storedUser(t *testing.T, app *ConversationApp, convID, text string) (entity.Message, bool) {
	t.Helper()
	waitForWithin(t, 20*time.Second, "line "+text+" persisted", func() bool {
		conv, err := app.deps.Convs.Load(context.Background(), convID)
		if err != nil {
			return false
		}
		for _, m := range conv.Messages() {
			if m.Role() == enum.RoleUser && m.Content() == text {
				return true
			}
		}
		return false
	})
	conv, err := app.deps.Convs.Load(context.Background(), convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Content() == text {
			return m, m.OwnerChat()
		}
	}
	t.Fatalf("no stored user line %q in %s", text, convID)
	return entity.Message{}, false
}

func origin(kind enum.TurnOriginKind) valueobject.TurnOrigin {
	return valueobject.TurnOrigin{Kind: kind}
}

func ownerPrivateChat() *valueobject.ChatSource {
	return &valueobject.ChatSource{
		Channel: "telegram",
		Owner:   true,
		Actor: &valueobject.ChannelActor{ChatID: "owner-tg", Identities: []valueobject.ContactIdentity{
			{Channel: "telegram", ExternalID: "owner-tg"},
		}},
	}
}

func groupChat() *valueobject.ChatSource {
	return &valueobject.ChatSource{
		Channel: "telegram",
		Owner:   true,
		Sender:  "Owner Name",
		Actor: &valueobject.ChannelActor{ChatID: "group-1", Group: true, Identities: []valueobject.ContactIdentity{
			{Channel: "telegram", ExternalID: "owner-tg"},
		}},
	}
}

func contactChat() *valueobject.ChatSource {
	return &valueobject.ChatSource{
		Channel: "telegram",
		Owner:   false,
		Sender:  "Some Contact",
		Actor: &valueobject.ChannelActor{ChatID: "contact-1", Identities: []valueobject.ContactIdentity{
			{Channel: "telegram", ExternalID: "contact-1"},
		}},
	}
}

// admitEverySender wires the contact access port the channel paths need:
// every asserted sender resolves to the owner policy's unrestricted
// admission — these tests judge stored provenance, not access decisions.
func admitEverySender(t *testing.T, app *ConversationApp) {
	t.Helper()
	pol, ok := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	if !ok {
		t.Fatal("no owner access policy")
	}
	adm := channelAdmission(t, "contact_x", "Sender", valueobject.ContactPolicyOwner, pol.Rules())
	WithContacts(senderContacts{byID: map[string]aggregate.Admission{
		"owner-tg":  adm,
		"contact-1": adm,
	}})(app)
}

// A plain web send is the owner's own chat.
func TestOriginWebSendIsOwnerChat(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "c_web", "gw1", "m1", "hello from web", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := storedUser(t, app, "c_web", "hello from web"); !ok {
		t.Fatal("web send is not counted as the owner's chat")
	}
}

// A web steer folded into a running web turn keeps its own origin on the
// folded line.
func TestOriginWebSteerFoldedIsOwnerChat(t *testing.T) {
	app, convs, tool, _ := gatedStack(t)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil)
		sent <- err
	}()
	<-tool.entered
	if _, _, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{Text: "steer words", Origin: enum.TurnOriginWeb, InputID: "st-web"}); err != nil {
		t.Fatal(err)
	}
	close(tool.release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var folded *entity.Message
	for i := range conv.Messages() {
		m := conv.Messages()[i]
		if m.Content() == "steer words" {
			cp := m
			folded = &cp
		}
	}
	if folded == nil {
		t.Fatal("the steer never folded into history")
	}
	if !folded.OwnerChat() {
		t.Fatal("folded web steer lost its owner-chat provenance")
	}
}

// blockOnceSvc parks its first provider call until released; later calls
// answer at once — the deterministic window a steer rides through to the
// seal, where the rescue carries it into the next turn.
type blockOnceSvc struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (s *blockOnceSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if s.calls.Add(1) == 1 {
		close(s.entered)
		<-s.release
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// originStack wires a room on a scripted provider like gatedStack, minus
// the tool — the steer under test never folds, it rescues.
func originStack(t *testing.T, svc dservice.TextModelService) (*ConversationApp, *repoconversation.ConversationRepository) {
	t.Helper()
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		}},
		config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	// A follow-up turn may outlive the test body; its worker stops before the
	// data directory goes.
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	seed, _ := aggregate.NewConversation("room")
	seed.SetProviderID("gw1")
	seed.SetModelID("m1")
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	return app, convs
}

// A web steer that misses the fold is rescued into the next turn — and
// still counts as the owner's chat even though the turn it joined began
// as an automation's.
func TestOriginWebSteerRescuedFromAutomationTurn(t *testing.T) {
	svc := &blockOnceSvc{entered: make(chan struct{}), release: make(chan struct{})}
	app, convs := originStack(t, svc)
	sent := make(chan error, 1)
	go func() {
		dispatch := valueobject.NewAutomationDispatch("au_1", "nightly")
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "automation prompt", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginAutomation), Dispatch: &dispatch, AutomationWorkspace: t.TempDir()}, nil)
		sent <- err
	}()
	select {
	case <-svc.entered:
	case err := <-sent:
		t.Fatalf("automation turn ended before reaching its runtime: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("automation turn never reached its runtime")
	}
	if _, _, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{Text: "rescued steer", Origin: enum.TurnOriginWeb, InputID: "st-rescue"}); err != nil {
		t.Fatal(err)
	}
	close(svc.release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	// The rescue enqueues a follow-up turn; wait for its line.
	_, ok := storedUser(t, app, "room", "rescued steer")
	if !ok {
		t.Fatal("the rescued web steer is not the owner's chat")
	}
	_, ok = storedUser(t, app, "room", "automation prompt")
	if ok {
		t.Fatal("the automation turn's own line counted as owner chat")
	}
	_ = convs
}

// A web input queued durably and drained by a restarted app keeps its
// origin through the InputDoc round trip.
func TestOriginQueuedWebInputAfterRestart(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_q", "gw1", "m1", "seed room", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_q")
	if _, created, err := app.QueueInput(ctx, "c_q", "gw1", "m1", "queued web words", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, "in-q1"); err != nil || !created {
		t.Fatalf("queue: created=%v err=%v", created, err)
	}
	release()
	if err := app.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	restarted.InputSweep(ctx)
	if _, ok := storedUser(t, restarted, "c_q", "queued web words"); !ok {
		t.Fatal("the drained web input is not the owner's chat")
	}
}

// Channel owner-private sends and steers are the owner's own chat; a
// group the owner sits in and a plain contact are not.
func TestOriginChannelProvenance(t *testing.T) {
	app, _ := fixture(t, okHandler)
	admitEverySender(t, app)
	ctx := t.Context()
	send := func(convID, text string, chat *valueobject.ChatSource) {
		t.Helper()
		if _, err := app.Send(ctx, convID, "gw1", "m1", text, nil, appjob.SendOptions{
			Origin: origin(enum.TurnOriginChannel), Chat: chat,
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	send("c_priv", "private channel words", ownerPrivateChat())
	send("c_grp", "group channel words", groupChat())
	send("c_ctc", "contact channel words", contactChat())

	if _, ok := storedUser(t, app, "c_priv", "private channel words"); !ok {
		t.Fatal("owner-private channel send is not owner chat")
	}
	if _, ok := storedUser(t, app, "c_grp", "group channel words"); ok {
		t.Fatal("a group with the owner counted as owner chat")
	}
	if _, ok := storedUser(t, app, "c_ctc", "contact channel words"); ok {
		t.Fatal("a channel contact counted as owner chat")
	}
}

// A channel owner-private steer folded into a running turn keeps both
// its chat and its channel origin.
func TestOriginChannelOwnerPrivateSteer(t *testing.T) {
	app, convs, tool, _ := gatedStack(t)
	admitEverySender(t, app)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil)
		sent <- err
	}()
	<-tool.entered
	if _, _, err := app.SteerInput(t.Context(), "room", valueobject.UserInput{
		Text: "channel steer", Origin: enum.TurnOriginChannel, Chat: ownerPrivateChat(), InputID: "st-ch",
	}); err != nil {
		t.Fatal(err)
	}
	close(tool.release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn never finished")
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if m.Content() == "channel steer" {
			if !m.OwnerChat() {
				t.Fatal("channel owner-private steer is not owner chat")
			}
			if !m.Chat().OwnerPrivate() {
				t.Fatal("the folded steer lost its chat source")
			}
			return
		}
	}
	t.Fatal("the channel steer never folded into history")
}

// Automation, conversation, and board sends are never the owner's chat.
func TestOriginNonOwnerTurns(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	for _, tc := range []struct {
		convID string
		kind   enum.TurnOriginKind
		text   string
	}{
		{"c_auto", enum.TurnOriginAutomation, "automation words"},
		{"c_conv", enum.TurnOriginConversation, "conversation words"},
		{"c_board", enum.TurnOriginBoard, "board words"},
	} {
		opts := appjob.SendOptions{Origin: origin(tc.kind)}
		switch tc.kind {
		case enum.TurnOriginAutomation:
			d := valueobject.NewAutomationDispatch("au_1", "nightly")
			opts.Dispatch = &d
			opts.AutomationWorkspace = t.TempDir()
		case enum.TurnOriginBoard:
			d := valueobject.NewBoardDispatch("tk_1", "#1", "Ticket", "p1", valueobject.OwnerActor())
			opts.Dispatch = &d
		case enum.TurnOriginConversation:
			r := valueobject.NewRelay("c_from", "lion", "ask")
			opts.Relay = &r
		}
		if _, err := app.Send(ctx, tc.convID, "gw1", "m1", tc.text, nil, opts, nil); err != nil {
			t.Fatal(err)
		}
		if _, ok := storedUser(t, app, tc.convID, tc.text); ok {
			t.Fatalf("%s turn counted as owner chat", tc.kind)
		}
	}
}

// A record written before origins existed loads with "" and is never
// counted — the owner's hours need new chats to accumulate.
func TestOriginOldRecordIsNotOwnerChat(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	conv, _ := aggregate.NewConversation("old")
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "words before origins"})
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(line)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), "old", line); err != nil {
		t.Fatal(err)
	}
	loaded, err := convs.Load(t.Context(), "old")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if m.Content() == "words before origins" {
			if m.Origin() != "" {
				t.Fatalf("old record gained origin %q", m.Origin())
			}
			if m.OwnerChat() {
				t.Fatal("a pre-origin record counted as owner chat")
			}
			return
		}
	}
	t.Fatal("the stored line is missing")
}

// An edit keeps the line's origin: the rewritten web message is still
// the owner's chat.
func TestOriginEditedWebMessageStaysOwnerChat(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_edit", "gw1", "m1", "original words", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(ctx, "c_edit")
	if err != nil {
		t.Fatal(err)
	}
	var msgID string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Content() == "original words" {
			msgID = m.ID()
		}
	}
	if msgID == "" {
		t.Fatal("the sent line is missing")
	}
	if err := app.Edit(ctx, "c_edit", "gw1", "m1", msgID, valueobject.UserInput{Text: "edited words"}, nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := storedUser(t, app, "c_edit", "edited words"); !ok {
		t.Fatal("an edited web message lost its owner-chat provenance")
	}
}

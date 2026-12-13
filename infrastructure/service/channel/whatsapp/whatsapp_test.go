package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// overlappingSettings holds the first settings write until the concurrent
// writer has had its chance to read the same old document. It is the
// interleaving that used to drop one writer's field.
type overlappingSettings struct {
	inner interface {
		Get(context.Context, string) (json.RawMessage, error)
		Documents(context.Context) ([]drepo.ChannelSettingsEntry, error)
		Put(context.Context, string, json.RawMessage) error
	}
	mu           sync.Mutex
	puts         int
	firstPut     chan struct{}
	releaseFirst chan struct{}
}

func newOverlappingSettings(inner interface {
	Get(context.Context, string) (json.RawMessage, error)
	Documents(context.Context) ([]drepo.ChannelSettingsEntry, error)
	Put(context.Context, string, json.RawMessage) error
}) *overlappingSettings {
	return &overlappingSettings{inner: inner, firstPut: make(chan struct{}), releaseFirst: make(chan struct{})}
}

func (s *overlappingSettings) Get(ctx context.Context, channel string) (json.RawMessage, error) {
	return s.inner.Get(ctx, channel)
}

func (s *overlappingSettings) Documents(ctx context.Context) ([]drepo.ChannelSettingsEntry, error) {
	return s.inner.Documents(ctx)
}

func (s *overlappingSettings) Put(ctx context.Context, channel string, doc json.RawMessage) error {
	s.mu.Lock()
	s.puts++
	first := s.puts == 1
	if first {
		close(s.firstPut)
	}
	s.mu.Unlock()
	if first {
		<-s.releaseFirst
	}
	return s.inner.Put(ctx, channel, doc)
}

func TestConcurrentSettingsUpdatesKeepBothFields(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repochannel.New(db)
	gated := newOverlappingSettings(repo)
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", gated, repochatindex.New(db), FakeServer{}, nil)
	errs := make(chan error, 2)
	go func() { errs <- ch.UpdateSettings(ctx, json.RawMessage(`{"groupPolicy":"all"}`)) }()
	select {
	case <-gated.firstPut:
	case <-time.After(2 * time.Second):
		t.Fatal("the first update never reached its write")
	}
	go func() { errs <- ch.UpdateSettings(ctx, json.RawMessage(`{"queueCap":4}`)) }()
	// Give the second writer a bounded chance to reach the lost-update
	// interleaving. Correct serialization makes it wait before reading instead.
	time.Sleep(100 * time.Millisecond)
	close(gated.releaseFirst)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	got := ch.current()
	if got.GroupPolicy != "all" || got.QueueCap != 4 {
		t.Fatalf("settings after concurrent updates = %+v; want group policy all and queueCap 4", got)
	}
}

// A sender's identities are full JIDs in their own namespace: a phone
// number first, then a LID, never the LID's digits as a bare number, and
// never a group or broadcast address.
func TestIdentitiesKeepEachJIDInItsNamespace(t *testing.T) {
	ch := New("", "test", nil, nil, FakeServer{}, nil)
	lid := types.NewJID("628112222333", types.HiddenUserServer)
	pn := types.NewJID("6281234567890", types.DefaultUserServer)
	pn.Device = 12
	got := ch.identities(context.Background(), lid, pn, types.NewJID("120363", types.GroupServer), types.EmptyJID)
	want := []valueobject.ContactIdentity{{Channel: "whatsapp", ExternalID: "6281234567890@s.whatsapp.net"}, {Channel: "whatsapp", ExternalID: "628112222333@lid"}}
	if !slices.Equal(got, want) {
		t.Fatalf("identities = %+v, want %+v", got, want)
	}
}

func TestUnpairedDeviceStartsAndRefusesToSend(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), repochatindex.New(db), FakeServer{}, nil)
	if err := ch.Start(ctx, nil); err != nil {
		t.Fatal(err)
	}
	defer ch.Stop()
	if st := ch.Status(); st.State != "unpaired" || st.Account != "" || !st.Enabled {
		t.Fatalf("status = %+v", st)
	}
	if _, err := ch.QR(ctx); err == nil {
		t.Fatal("no QR before Connect")
	}
	chat, _ := valueobject.NewChatRef("whatsapp", "6281234567890@s.whatsapp.net", "")
	if _, err := ch.Send(ctx, chat, "hi"); err == nil {
		t.Fatal("sending without a connection must fail")
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"groupPolicy":"all"}`)); err != nil {
		t.Fatal(err)
	}
	raw, _ := ch.Settings(ctx)
	var got Settings
	_ = json.Unmarshal(raw, &got)
	if got.GroupPolicy != "all" {
		t.Fatalf("settings = %+v", got)
	}
	if strings.Contains(string(raw), "allowed") || strings.Contains(string(raw), "owner") {
		t.Fatalf("settings carry who may talk, which contacts own now: %s", raw)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"bogus":1}`)); err == nil {
		t.Fatal("unknown fields must be refused")
	}

	// A partial change keeps the other fields.
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"sendPacing":0,"queueCap":3,"retentionDays":30}`)); err != nil {
		t.Fatal(err)
	}
	if got = ch.current(); got.GroupPolicy != "all" || got.SendPacing != 0 || got.QueueCap != 3 || got.RetentionDays != 30 {
		t.Fatalf("after a partial change = %+v", got)
	}
	for _, bad := range []string{`{"queueCap":0}`, `{"sendPacing":61}`, `{"groupPolicy":"sometimes"}`,
		`{"allowedNumbers":["62812"]}`, `{"ownerNumber":"628112222333"}`} {
		if err := ch.UpdateSettings(ctx, json.RawMessage(bad)); err == nil {
			t.Fatalf("%s must be refused", bad)
		}
	}
	if _, err := ch.SendJSON(ctx, json.RawMessage(`{"target":"6281","type":"text","text":"hi"}`)); err == nil {
		t.Fatal("an explicit send without a connection must fail")
	}
	if _, err := ch.SendJSON(ctx, json.RawMessage(`{"target":"6281","type":"text","bogus":1}`)); err == nil {
		t.Fatal("unknown send fields must be refused")
	}
}

// The pacer keeps the least gap between two sends to one chat, runs them
// in order, and refuses past the queue cap; a stop fails what waits.
func TestPacer(t *testing.T) {
	c := New("", "test", nil, nil, FakeServer{}, nil)
	c.cfg = defaults()
	c.cfg.SendPacing, c.cfg.QueueCap = 1, 2
	ctx := t.Context()
	var order []int
	start := time.Now()
	done := make(chan error, 3)
	for i := range 2 {
		go func() {
			done <- c.paced(ctx, "a", func(context.Context) error { order = append(order, i); return nil })
		}()
		time.Sleep(20 * time.Millisecond)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < time.Second || len(order) != 2 || order[0] != 0 {
		t.Fatalf("order %v in %v", order, took)
	}
	// Another chat is not held back by this one.
	if err := c.paced(ctx, "b", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	go func() { done <- c.paced(ctx, "a", func(context.Context) error { <-block; return nil }) }()
	time.Sleep(20 * time.Millisecond)
	waiting := make(chan error, 2)
	for range 2 {
		go func() { waiting <- c.paced(ctx, "a", func(context.Context) error { return nil }) }()
	}
	time.Sleep(20 * time.Millisecond)
	if err := c.paced(ctx, "a", func(context.Context) error { return nil }); err != errQueueFull {
		t.Fatalf("over the cap err = %v", err)
	}
	c.stopPacer()
	for range 2 {
		if err := <-waiting; err != errPacerStopped {
			t.Fatalf("queued after stop err = %v", err)
		}
	}
	close(block)
	<-done
}

func TestQuoteOf(t *testing.T) {
	reply := func(quoted *waE2E.Message) *waE2E.Message {
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        new("yes"),
			ContextInfo: &waE2E.ContextInfo{QuotedMessage: quoted},
		}}
	}
	text := &waE2E.Message{Conversation: new(" shall we? ")}
	cases := []struct {
		name string
		msg  *waE2E.Message
		want string
	}{
		{"not a reply", &waE2E.Message{Conversation: new("hi")}, ""},
		{"nil", nil, ""},
		{"text", reply(text), "shall we?"},
		{"image with a caption", reply(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: new("the chart")}}), "the chart"},
		{"image without one", reply(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}), "an image"},
		{"voice note", reply(&waE2E.Message{AudioMessage: &waE2E.AudioMessage{}}), "a voice message"},
		{"view-once text", reply(&waE2E.Message{ViewOnceMessage: &waE2E.FutureProofMessage{Message: text}}), "shall we?"},
		{"ephemeral image", reply(&waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}}}), "an image"},
		{"unknown kind", reply(&waE2E.Message{}), "a message"},
		{"a voice note replying", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			ContextInfo: &waE2E.ContextInfo{QuotedMessage: text},
		}}, "shall we?"},
	}
	for _, c := range cases {
		if got := quoteOf(c.msg); got != c.want {
			t.Errorf("%s: quoteOf = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRoutesFollowsEnabledAndIngestOnly(t *testing.T) {
	for _, tc := range []struct {
		s    Settings
		want bool
	}{
		{Settings{Enabled: true}, true},
		{Settings{Enabled: true, IngestOnly: true}, false},
		{Settings{Enabled: false}, false},
		{Settings{Enabled: false, IngestOnly: true}, false},
	} {
		if got := tc.s.Routes(); got != tc.want {
			t.Errorf("%+v: Routes() = %v, want %v", tc.s, got, tc.want)
		}
	}
}

// The read-only switch lives in the settings document: an unrelated update
// keeps it, the status reports it, and a fresh channel loads it from the store.
func TestIngestOnlyRoundTrip(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repochannel.New(db)
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repo, repochatindex.New(db), FakeServer{}, nil)
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"ingestOnly":true}`)); err != nil {
		t.Fatal(err)
	}
	if !ch.current().IngestOnly {
		t.Fatal("ingestOnly was not applied")
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"queueCap":7}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := ch.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ch.current().IngestOnly || !ch.Status().IngestOnly || !strings.Contains(string(raw), `"ingestOnly":true`) {
		t.Fatalf("after an unrelated update: settings %s, status %+v", raw, ch.Status())
	}
	fresh := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repo, repochatindex.New(db), FakeServer{}, nil)
	if loaded := fresh.load(ctx, failClosed()); !loaded.IngestOnly || loaded.QueueCap != 7 {
		t.Fatalf("loaded from the store = %+v", loaded)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"ingestOnly":false}`)); err != nil {
		t.Fatal(err)
	}
	if ch.current().IngestOnly || ch.Status().IngestOnly {
		t.Fatal("ingestOnly:false did not clear the switch")
	}
}

// An ingest-only channel still keeps what it receives: the index is written
// before the gate that stops the message from becoming a turn.
func TestIngestOnlyStillIndexesTheMessage(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	index := repochatindex.New(db)
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), index, FakeServer{}, nil)
	// Enabled, so the gate alone stops the message from becoming a turn.
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"enabled":true,"ingestOnly":true}`)); err != nil {
		t.Fatal(err)
	}
	peer := types.NewJID("6281234567890", types.DefaultUserServer)
	ch.handleEvent(&events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: peer, Sender: peer},
			ID:            "m1",
		},
		Message: &waE2E.Message{Conversation: new("halo arsip")},
	})
	got, err := index.Get(ctx, "whatsapp", "6281234567890@s.whatsapp.net", "m1")
	if err != nil || got.Text != "halo arsip" {
		t.Fatalf("kept message = %+v, %v", got, err)
	}
}

type waInbox struct {
	mu     sync.Mutex
	got    []dservice.InboundMessage
	asked  []dservice.AdmitQuery
	names  []dservice.GroupName
	refuse bool
}

func (i *waInbox) Admit(_ context.Context, q dservice.AdmitQuery) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.asked = append(i.asked, q)
	return !i.refuse
}

func (i *waInbox) HandleInbound(_ context.Context, in dservice.InboundMessage) {
	i.mu.Lock()
	i.got = append(i.got, in)
	i.mu.Unlock()
}
func (i *waInbox) Mentions(context.Context, string) []dservice.ChannelMention           { return nil }
func (i *waInbox) HandleReceipt(context.Context, string, []string, valueobject.Receipt) {}
func (i *waInbox) HandleGroupNames(_ context.Context, _ string, names []dservice.GroupName) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.names = append(i.names, names...)
}
func (i *waInbox) groupNames() []dservice.GroupName {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]dservice.GroupName(nil), i.names...)
}
func (i *waInbox) messages() []dservice.InboundMessage {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]dservice.InboundMessage(nil), i.got...)
}

func setupWhatsAppGate(t *testing.T) (*Channel, *waInbox, types.JID, types.JID, types.JID) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), repochatindex.New(db), FakeServer{}, nil)
	inbox := &waInbox{}
	if err := ch.Start(ctx, inbox); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Stop(); db.Close() })
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"groupPolicy":"mention","readReceipts":false}`)); err != nil {
		t.Fatal(err)
	}
	own := types.NewJID("628111222333", types.DefaultUserServer)
	ch.client.Store.ID = &own
	group := types.NewJID("120363", types.GroupServer)
	friend := types.NewJID("6281234567890", types.DefaultUserServer)
	return ch, inbox, group, own, friend
}

func waGroupEvent(group, sender types.JID, id string, msg *waE2E.Message) *events.Message {
	return &events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: group, Sender: sender, IsGroup: true},
		ID:            id, PushName: "Ana", Timestamp: time.Now(),
	}, Message: msg}
}

func waReply(text, participant, stanza string) *waE2E.Message {
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: new(text), ContextInfo: &waE2E.ContextInfo{
		Participant: new(participant), StanzaID: new(stanza), QuotedMessage: &waE2E.Message{Conversation: new("quoted")}}}}
}

func waVote(group types.JID, pollID string) *waE2E.Message {
	chat := group.String()
	return &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{
		PollCreationMessageKey: &waCommon.MessageKey{RemoteJID: new(chat), FromMe: new(true), ID: new(pollID)},
		Vote:                   &waE2E.PollEncValue{EncPayload: []byte("bad"), EncIV: []byte("bad")},
	}}
}

func waPollMessage() *waE2E.Message {
	return &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: new("Pick one"), Options: []*waE2E.PollCreationMessage_Option{
		{OptionName: new("Yes")}, {OptionName: new("No")},
	}}}
}

// Mention-only groups are addressed by messages this device sent, not by
// everything the same account did on the owner's phone or by any poll traffic.
func TestMentionPolicyUsesMessagesThisDeviceSent(t *testing.T) {
	ctx := t.Context()
	ch, inbox, group, own, friend := setupWhatsAppGate(t)
	handle := func(id string, msg *waE2E.Message) { ch.handleMessage(waGroupEvent(group, friend, id, msg)) }
	count := func() int { return len(inbox.messages()) }

	// A reply to the same account's message does not count when that message
	// came from another device: its echo is indexed, but not as sent here.
	phone := waGroupEvent(group, own, "missing", &waE2E.Message{Conversation: new("typed on the phone")})
	phone.Info.IsFromMe = true
	ch.handleEvent(phone)
	handle("r1", waReply("yes", own.User, "missing"))
	if count() != 0 {
		t.Fatalf("reply to a message not sent here reached the room: %+v", inbox.messages())
	}

	// The same reply counts once the quoted message is one this device sent.
	body := "room answer"
	ch.indexSent(ctx, group, whatsmeow.SendResponse{ID: "own1", Sender: own, Timestamp: time.Now()}, &waE2E.Message{Conversation: new(body)}, false)
	handle("r2", waReply("yes", own.User, "own1"))
	got := inbox.messages()
	if len(got) != 1 || !got[0].Addressed || got[0].Text != "yes" {
		t.Fatalf("reply to a device-sent message = %+v", got)
	}

	// Poll votes would ask the real client to decrypt; the gate decisions below
	// do not depend on the client, so drop it rather than fabricate key material.
	ch.client = nil

	// A friend's poll creation never bypasses the mention gate.
	handle("p1", waPollMessage())
	if count() != 1 {
		t.Fatalf("poll creation reached the room: %+v", inbox.messages())
	}

	// A vote on a poll this device did not send is dropped too, even though
	// its key says the linked account created the poll (another phone did).
	handle("v1", waVote(group, "poll-not-here"))
	if count() != 1 {
		t.Fatalf("vote on another device's poll reached the room: %+v", inbox.messages())
	}

	// A vote on a poll indexed through indexSent reaches the application as
	// a poll answer; the undecryptable test payload becomes an unread vote.
	poll := waPollMessage()
	ch.indexSent(ctx, group, whatsmeow.SendResponse{ID: "poll1", Sender: own, Timestamp: time.Now()}, poll, false)
	handle("v2", waVote(group, "poll1"))
	got = inbox.messages()
	if len(got) != 2 || got[1].Vote == nil || got[1].Vote.PollID != "poll1" || !got[1].Addressed {
		t.Fatalf("vote on a device-sent poll = %+v", got)
	}

	// An added option on the same device-sent poll is addressed too.
	handle("a1", &waE2E.Message{PollAddOptionMessage: &waE2E.PollAddOptionMessage{
		PollCreationMessageKey: &waCommon.MessageKey{RemoteJID: new(group.String()), FromMe: new(true), ID: new("poll1")},
		AddOption:              &waE2E.PollCreationMessage_Option{OptionName: new("Maybe")},
	}})
	got = inbox.messages()
	if len(got) != 3 || !got[2].Addressed || !strings.Contains(got[2].Text, "Poll option added") {
		t.Fatalf("added poll option = %+v", got)
	}

	// "@<own>9" is a longer number, not a mention of the linked account.
	handle("n1", &waE2E.Message{Conversation: new("@" + own.User + "9 hello")})
	if count() != 3 {
		t.Fatalf("longer numeric mention reached the room: %+v", inbox.messages())
	}

	// Unknown slash commands still reach the application, marked unaddressed;
	// the application decides whether they are channel commands or noise.
	handle("s1", &waE2E.Message{Conversation: new("/foo")})
	got = inbox.messages()
	if len(got) != 4 || got[3].Addressed || got[3].Text != "/foo" {
		t.Fatalf("unaddressed slash command = %+v", got)
	}
}

// Contacts decide who gets through: the adapter asks with the sender's
// identities and the group chat, passes the identities on, and drops a
// refused sender before anything else.
func TestAdmissionComesFromTheHandler(t *testing.T) {
	ctx := t.Context()
	ch, inbox, group, own, friend := setupWhatsAppGate(t)
	ch.indexSent(ctx, group, whatsmeow.SendResponse{ID: "own1", Sender: own, Timestamp: time.Now()}, &waE2E.Message{Conversation: new("hi")}, false)

	inbox.mu.Lock()
	inbox.refuse = true
	inbox.mu.Unlock()
	ch.handleMessage(waGroupEvent(group, friend, "r1", waReply("yes", own.User, "own1")))
	if got := inbox.messages(); len(got) != 0 {
		t.Fatalf("a refused sender reached the room: %+v", got)
	}
	inbox.mu.Lock()
	asked := slices.Clone(inbox.asked)
	inbox.refuse = false
	inbox.mu.Unlock()
	want := []valueobject.ContactIdentity{{Channel: "whatsapp", ExternalID: friend.String()}}
	if len(asked) != 1 || !slices.Equal(asked[0].Sender, want) || asked[0].ChatID != group.String() || !asked[0].Group || asked[0].SenderName != "Ana" {
		t.Fatalf("admit query = %+v", asked)
	}

	ch.handleMessage(waGroupEvent(group, friend, "r2", waReply("yes", own.User, "own1")))
	got := inbox.messages()
	if len(got) != 1 || !slices.Equal(got[0].Sender, want) || got[0].FromOwner {
		t.Fatalf("admitted message = %+v", got)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A failed title lookup answers the fallback without caching it and
// records a miss, so one failure is not a lookup per message; a learned
// title — here a GroupInfo event — stores it, clears the miss, and reaches
// the handler. The fallback is never stored as a title.
func TestGroupNameMissAndLearn(t *testing.T) {
	ch, inbox, group, _, _ := setupWhatsAppGate(t)
	key := group.ToNonAD().String()

	fallback := ch.groupName(context.Background(), group)
	if fallback != groupFallbackName(group) {
		t.Fatalf("groupName = %q, want the fallback", fallback)
	}
	ch.mu.Lock()
	_, cached := ch.groupNames[key]
	_, missed := ch.groupMiss[key]
	ch.mu.Unlock()
	if cached {
		t.Fatal("the fallback was stored as a title")
	}
	if !missed {
		t.Fatal("a failed lookup recorded no miss")
	}
	// Inside the retry window the fallback answers again.
	if got := ch.groupName(context.Background(), group); got != fallback {
		t.Fatalf("second groupName = %q", got)
	}

	// A GroupInfo event learns the title, clears the miss, and pushes it;
	// it also invalidates the joined-groups listing.
	ch.mu.Lock()
	ch.groupsAt = time.Now()
	ch.mu.Unlock()
	ch.handleEvent(&events.GroupInfo{JID: group, Name: &types.GroupName{Name: "  Renamed Group  "}})
	ch.mu.Lock()
	got, cached := ch.groupNames[key]
	_, missed = ch.groupMiss[key]
	groupsAt := ch.groupsAt
	ch.mu.Unlock()
	if !cached || got != "Renamed Group" || missed {
		t.Fatalf("after GroupInfo: names[%q]=%q missed=%v", key, got, missed)
	}
	if !groupsAt.IsZero() {
		t.Fatal("a GroupInfo event did not invalidate the joined-groups cache")
	}
	waitFor(t, func() bool { return len(inbox.groupNames()) == 1 })
	if n := inbox.groupNames()[0]; n.ChatID != key || n.Name != "Renamed Group" {
		t.Fatalf("pushed = %+v", n)
	}
	// The cache now answers without asking WhatsApp again.
	if got := ch.groupName(context.Background(), group); got != "Renamed Group" {
		t.Fatalf("cached groupName = %q", got)
	}

	// A JoinedGroup event learns its title the same way.
	joined := types.NewJID("120364", types.GroupServer)
	ch.handleEvent(&events.JoinedGroup{GroupInfo: types.GroupInfo{
		JID:       joined,
		GroupName: types.GroupName{Name: "Fresh Group"},
	}})
	waitFor(t, func() bool { return len(inbox.groupNames()) == 2 })
	if n := inbox.groupNames()[1]; n.ChatID != joined.ToNonAD().String() || n.Name != "Fresh Group" {
		t.Fatalf("joined push = %+v", n)
	}

	// An event without a name change still invalidates the listing but
	// pushes nothing.
	ch.mu.Lock()
	ch.groupsAt = time.Now()
	ch.mu.Unlock()
	ch.handleEvent(&events.GroupInfo{JID: group, Join: []types.JID{types.NewJID("1", types.DefaultUserServer)}})
	ch.mu.Lock()
	groupsAt = ch.groupsAt
	ch.mu.Unlock()
	if !groupsAt.IsZero() {
		t.Fatal("a nameless GroupInfo did not invalidate the joined-groups cache")
	}
	if pushes := len(inbox.groupNames()); pushes != 2 {
		t.Fatalf("a nameless GroupInfo pushed a title: %d pushes", pushes)
	}
}

// GroupJSON is one GetGroupInfo call: name, topic (always present, "" when
// unset), topicSetAt only when set, participants, and owner only from
// OwnerJID — never OwnerPN — without touching the name caches.
func TestGroupJSON(t *testing.T) {
	ctx := context.Background()
	setAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	lc := &fakeLookup{loggedIn: true, groupInfo: &types.GroupInfo{
		JID:              types.NewJID("120363", types.GroupServer),
		OwnerJID:         types.NewJID("628111", types.DefaultUserServer),
		OwnerPN:          types.NewJID("628999", types.DefaultUserServer),
		GroupName:        types.GroupName{Name: "Family"},
		GroupTopic:       types.GroupTopic{Topic: "Weekly dinner", TopicSetAt: setAt},
		ParticipantCount: 12,
	}}
	c := New("", "test", nil, nil, FakeServer{}, nil)
	raw, err := groupDetail(ctx, lc, "120363@g.us")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out["jid"] != "120363@g.us" || out["name"] != "Family" || out["topic"] != "Weekly dinner" ||
		out["participants"] != float64(12) || out["owner"] != "628111@s.whatsapp.net" {
		t.Fatalf("group = %v", out)
	}
	if out["topicSetAt"] == nil || out["topicSetAt"] == "" {
		t.Fatalf("topicSetAt = %v", out["topicSetAt"])
	}
	if _, ok := out["pictureId"]; ok {
		t.Fatal("GroupInfo carries no pictureId; it must not appear")
	}
	if lc.groupCalls != 1 {
		t.Fatalf("GetGroupInfo calls = %d, want exactly 1", lc.groupCalls)
	}
	c.mu.Lock()
	names, miss := len(c.groupNames), len(c.groupMiss)
	c.mu.Unlock()
	if names != 0 || miss != 0 {
		t.Fatal("a group lookup must not learn names or record misses")
	}
}

// A group without a topic still answers topic:""; topicSetAt and owner
// are omitted when WhatsApp has none.
func TestGroupJSONMinimal(t *testing.T) {
	lc := &fakeLookup{loggedIn: true, groupInfo: &types.GroupInfo{
		GroupName:        types.GroupName{Name: "Quiet"},
		ParticipantCount: 3,
	}}
	raw, err := groupDetail(context.Background(), lc, "120364@g.us")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out["topic"] != "" {
		t.Fatalf("topic = %v, want \"\"", out["topic"])
	}
	for _, key := range []string{"topicSetAt", "owner"} {
		if _, ok := out[key]; ok {
			t.Fatalf("%s must be omitted, got %v", key, out[key])
		}
	}
}

func TestGroupJSONFailures(t *testing.T) {
	ctx := context.Background()
	lc := &fakeLookup{loggedIn: true, groupInfo: &types.GroupInfo{GroupName: types.GroupName{Name: "G"}}}
	for _, id := range []string{"", "not-a-jid", "6281@s.whatsapp.net", "120363@lid", "a@b@g.us", "@g.us", "120363@broadcast"} {
		if _, err := groupDetail(ctx, lc, id); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("%q status = %d err = %v", id, apperror.As(err).StatusCode(), err)
		}
	}
	if lc.groupCalls != 0 {
		t.Fatal("a bad JID must not reach WhatsApp")
	}
	if _, err := New("", "test", nil, nil, FakeServer{}, nil).GroupJSON(ctx, "120363@g.us"); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("no client status = %d", apperror.As(err).StatusCode())
	}
	if _, err := groupDetail(ctx, &fakeLookup{loggedIn: false}, "120363@g.us"); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("logged-out status = %d", apperror.As(err).StatusCode())
	}
	failing := &fakeLookup{loggedIn: true, groupErr: errors.New("iq refused")}
	if _, err := groupDetail(ctx, failing, "120363@g.us"); apperror.As(err).StatusCode() != 502 {
		t.Fatalf("upstream status = %d err = %v", apperror.As(err).StatusCode(), err)
	}
}

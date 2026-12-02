package whatsapp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestAllowlist(t *testing.T) {
	s := Settings{AllowedNumbers: []string{"+62 812-3456-7890", "62812 3456 7890"}, AllowedGroups: []string{"120363@g.us", "120363@G.US:3"}}
	if err := s.normalize(); err != nil {
		t.Fatal(err)
	}
	if len(s.AllowedNumbers) != 1 || s.AllowedNumbers[0] != "6281234567890" {
		t.Fatalf("numbers = %q", s.AllowedNumbers)
	}
	if len(s.AllowedGroups) != 1 || s.AllowedGroups[0] != "120363@g.us" {
		t.Fatalf("groups = %q", s.AllowedGroups)
	}
	if !s.allows([]string{"6281234567890@s.whatsapp.net"}, []string{"6281234567890@s.whatsapp.net"}) {
		t.Fatal("an allowed number must pass")
	}
	if !s.allows([]string{"999@s.whatsapp.net"}, []string{"120363@g.us"}) {
		t.Fatal("any member of an allowed group must pass")
	}
	if s.allows([]string{"999@s.whatsapp.net"}, []string{"999@s.whatsapp.net"}) {
		t.Fatal("an unknown sender must not pass")
	}
	if (Settings{}).allows([]string{"1"}, []string{"1"}) {
		t.Fatal("an empty allowlist must allow nobody")
	}
	for _, bad := range []Settings{{AllowedNumbers: []string{"abc"}}, {AllowedGroups: []string{"12345"}}} {
		if bad.normalize() == nil {
			t.Fatalf("%+v must be refused", bad)
		}
	}
	bad := defaults()
	bad.AllowedNumbers = []string{"*", "62812"}
	_ = bad.normalize()
	if bad.validate() == nil {
		t.Fatal("* combined with numbers must be refused")
	}
}

func TestOwnerNumberIsRecognizedAndAllowed(t *testing.T) {
	s := Settings{OwnerNumber: "+62 811-2222-333"}
	if err := s.normalize(); err != nil {
		t.Fatal(err)
	}
	// The owner is known by any alias of the sender: a device JID, the
	// plain JID, or the bare user part.
	for _, alias := range []string{"628112222333:12@s.whatsapp.net", "628112222333@s.whatsapp.net", "628112222333"} {
		if !s.owns([]string{"1234@lid", alias}) {
			t.Fatalf("%q was not recognized as the owner", alias)
		}
	}
	if s.owns([]string{"6281234567890@s.whatsapp.net"}) || (Settings{}).owns([]string{""}) {
		t.Fatal("another sender, or no owner number, must not be the owner")
	}
	if s.owns([]string{"628112222333@lid"}) || s.owns([]string{"628112222333:4@lid"}) {
		t.Fatal("raw LID digits are opaque identifiers, not the owner's phone number")
	}
	// The allowlist is empty, yet the owner gets through — nobody else does.
	if !s.allows([]string{"628112222333@s.whatsapp.net"}, []string{"628112222333@s.whatsapp.net"}) {
		t.Fatal("the owner must always be allowed")
	}
	if s.allows([]string{"6281234567890@s.whatsapp.net"}, []string{"6281234567890@s.whatsapp.net"}) {
		t.Fatal("an owner number must not open the allowlist to others")
	}
}

// overlappingSettings holds the first settings write until the concurrent
// writer has had its chance to read the same old document. It is the
// interleaving that used to drop one owner's field.
type overlappingSettings struct {
	inner interface {
		Get(context.Context, string) (json.RawMessage, error)
		Put(context.Context, string, json.RawMessage) error
	}
	mu           sync.Mutex
	puts         int
	firstPut     chan struct{}
	releaseFirst chan struct{}
}

func newOverlappingSettings(inner interface {
	Get(context.Context, string) (json.RawMessage, error)
	Put(context.Context, string, json.RawMessage) error
}) *overlappingSettings {
	return &overlappingSettings{inner: inner, firstPut: make(chan struct{}), releaseFirst: make(chan struct{})}
}

func (s *overlappingSettings) Get(ctx context.Context, channel string) (json.RawMessage, error) {
	return s.inner.Get(ctx, channel)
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
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", gated, repochatindex.New(db), nil)
	errs := make(chan error, 2)
	go func() { errs <- ch.UpdateSettings(ctx, json.RawMessage(`{"ownerNumber":"+62 811-2222-333"}`)) }()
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
	if got.OwnerNumber != "628112222333" || got.QueueCap != 4 {
		t.Fatalf("settings after concurrent updates = %+v; want owner 628112222333 and queueCap 4", got)
	}
}

func TestAliasesKeepLIDDigitsInTheirOwnNamespace(t *testing.T) {
	ch := New("", "test", nil, nil, nil)
	lid := types.NewJID("628112222333", types.HiddenUserServer)
	got := ch.aliases(context.Background(), lid)
	if !slices.Contains(got, lid.ToNonAD().String()) {
		t.Fatalf("aliases = %q, want the full LID", got)
	}
	if slices.Contains(got, lid.User) {
		t.Fatalf("aliases = %q emitted raw LID digits as a bare phone-number-shaped user", got)
	}
	pn := types.NewJID("628112222333", types.DefaultUserServer)
	got = ch.aliases(context.Background(), pn)
	if !slices.Contains(got, pn.User) {
		t.Fatalf("PN aliases = %q, want the bare phone-number user", got)
	}
}

func TestOwnerNumberValidationRequiresInternationalDigits(t *testing.T) {
	for _, good := range []string{"628112222333", "+62 811-2222-333", "+1 555 0100"} {
		s := Settings{OwnerNumber: good}
		if err := s.normalize(); err != nil {
			t.Fatalf("%q must be accepted: %v", good, err)
		}
	}
	for _, bad := range []string{"08112222333", "0628112222333", "1234567", "1234567890123456", "me", "*", "+62 abc"} {
		s := Settings{OwnerNumber: bad}
		err := s.normalize()
		if err == nil {
			t.Fatalf("%q must be refused", bad)
		}
		if !strings.Contains(err.Error(), "8-15 digits") || !strings.Contains(err.Error(), "country code") {
			t.Fatalf("%q error must name the expected shape, got %v", bad, err)
		}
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
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), repochatindex.New(db), nil)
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
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"allowedNumbers":["+62 812 3456 7890"],"groupPolicy":"all"}`)); err != nil {
		t.Fatal(err)
	}
	raw, _ := ch.Settings(ctx)
	var got Settings
	_ = json.Unmarshal(raw, &got)
	if got.GroupPolicy != "all" || len(got.AllowedNumbers) != 1 || got.AllowedNumbers[0] != "6281234567890" {
		t.Fatalf("settings = %+v", got)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"bogus":1}`)); err == nil {
		t.Fatal("unknown fields must be refused")
	}

	// Add and remove compare canonical forms; the pacing fields are kept.
	err = ch.UpdateSettings(ctx, json.RawMessage(`{"addNumbers":["+1 555 0100"],"removeNumbers":["62-812-3456-7890"],
		"addGroups":["120363@G.US"],"sendPacing":0,"queueCap":3,"retentionDays":30}`))
	if err != nil {
		t.Fatal(err)
	}
	if got = ch.current(); len(got.AllowedNumbers) != 1 || got.AllowedNumbers[0] != "15550100" || len(got.AllowedGroups) != 1 ||
		got.SendPacing != 0 || got.QueueCap != 3 || got.RetentionDays != 30 {
		t.Fatalf("after add/remove = %+v", got)
	}
	// The owner's number is stored canonical, kept by an unrelated change,
	// and cleared by "".
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"ownerNumber":"+62 811-2222-333"}`)); err != nil {
		t.Fatal(err)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"queueCap":4}`)); err != nil {
		t.Fatal(err)
	}
	if got = ch.current(); got.OwnerNumber != "628112222333" {
		t.Fatalf("owner = %q, want 628112222333", got.OwnerNumber)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"ownerNumber":""}`)); err != nil {
		t.Fatal(err)
	}
	if got = ch.current(); got.OwnerNumber != "" {
		t.Fatalf("owner after clear = %q", got.OwnerNumber)
	}
	for _, bad := range []string{`{"addNumbers":["abc"]}`, `{"addGroups":["12345"]}`, `{"queueCap":0}`, `{"sendPacing":61}`,
		`{"groupPolicy":"sometimes"}`, `{"addNumbers":["*"]}`, `{"ownerNumber":"me"}`, `{"ownerNumber":"*"}`} {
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
	c := New("", "test", nil, nil, nil)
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
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repo, repochatindex.New(db), nil)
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
	fresh := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repo, repochatindex.New(db), nil)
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
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), index, nil)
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

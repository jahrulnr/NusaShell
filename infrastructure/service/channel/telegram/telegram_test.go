package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// botAPI is a scripted Bot API: getUpdates hands out queued updates once.
type botAPI struct {
	mu      sync.Mutex
	queue   []tgUpdate
	sent    []map[string]any
	actions int
	files   map[string][]byte // file_id → bytes, served by getFile and /file/
	calls   []apiCall         // every call but polling, typing and sendMessage
	refuse  *apiError         // when set, sendMessage answers this Bot API error
	uaAPI   string            // User-Agent seen on a /bot<token>/<method> call
	uaFile  string            // User-Agent seen on a /file/bot download
}

// apiCall is one recorded Bot API call; a multipart upload records its
// form fields and the uploaded file's name and bytes.
type apiCall struct {
	method string
	params map[string]any
	file   string
	data   string
}

func (b *botAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if i := strings.Index(r.URL.Path, "/file/bot"); i >= 0 {
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		b.mu.Lock()
		data, ok := b.files[id]
		b.uaFile = r.Header.Get("User-Agent")
		b.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
		return
	}
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	params := map[string]any{}
	call := apiCall{method: method, params: params}
	b.mu.Lock()
	b.uaAPI = r.Header.Get("User-Agent")
	b.mu.Unlock()
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		_ = r.ParseMultipartForm(1 << 20)
		for k, v := range r.MultipartForm.Value {
			params[k] = v[0]
		}
		for _, fh := range r.MultipartForm.File {
			f, _ := fh[0].Open()
			raw, _ := io.ReadAll(f)
			call.file, call.data = fh[0].Filename, string(raw)
		}
	} else {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &params)
	}
	reply := func(v any) {
		raw, _ := json.Marshal(v)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": json.RawMessage(raw)})
	}
	switch method {
	case "getMe":
		reply(tgUser{ID: 999, IsBot: true, Username: "nusa_bot"})
	case "getUpdates":
		b.mu.Lock()
		q := b.queue
		b.queue = nil
		b.mu.Unlock()
		if len(q) == 0 {
			select {
			case <-r.Context().Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
		reply(q)
	case "sendMessage":
		b.mu.Lock()
		ref := b.refuse
		if ref == nil {
			b.sent = append(b.sent, params)
		}
		b.mu.Unlock()
		if ref != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": ref.code, "description": ref.desc})
			return
		}
		reply(tgMessage{MessageID: 1})
	case "sendChatAction":
		b.mu.Lock()
		b.actions++
		b.mu.Unlock()
		reply(true)
	case "getFile":
		id, _ := params["file_id"].(string)
		b.mu.Lock()
		data, ok := b.files[id]
		b.mu.Unlock()
		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "file not found"})
			return
		}
		reply(tgFile{FileID: id, FileSize: int64(len(data)), FilePath: "docs/" + id})
	default:
		b.mu.Lock()
		b.calls = append(b.calls, call)
		b.mu.Unlock()
		if strings.HasPrefix(method, "send") {
			reply(tgMessage{MessageID: 1})
			return
		}
		reply(true)
	}
}

func (b *botAPI) take(method string) []apiCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out, rest []apiCall
	for _, c := range b.calls {
		if c.method == method {
			out = append(out, c)
		} else {
			rest = append(rest, c)
		}
	}
	b.calls = rest
	return out
}

type inbox struct {
	mu       sync.Mutex
	got      []dservice.InboundMessage
	mentions []dservice.ChannelMention
	queries  []string
	asked    []dservice.AdmitQuery
	names    []dservice.GroupName
}

// refusedSender is the one user the test contacts turn away.
const refusedSender = "7"

func (i *inbox) Admit(_ context.Context, q dservice.AdmitQuery) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.asked = append(i.asked, q)
	return len(q.Sender) == 0 || q.Sender[0].ExternalID != refusedSender
}

func (i *inbox) admitQueries() []dservice.AdmitQuery {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]dservice.AdmitQuery(nil), i.asked...)
}

func (i *inbox) HandleInbound(_ context.Context, in dservice.InboundMessage) {
	i.mu.Lock()
	i.got = append(i.got, in)
	i.mu.Unlock()
}

func (i *inbox) Mentions(_ context.Context, query string) []dservice.ChannelMention {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.queries = append(i.queries, query)
	return i.mentions
}

func (i *inbox) HandleReceipt(context.Context, string, []string, valueobject.Receipt) {}

func (i *inbox) HandleGroupNames(_ context.Context, _ string, names []dservice.GroupName) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.names = append(i.names, names...)
}

func (i *inbox) groupNames() []dservice.GroupName {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]dservice.GroupName(nil), i.names...)
}

func (i *inbox) messages() []dservice.InboundMessage {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]dservice.InboundMessage(nil), i.got...)
}

func tgUpd(id int64, chat tgChat, from int64, text string) tgUpdate {
	return tgUpdate{UpdateID: id, Message: &tgMessage{MessageID: id, Chat: chat, From: &tgUser{ID: from, FirstName: "Ana"}, Date: time.Now().Unix(), Text: text}}
}

// overlappingSettings holds the first settings write until the concurrent
// writer has had its chance to read the same old document.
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
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := repochannel.New(db)
	gated := newOverlappingSettings(repo)
	ch := New(gated, secrets, "", nil)
	errs := make(chan error, 2)
	go func() { errs <- ch.UpdateSettings(ctx, json.RawMessage(`{"enabled":false}`)) }()
	select {
	case <-gated.firstPut:
	case <-time.After(2 * time.Second):
		t.Fatal("the first update never reached its write")
	}
	go func() { errs <- ch.UpdateSettings(ctx, json.RawMessage(`{"groupPolicy":"all"}`)) }()
	time.Sleep(100 * time.Millisecond)
	close(gated.releaseFirst)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := ch.Settings(ctx)
	if !strings.Contains(string(raw), `"enabled":false`) || !strings.Contains(string(raw), `"groupPolicy":"all"`) {
		t.Fatalf("settings after concurrent updates = %s; want enabled false and groupPolicy all", raw)
	}
}

func TestTelegramGatesAndReplies(t *testing.T) {
	ctx := t.Context()
	api := &botAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, _ := reposecret.New(":memory:")
	defer secrets.Close()
	ch := New(repochannel.New(db), secrets, srv.URL, nil)
	in := &inbox{}
	if err := ch.Start(ctx, in); err != nil {
		t.Fatal(err)
	}
	if st := ch.Status(); st.State != "unconfigured" {
		t.Fatalf("state without a token = %q", st.State)
	}
	if err := ch.UpdateSettings(ctx, json.RawMessage(`{"token":"not-a-token"}`)); err == nil {
		t.Fatal("a malformed token must be refused")
	}
	doc := `{"token":"123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ","groupPolicy":"mention"}`
	if err := ch.UpdateSettings(ctx, json.RawMessage(doc)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return ch.Status().State == "connected" })
	raw, _ := ch.Settings(ctx)
	if strings.Contains(string(raw), "ABCDEFGHIJ") || !strings.Contains(string(raw), `"tokenSet":true`) {
		t.Fatalf("settings leak or miss the token state: %s", raw)
	}

	private := tgChat{ID: 42, Type: "private"}
	group := tgChat{ID: -100, Type: "supergroup", Title: "Team"}
	reply := tgUpd(12, group, 55, "sure")
	reply.Message.ReplyToMessage = &tgMessage{From: &tgUser{ID: 999, IsBot: true}, Text: "the bot asked"}
	api.mu.Lock()
	api.queue = []tgUpdate{
		tgUpd(1, private, 42, "hello"),
		tgUpd(2, tgChat{ID: 7, Type: "private"}, 7, "let me in"), // refused by contacts
		tgUpd(3, group, 42, "chatter without a mention"),
		tgUpd(4, group, 55, "@nusa_bot summarize this"), // a member contacts admit
		tgUpd(10, group, 55, "/stop@OtherBot"),
		tgUpd(11, group, 55, "/stop@NUSA_BOT"),
		reply,
	}
	api.mu.Unlock()
	waitFor(t, func() bool { return len(in.messages()) == 4 })
	got := in.messages()
	if got[0].Text != "hello" || got[0].Chat.ChatID() != "42" || got[0].Group || !got[0].Addressed || got[0].MessageID != "42:1" {
		t.Fatalf("private = %+v", got[0])
	}
	if got[1].Text != "summarize this" || !got[1].Group || !got[1].Addressed || got[1].ChatName != "Team" {
		t.Fatalf("group = %+v", got[1])
	}
	if got[2].Text != "/stop" || !got[2].Addressed {
		t.Fatalf("command for this bot = %+v", got[2])
	}
	if got[3].Text != "sure" || !got[3].Addressed {
		t.Fatalf("reply to bot = %+v", got[3])
	}
	// Contacts were asked for each sender the gates let through, with the
	// sender's identity and the chat; the adapter never marks an owner.
	var refused *dservice.AdmitQuery
	for _, q := range in.admitQueries() {
		if q.Sender[0].ExternalID == refusedSender {
			refused = &q
		}
	}
	if refused == nil || refused.ChatID != "7" || refused.Group || refused.Sender[0].Channel != "telegram" {
		t.Fatalf("admit queries = %+v", in.admitQueries())
	}
	for _, m := range got {
		if m.FromOwner || len(m.Sender) != 1 || m.Sender[0].ExternalID != m.SenderID {
			t.Fatalf("message identity = %+v", m)
		}
	}

	chat, _ := valueobject.NewChatRef("telegram", "42", "")
	stop := ch.Typing(ctx, chat)
	waitFor(t, func() bool { api.mu.Lock(); defer api.mu.Unlock(); return api.actions > 0 })
	stop()
	if ids, err := ch.Send(ctx, chat, "**Done** with `a < b`"); err != nil || len(ids) != 1 {
		t.Fatalf("send = %q, %v", ids, err)
	}
	api.mu.Lock()
	sent := api.sent[len(api.sent)-1]
	api.mu.Unlock()
	if sent["text"] != "<b>Done</b> with <code>a &lt; b</code>" || sent["parse_mode"] != "HTML" {
		t.Fatalf("sent = %v", sent)
	}
	// Who may talk is the contacts': the old allowlist fields are refused.
	for _, bad := range []string{`{"groupPolicy":"never"}`, `{"allowedUserIds":["43"]}`, `{"ownerUserId":"99"}`} {
		if err := ch.UpdateSettings(ctx, json.RawMessage(bad)); err == nil {
			t.Fatalf("%s must be refused", bad)
		}
	}
	if err := ch.Logout(ctx); err != nil || ch.Status().State != "unconfigured" {
		t.Fatalf("logout: %v, state %q", err, ch.Status().State)
	}
}

// A group's title reaches the contacts before the command, policy, and age
// gates: a group whose messages are never answered — here groupPolicy
// disabled — still gets named, once per change.
func TestGroupTitlePushesBeforeTheGates(t *testing.T) {
	ctx := t.Context()
	api := &botAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, _ := reposecret.New(":memory:")
	defer secrets.Close()
	ch := New(repochannel.New(db), secrets, srv.URL, nil)
	in := &inbox{}
	if err := ch.Start(ctx, in); err != nil {
		t.Fatal(err)
	}
	doc := `{"token":"123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ","groupPolicy":"disabled"}`
	if err := ch.UpdateSettings(ctx, json.RawMessage(doc)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return ch.Status().State == "connected" })
	group := tgChat{ID: -100, Type: "supergroup", Title: "Team"}
	renamed := group
	renamed.Title = "Team Two"
	api.mu.Lock()
	api.queue = []tgUpdate{
		tgUpd(1, group, 55, "hello"),
		tgUpd(2, group, 55, "again, same title"),
		tgUpd(3, renamed, 55, "the group was renamed"),
		tgUpd(4, tgChat{ID: 42, Type: "private"}, 42, "a direct chat has no title"),
	}
	api.mu.Unlock()
	waitFor(t, func() bool { return len(in.groupNames()) == 2 && len(in.messages()) == 1 })
	// Only the private message reached the room: the disabled group policy
	// still drops every group message.
	if got := in.messages(); len(got) != 1 || got[0].Group {
		t.Fatalf("a disabled group reached the room: %+v", got)
	}
	// One push per title change: "Team" then "Team Two" — order between the
	// two async pushes is not guaranteed, so compare as a set.
	got := in.groupNames()
	titles := map[string]bool{}
	for _, n := range got {
		if n.ChatID != "-100" {
			t.Fatalf("pushed %+v for a non-group chat", n)
		}
		titles[n.Name] = true
	}
	if len(got) != 2 || !titles["Team"] || !titles["Team Two"] {
		t.Fatalf("pushed titles = %+v, want Team and Team Two once each", got)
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

func TestSplitTextKeepsLines(t *testing.T) {
	text := strings.TrimSpace(strings.Repeat("line of text\n", 50))
	parts := splitText(text, 100)
	for _, p := range parts {
		if utf16Units(p) > 100 {
			t.Fatalf("part too long: %d", utf16Units(p))
		}
	}
	if strings.Join(parts, "\n") != text {
		t.Fatal("split lost text")
	}
}

func TestQuoteOf(t *testing.T) {
	cases := []struct {
		name string
		m    *tgMessage
		want string
	}{
		{"no reply", nil, ""},
		{"text", &tgMessage{Text: " shall we? "}, "shall we?"},
		{"caption", &tgMessage{Caption: "the chart", Photo: []tgPhotoSize{{}}}, "the chart"},
		{"photo", &tgMessage{Photo: []tgPhotoSize{{}}}, "an image"},
		{"voice", &tgMessage{Voice: &tgMedia{}}, "a voice message"},
		{"animation", &tgMessage{Animation: &tgMedia{}}, "a video"},
		{"sticker", &tgMessage{Sticker: &tgMedia{}}, "a sticker"},
		{"something else", &tgMessage{}, "a message"},
	}
	for _, c := range cases {
		if got := quoteOf(c.m); got != c.want {
			t.Errorf("%s: quoteOf = %q, want %q", c.name, got, c.want)
		}
	}
}

// An album is one logical message: a captionless first item must wait for the
// captioned sibling before the mention gate decides, and an unaddressed album
// is dropped after aggregation rather than piecemeal.
func TestMentionPolicyAlbumsCarryTheAddressedDecision(t *testing.T) {
	ctx := t.Context()
	api := &botAPI{files: map[string][]byte{
		"p1": []byte("one"), "p2": []byte("two"), "p3": []byte("three"), "p4": []byte("four"),
	}}
	srv := httptest.NewServer(api)
	defer srv.Close()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, _ := reposecret.New(":memory:")
	defer secrets.Close()
	ch := New(repochannel.New(db), secrets, srv.URL, nil)
	in := &inbox{}
	if err := ch.Start(ctx, in); err != nil {
		t.Fatal(err)
	}
	doc := `{"token":"123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ","groupPolicy":"mention"}`
	if err := ch.UpdateSettings(ctx, json.RawMessage(doc)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return ch.Status().State == "connected" })
	group := tgChat{ID: -100, Type: "supergroup", Title: "Team"}
	photo := func(id int64, groupID, fileID, caption string) tgUpdate {
		u := tgUpd(id, group, 55, "")
		u.Message.MediaGroupID = groupID
		u.Message.Caption = caption
		u.Message.Photo = []tgPhotoSize{{FileID: fileID, Width: 1, Height: 1}}
		return u
	}
	api.mu.Lock()
	api.queue = []tgUpdate{
		photo(1, "album-a", "p1", ""),
		photo(2, "album-a", "p2", "@nusa_bot look"),
	}
	api.mu.Unlock()
	waitFor(t, func() bool { return len(in.messages()) == 1 })
	got := in.messages()
	if !got[0].Addressed || got[0].Text != "look" || len(got[0].Files) != 2 {
		t.Fatalf("addressed album = %+v", got[0])
	}

	api.mu.Lock()
	api.queue = []tgUpdate{
		photo(3, "album-b", "p3", ""),
		photo(4, "album-b", "p4", "look"),
	}
	api.mu.Unlock()
	time.Sleep(albumDebounce + 200*time.Millisecond)
	if got := in.messages(); len(got) != 1 {
		t.Fatalf("unaddressed album reached the room: %+v", got)
	}
}

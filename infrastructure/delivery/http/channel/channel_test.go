package channel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type testChannel struct {
	name        string
	file        dservice.ChannelFile
	err         error
	settingsDoc []byte
	updatedRaw  []byte
}

func (c *testChannel) Name() string                                         { return c.name }
func (c *testChannel) Start(context.Context, dservice.InboundHandler) error { return nil }
func (c *testChannel) Stop() error                                          { return nil }
func (c *testChannel) Status() dservice.ChannelStatus                       { return dservice.ChannelStatus{Name: c.name} }
func (c *testChannel) Send(context.Context, valueobject.ChatRef, string) ([]string, error) {
	return nil, nil
}
func (c *testChannel) Typing(context.Context, valueobject.ChatRef) func() { return func() {} }
func (c *testChannel) Connect(context.Context) error                      { return nil }
func (c *testChannel) Disconnect() error                                  { return nil }
func (c *testChannel) Logout(context.Context) error                       { return nil }
func (c *testChannel) QR(context.Context) ([]byte, error)                 { return nil, errors.New("no qr") }
func (c *testChannel) Settings(context.Context) (json.RawMessage, error)  { return c.settingsDoc, nil }
func (c *testChannel) UpdateSettings(_ context.Context, raw json.RawMessage) error {
	c.updatedRaw = raw
	c.settingsDoc = raw
	return nil
}

type testMediaChannel struct {
	testChannel
	file dservice.ChannelFile
	err  error
	chat string
	id   string
}

func (c *testMediaChannel) MediaFile(_ context.Context, chat, id string) (dservice.ChannelFile, error) {
	c.chat, c.id = chat, id
	return c.file, c.err
}

// testPictureChannel offers the PictureSource capability and records the
// lookup it was asked for.
type testPictureChannel struct {
	testChannel
	file dservice.ChannelFile
	err  error
	chat string
	full bool
}

func (c *testPictureChannel) PictureFile(_ context.Context, chat string, full bool) (dservice.ChannelFile, error) {
	c.chat, c.full = chat, full
	return c.file, c.err
}

// testGroupChannel offers the group-detail capability and records the id.
type testGroupChannel struct {
	testChannel
	out json.RawMessage
	err error
	id  string
}

func (c *testGroupChannel) GroupJSON(_ context.Context, id string) (json.RawMessage, error) {
	c.id = id
	return c.out, c.err
}

// testPairChannel offers the phone-pairing capability and records calls.
type testPairChannel struct {
	testChannel
	pairPhone    string
	pairErr      error
	cancelErr    error
	cancelCalled bool
}

func (c *testPairChannel) PairPhone(_ context.Context, phone string) error {
	c.pairPhone = phone
	return c.pairErr
}

func (c *testPairChannel) CancelPhonePairing(context.Context) error {
	c.cancelCalled = true
	return c.cancelErr
}

type testService struct{ ch dservice.Channel }

func (s testService) Statuses() []dservice.ChannelStatus                           { return nil }
func (s testService) Channel(string) (dservice.Channel, bool)                      { return s.ch, s.ch != nil }
func (s testService) Links(context.Context, string) ([]appchannel.LinkView, error) { return nil, nil }
func (s testService) ChatsPage(context.Context, appchannel.ChatsQuery) (appchannel.ChatPage, error) {
	return appchannel.ChatPage{}, nil
}
func (s testService) Unlink(context.Context, string, string) error { return nil }
func (s testService) Search(context.Context, drepo.ChatSearch) (drepo.ChatSearchPage, error) {
	return drepo.ChatSearchPage{}, nil
}
func (s testService) MediaFile(context.Context, string, string, string) (dservice.ChannelFile, error) {
	return dservice.ChannelFile{}, nil
}
func (s testService) Logout(context.Context, string) error { return nil }
func (s testService) UpdateSettings(context.Context, string, []byte) error {
	return nil
}

func testRouter(ch dservice.Channel) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), testService{ch: ch})
	return r
}

// recordingService records the unlink calls the logout and settings
// endpoints make on the use case, instead of on the channel itself.
type recordingService struct {
	testService
	logouts  []string
	settings []string
	raws     [][]byte
	err      error
}

// Channel answers by name, unlike the embedded fake's any-name answer, so
// the 404 for an unknown channel is the endpoint's own.
func (s *recordingService) Channel(name string) (dservice.Channel, bool) {
	if s.ch != nil && s.ch.Name() == name {
		return s.ch, true
	}
	return nil, false
}

func (s *recordingService) Logout(_ context.Context, name string) error {
	s.logouts = append(s.logouts, name)
	return s.err
}

func (s *recordingService) UpdateSettings(_ context.Context, name string, raw []byte) error {
	s.settings = append(s.settings, name)
	s.raws = append(s.raws, raw)
	return s.err
}

func testGet(r *gin.Engine, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

// mediaApp is the real channel use case over the given channels: the
// endpoints whose rules the use case owns — the media capability check and
// the archive search — are tested through it, not a stub of it.
func mediaApp(t *testing.T, channels ...dservice.Channel) *appchannel.App {
	t.Helper()
	app := appchannel.New(nil, nil, nil, nil, nil, nil, nil, nil)
	for _, ch := range channels {
		app.Register(ch)
	}
	return app
}

func appRouter(app *appchannel.App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), app)
	return r
}

func TestMediaEndpointHeadersAndBody(t *testing.T) {
	body := []byte("archived media")
	ch := &testMediaChannel{testChannel: testChannel{name: "whatsapp"},
		file: dservice.ChannelFile{Name: "photo.jpg", MediaType: "image/jpeg", Data: body}}
	rec := testGet(appRouter(mediaApp(t, ch)), "/api/channels/whatsapp/media?chat=6281%40s.whatsapp.net&id=M1")
	if rec.Code != 200 || rec.Body.String() != string(body) {
		t.Fatalf("status/body = %d %q", rec.Code, rec.Body.String())
	}
	if ch.chat != "6281@s.whatsapp.net" || ch.id != "M1" {
		t.Fatalf("lookup = %q %q", ch.chat, ch.id)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename=photo.jpg` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	want := fmt.Sprintf("%x", sha256.Sum256(body))
	if got := rec.Header().Get("X-Content-Sha256"); got != want {
		t.Fatalf("sha header = %q want %q", got, want)
	}
}

func TestMediaEndpointErrors(t *testing.T) {
	// A channel without the media capability gets the use case's 404 text.
	r := appRouter(mediaApp(t, &testChannel{name: "telegram"}))
	rec := testGet(r, "/api/channels/telegram/media?chat=1&id=M1")
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "this channel has no media download") {
		t.Fatalf("capability status/body = %d %s", rec.Code, rec.Body.String())
	}
	// chat and id are the endpoint's own required arguments.
	for _, path := range []string{"/api/channels/telegram/media?id=M1", "/api/channels/telegram/media?chat=x"} {
		if rec := testGet(r, path); rec.Code != 400 || !strings.Contains(rec.Body.String(), "chat and id are required") {
			t.Fatalf("%s status/body = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// An unknown channel is the use case's not-found.
	if rec := testGet(r, "/api/channels/signal/media?chat=1&id=M1"); rec.Code != 404 {
		t.Fatalf("unknown channel status = %d", rec.Code)
	}
	// A channel failure keeps its own status through RespondError.
	ch := &testMediaChannel{testChannel: testChannel{name: "whatsapp"},
		err: apperror.New(410, "the media has expired on WhatsApp's servers", errors.New("gone"))}
	if rec := testGet(appRouter(mediaApp(t, ch)), "/api/channels/whatsapp/media?chat=6281%40s.whatsapp.net&id=M1"); rec.Code != 410 {
		t.Fatalf("error status = %d body %s", rec.Code, rec.Body.String())
	}
}

// fakeChatIndex answers the messages endpoint's search with a fixed page
// and records the filter it was asked with.
type fakeChatIndex struct {
	page   drepo.ChatSearchPage
	filter drepo.ChatSearch
}

func (f *fakeChatIndex) Save(context.Context, drepo.ChatMessage) error { return nil }

func (f *fakeChatIndex) Get(context.Context, string, string, string) (drepo.ChatMessage, error) {
	return drepo.ChatMessage{}, nil
}

func (f *fakeChatIndex) Revoke(context.Context, string, string, string) error { return nil }

func (f *fakeChatIndex) UpdateText(context.Context, string, string, string, string) error {
	return nil
}

func (f *fakeChatIndex) MarkReceipt(context.Context, string, string, []string, valueobject.Receipt) error {
	return nil
}

func (f *fakeChatIndex) Purge(context.Context, string, time.Time) (int64, error) { return 0, nil }

func (f *fakeChatIndex) DropChats(context.Context, string, []string) (int64, int64, error) {
	return 0, 0, nil
}

func (f *fakeChatIndex) Search(_ context.Context, filter drepo.ChatSearch) (drepo.ChatSearchPage, error) {
	f.filter = filter
	return f.page, nil
}

func (f *fakeChatIndex) Chats(context.Context, string, int) ([]drepo.ChatSummary, error) {
	return nil, nil
}

func (f *fakeChatIndex) Coverage(context.Context, string) ([]drepo.ChatStats, error) {
	return nil, nil
}

// The messages endpoint parses kind into the search filter and renders
// each message's media; a bogus kind is a 400 before the search runs.
func TestMessagesEndpointKindAndMedia(t *testing.T) {
	index := &fakeChatIndex{page: drepo.ChatSearchPage{Messages: []drepo.ChatMessage{{
		Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "m1", Text: "[Image]",
		At:    time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC),
		Media: []drepo.ChatMedia{{ID: "m1", Kind: valueobject.ChatMediaImage, MediaType: "image/jpeg"}},
	}, {
		Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "m2", Text: "halo",
		At: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
	}}}}
	app := mediaApp(t, &testChannel{name: "whatsapp"})
	app.UseChatIndex(index)
	r := appRouter(app)

	rec := testGet(r, "/api/channels/whatsapp/messages?kind=bogus")
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_argument") ||
		!strings.Contains(rec.Body.String(), "kind must be one of image, video, audio, document") {
		t.Fatalf("bogus kind = %d %s", rec.Code, rec.Body.String())
	}

	rec = testGet(r, "/api/channels/whatsapp/messages?kind=image")
	if rec.Code != 200 {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	if index.filter.Kind != valueobject.ChatMediaImage {
		t.Fatalf("filter kind = %q", index.filter.Kind)
	}
	var body struct {
		Data []chatMessageDTO `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 2 {
		t.Fatalf("data = %s", rec.Body.String())
	}
	media := body.Data[0].Media
	if len(media) != 1 || media[0].MediaID != "m1" || media[0].Kind != "image" || media[0].MediaType != "image/jpeg" || media[0].Quoted {
		t.Fatalf("media = %+v", media)
	}
	if len(body.Data[1].Media) != 0 {
		t.Fatalf("a text message carries media: %s", rec.Body.String())
	}
	// media is omitted when empty: exactly one message names it.
	if n := strings.Count(rec.Body.String(), `"media":`); n != 1 {
		t.Fatalf("media keys = %d in %s", n, rec.Body.String())
	}
}

func TestPictureEndpointHeadersAndBody(t *testing.T) {
	body := []byte("avatar bytes")
	ch := &testPictureChannel{testChannel: testChannel{name: "whatsapp"},
		file: dservice.ChannelFile{Name: "avatar-6281.jpg", MediaType: "image/jpeg", Data: body}}
	r := testRouter(ch)
	rec := testGet(r, "/api/channels/whatsapp/picture?chat=6281%40s.whatsapp.net")
	if rec.Code != 200 || rec.Body.String() != string(body) {
		t.Fatalf("status/body = %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename=avatar-6281.jpg` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	want := fmt.Sprintf("%x", sha256.Sum256(body))
	if got := rec.Header().Get("X-Content-Sha256"); got != want {
		t.Fatalf("sha header = %q want %q", got, want)
	}
	if ch.chat != "6281@s.whatsapp.net" || ch.full {
		t.Fatalf("lookup = chat %q full %v", ch.chat, ch.full)
	}
	// full=1 and full=true both ask for the full image; anything else is preview.
	for _, q := range []string{"full=1", "full=true"} {
		ch.full = false
		if rec := testGet(r, "/api/channels/whatsapp/picture?chat=g%40g.us&"+q); rec.Code != 200 || !ch.full {
			t.Fatalf("%s: status %d full %v", q, rec.Code, ch.full)
		}
	}
	ch.full = true
	if rec := testGet(r, "/api/channels/whatsapp/picture?chat=g%40g.us&full=0"); rec.Code != 200 || ch.full {
		t.Fatalf("full=0 must stay preview: %d %v", rec.Code, ch.full)
	}
}

func TestPictureEndpointErrors(t *testing.T) {
	r := testRouter(&testPictureChannel{testChannel: testChannel{name: "whatsapp"}})
	if rec := testGet(r, "/api/channels/whatsapp/picture"); rec.Code != 400 {
		t.Fatalf("missing chat status = %d", rec.Code)
	}
	for _, tc := range []struct {
		status int
		want   int
	}{
		{400, 400}, {403, 403}, {404, 404}, {413, 413}, {502, 502}, {503, 503},
	} {
		ch := &testPictureChannel{testChannel: testChannel{name: "whatsapp"},
			err: apperror.New(tc.status, "the picture answer", errors.New("cause"))}
		rec := testGet(testRouter(ch), "/api/channels/whatsapp/picture?chat=6281%40s.whatsapp.net")
		if rec.Code != tc.want {
			t.Fatalf("service %d -> http %d, want %d", tc.status, rec.Code, tc.want)
		}
	}
	// The privacy-hidden answer keeps its own 403 instead of folding into 502.
	hidden := &testPictureChannel{testChannel: testChannel{name: "whatsapp"},
		err: apperror.New(403, "the profile picture is hidden by privacy settings", nil)}
	rec := testGet(testRouter(hidden), "/api/channels/whatsapp/picture?chat=6281%40s.whatsapp.net")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "hidden by privacy") {
		t.Fatalf("hidden status/body = %d %s", rec.Code, rec.Body.String())
	}
	plain := &testChannel{name: "telegram"}
	if rec := testGet(testRouter(plain), "/api/channels/telegram/picture?chat=1"); rec.Code != 404 {
		t.Fatalf("capability status = %d", rec.Code)
	}
}

func TestGroupEndpoint(t *testing.T) {
	out := json.RawMessage(`{"jid":"120363@g.us","name":"Family","topic":"","participants":3}`)
	ch := &testGroupChannel{testChannel: testChannel{name: "whatsapp"}, out: out}
	r := testRouter(ch)
	rec := testGet(r, "/api/channels/whatsapp/group?id=120363%40g.us")
	if rec.Code != 200 || rec.Body.String() != string(out) {
		t.Fatalf("status/body = %d %q", rec.Code, rec.Body.String())
	}
	if ch.id != "120363@g.us" {
		t.Fatalf("id = %q", ch.id)
	}
	if rec := testGet(r, "/api/channels/whatsapp/group"); rec.Code != 400 {
		t.Fatalf("missing id status = %d", rec.Code)
	}
	plain := &testChannel{name: "telegram"}
	if rec := testGet(testRouter(plain), "/api/channels/telegram/group?id=1"); rec.Code != 404 {
		t.Fatalf("capability status = %d", rec.Code)
	}
	for _, tc := range []struct {
		status int
		want   int
	}{
		{400, 400}, {502, 502}, {503, 503},
	} {
		bad := &testGroupChannel{testChannel: testChannel{name: "whatsapp"},
			err: apperror.New(tc.status, "the group answer", errors.New("cause"))}
		if rec := testGet(testRouter(bad), "/api/channels/whatsapp/group?id=120363%40g.us"); rec.Code != tc.want {
			t.Fatalf("service %d -> http %d, want %d", tc.status, rec.Code, tc.want)
		}
	}
}

func testPost(r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

func testDelete(r *gin.Engine, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("DELETE", path, nil))
	return rec
}

func TestPairPhoneEndpoint(t *testing.T) {
	ch := &testPairChannel{testChannel: testChannel{name: "whatsapp"}}
	r := testRouter(ch)

	rec := testPost(r, "/api/channels/whatsapp/pair-phone", `{"phone":"+62 812-3456-7890"}`)
	if rec.Code != 200 {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	if ch.pairPhone != "+62 812-3456-7890" {
		t.Fatalf("adapter got phone %q", ch.pairPhone)
	}
	for _, body := range []string{`{}`, `{"phone":""}`, `{"phone":"  "}`, `{"phone":1}`, `{"phone":"+62","extra":1}`, `not json`} {
		if rec := testPost(r, "/api/channels/whatsapp/pair-phone", body); rec.Code != 400 {
			t.Fatalf("body %s status = %d", body, rec.Code)
		}
	}
	// The adapter's refusal maps through the error contract.
	ch.pairErr = apperror.New(409, "a WhatsApp phone pairing attempt is already active", nil)
	if rec := testPost(r, "/api/channels/whatsapp/pair-phone", `{"phone":"+62812"}`); rec.Code != 409 {
		t.Fatalf("conflict status = %d", rec.Code)
	}
}

func TestPairPhoneCapabilityAndCancel(t *testing.T) {
	plain := &testChannel{name: "telegram"}
	r := testRouter(plain)
	if rec := testPost(r, "/api/channels/telegram/pair-phone", `{"phone":"+62812"}`); rec.Code != 404 {
		t.Fatalf("unsupported POST status = %d", rec.Code)
	}
	if rec := testDelete(r, "/api/channels/telegram/pair-phone"); rec.Code != 404 {
		t.Fatalf("unsupported DELETE status = %d", rec.Code)
	}

	ch := &testPairChannel{testChannel: testChannel{name: "whatsapp"}}
	r = testRouter(ch)
	if rec := testDelete(r, "/api/channels/whatsapp/pair-phone"); rec.Code != 200 || !ch.cancelCalled {
		t.Fatalf("cancel status = %d called=%v", rec.Code, ch.cancelCalled)
	}
	ch.cancelErr = apperror.New(404, "no phone pairing attempt is active", nil)
	if rec := testDelete(r, "/api/channels/whatsapp/pair-phone"); rec.Code != 404 {
		t.Fatalf("empty cancel status = %d", rec.Code)
	}
}

// Logout goes through the use case (which forgets the channel's
// unconfigured traces after unlinking), not straight to the channel; the
// 404 for an unknown channel and the 400 for a refused unlink stay.
func TestLogoutEndpointGoesThroughTheService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	svc := &recordingService{testService: testService{ch: &testChannel{name: "whatsapp"}}}
	Register(r.Group("/api"), svc)

	rec := testPost(r, "/api/channels/whatsapp/logout", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	if len(svc.logouts) != 1 || svc.logouts[0] != "whatsapp" {
		t.Fatalf("service logouts = %q, want [whatsapp]", svc.logouts)
	}
	if rec := testPost(r, "/api/channels/signal/logout", ""); rec.Code != 404 {
		t.Fatalf("unknown channel status = %d", rec.Code)
	}
	if len(svc.logouts) != 1 {
		t.Fatalf("an unknown channel reached the service: %q", svc.logouts)
	}
	svc.err = errors.New("the device will not unlink")
	if rec := testPost(r, "/api/channels/whatsapp/logout", ""); rec.Code != 400 {
		t.Fatalf("refused logout status = %d body %s", rec.Code, rec.Body.String())
	}
}

// A settings write goes through the use case too — Telegram's token removal
// is an unlink there — and the answer stays the channel's stored document.
func TestUpdateSettingsEndpointGoesThroughTheService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ch := &testChannel{name: "telegram", settingsDoc: []byte(`{"tokenSet":true}`)}
	svc := &recordingService{testService: testService{ch: ch}}
	Register(r.Group("/api"), svc)

	put := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	rec := put("/api/channels/telegram/settings", `{"token":""}`)
	if rec.Code != 200 {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	if len(svc.settings) != 1 || svc.settings[0] != "telegram" || string(svc.raws[0]) != `{"token":""}` {
		t.Fatalf("service settings = %q %q", svc.settings, svc.raws)
	}
	if ch.updatedRaw != nil {
		t.Fatalf("the endpoint wrote to the channel itself: %s", ch.updatedRaw)
	}
	if rec := put("/api/channels/telegram/settings", `not json`); rec.Code != 400 {
		t.Fatalf("invalid body status = %d", rec.Code)
	}
	if len(svc.settings) != 1 {
		t.Fatalf("an invalid body reached the service: %q", svc.settings)
	}
}

// fakeChannelLinks is the links port the /api/chats cases page through —
// the real use case filters and slices, so the cases exercise the whole
// read, not a stub of it.
type fakeChannelLinks struct{ list []aggregate.ChannelLink }

func (f *fakeChannelLinks) Find(context.Context, valueobject.ChatRef) (*aggregate.ChannelLink, error) {
	return nil, errors.New("not found")
}
func (f *fakeChannelLinks) Save(context.Context, aggregate.ChannelLink) error { return nil }
func (f *fakeChannelLinks) List(context.Context) ([]aggregate.ChannelLink, error) {
	return f.list, nil
}
func (f *fakeChannelLinks) ListByConversation(context.Context, string) ([]aggregate.ChannelLink, error) {
	return nil, nil
}
func (f *fakeChannelLinks) Delete(context.Context, valueobject.ChatRef) error  { return nil }
func (f *fakeChannelLinks) DeleteByConversation(context.Context, string) error { return nil }

// chatsService answers /api/chats through the real use case over the fake
// links port.
type chatsService struct {
	testService
	app *appchannel.App
}

func (s chatsService) ChatsPage(ctx context.Context, q appchannel.ChatsQuery) (appchannel.ChatPage, error) {
	return s.app.ChatsPage(ctx, q)
}

func chatsRouter(links []aggregate.ChannelLink) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := appchannel.New(&fakeChannelLinks{list: links}, nil, nil, nil, nil, nil, nil, nil)
	Register(r.Group("/api"), chatsService{app: app})
	return r
}

// seedChatLinks builds n telegram links — display "Chat %05d", chat id
// "tg-%05d" — in repository order.
func seedChatLinks(n int) []aggregate.ChannelLink {
	out := make([]aggregate.ChannelLink, 0, n)
	for i := 1; i <= n; i++ {
		chat, err := valueobject.NewChatRef("telegram", fmt.Sprintf("tg-%05d", i), "")
		if err != nil {
			panic(err)
		}
		l, err := aggregate.NewChannelLink(chat, "c_room", fmt.Sprintf("Chat %05d", i), false, time.Now())
		if err != nil {
			panic(err)
		}
		out = append(out, l)
	}
	return out
}

type chatsTestPage struct {
	Data []appchannel.LinkView `json:"data"`
	Page struct {
		Offset  int  `json:"offset"`
		Limit   int  `json:"limit"`
		Total   int  `json:"total"`
		HasMore bool `json:"hasMore"`
	} `json:"page"`
}

func getChats(t *testing.T, r *gin.Engine, query string) (int, chatsTestPage, string) {
	t.Helper()
	rec := testGet(r, "/api/chats"+query)
	var page chatsTestPage
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v body %s", err, rec.Body.String())
		}
	}
	return rec.Code, page, rec.Body.String()
}

func TestChatsEndpoint(t *testing.T) {
	r := chatsRouter(seedChatLinks(5000))

	// G1: no params — first page of the whole list, repository order.
	t.Run("G1 first page", func(t *testing.T) {
		code, page, _ := getChats(t, r, "")
		if code != 200 {
			t.Fatalf("status = %d", code)
		}
		if page.Page.Offset != 0 || page.Page.Limit != 30 || page.Page.Total != 5000 || !page.Page.HasMore {
			t.Fatalf("page = %+v", page.Page)
		}
		if len(page.Data) != 30 {
			t.Fatalf("rows = %d, want 30", len(page.Data))
		}
		if page.Data[0].ChatID != "tg-00001" || page.Data[29].ChatID != "tg-00030" {
			t.Fatalf("order = %q … %q", page.Data[0].ChatID, page.Data[29].ChatID)
		}
	})

	// G2: bad paging params are each a 400 invalid_argument.
	t.Run("G2 bad params", func(t *testing.T) {
		for _, q := range []string{"?limit=101", "?limit=0", "?offset=-1", "?limit=abc"} {
			code, _, body := getChats(t, r, q)
			if code != 400 || !strings.Contains(body, "invalid_argument") {
				t.Fatalf("%s: status %d body %s", q, code, body)
			}
		}
	})

	// G3: every word must match; one word finds the chat by id.
	t.Run("G3 query words", func(t *testing.T) {
		for _, q := range []string{"?q=" + url.QueryEscape("chat 00042"), "?q=00042"} {
			code, page, _ := getChats(t, r, q)
			if code != 200 || page.Page.Total != 1 || len(page.Data) != 1 || page.Data[0].ChatID != "tg-00042" {
				t.Fatalf("%s: status %d total %d data %+v", q, code, page.Page.Total, page.Data)
			}
		}
	})

	// G4: the match is case-insensitive — TELEGRAM matches every telegram link.
	t.Run("G4 case-insensitive", func(t *testing.T) {
		code, page, _ := getChats(t, r, "?q=TELEGRAM")
		if code != 200 || page.Page.Total != 5000 || len(page.Data) != 30 {
			t.Fatalf("status %d total %d rows %d", code, page.Page.Total, len(page.Data))
		}
	})

	// G5: ?key= answers the one chat; an unknown key is 200 with data [].
	t.Run("G5 key lookup", func(t *testing.T) {
		key := url.QueryEscape("telegram:tg-00007:")
		code, page, _ := getChats(t, r, "?key="+key)
		if code != 200 || page.Page.Total != 1 || len(page.Data) != 1 || page.Data[0].ChatID != "tg-00007" {
			t.Fatalf("hit: status %d total %d data %+v", code, page.Page.Total, page.Data)
		}
		if page.Page.Offset != 0 || page.Page.Limit != 1 || page.Page.HasMore {
			t.Fatalf("hit page = %+v", page.Page)
		}
		code, page, body := getChats(t, r, "?key="+url.QueryEscape("telegram:nope:"))
		if code != 200 || page.Page.Total != 0 || len(page.Data) != 0 || page.Page.HasMore {
			t.Fatalf("miss: status %d page %+v", code, page.Page)
		}
		if !strings.Contains(body, `"data":[]`) {
			t.Fatalf("miss data is not an empty array: %s", body)
		}
	})

	// G6: key does not combine with q, offset, or limit.
	t.Run("G6 key conflicts", func(t *testing.T) {
		key := url.QueryEscape("telegram:tg-00007:")
		for _, q := range []string{"&q=x", "&offset=0", "&limit=5"} {
			code, _, body := getChats(t, r, "?key="+key+q)
			if code != 400 || !strings.Contains(body, "key answers one chat; q, offset and limit do not apply") {
				t.Fatalf("key%s: status %d body %s", q, code, body)
			}
		}
	})

	// G7: the last page clamps to the remaining rows.
	t.Run("G7 last page", func(t *testing.T) {
		code, page, _ := getChats(t, r, "?offset=4990&limit=100")
		if code != 200 || page.Page.Total != 5000 || page.Page.HasMore {
			t.Fatalf("status %d page %+v", code, page.Page)
		}
		if len(page.Data) != 10 || page.Data[0].ChatID != "tg-04991" || page.Data[9].ChatID != "tg-05000" {
			t.Fatalf("rows = %d first %q last %q", len(page.Data), page.Data[0].ChatID, page.Data[len(page.Data)-1].ChatID)
		}
	})

	// G8: a query matching nothing is an empty page, not an error.
	t.Run("G8 no match", func(t *testing.T) {
		code, page, body := getChats(t, r, "?q=no-such-chat-word")
		if code != 200 || page.Page.Total != 0 || len(page.Data) != 0 || page.Page.HasMore {
			t.Fatalf("status %d page %+v", code, page.Page)
		}
		if !strings.Contains(body, `"data":[]`) {
			t.Fatalf("data is not an empty array: %s", body)
		}
	})
}

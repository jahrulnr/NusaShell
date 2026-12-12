package channel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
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

type testMediaChannel struct{ testChannel }

func (c *testMediaChannel) MediaFile(context.Context, string, string) (dservice.ChannelFile, error) {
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
func (s testService) Chats(context.Context) ([]appchannel.LinkView, error)         { return nil, nil }
func (s testService) Unlink(context.Context, string, string) error                 { return nil }
func (s testService) Search(context.Context, drepo.ChatSearch) (drepo.ChatSearchPage, error) {
	return drepo.ChatSearchPage{}, nil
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

func TestMediaEndpointHeadersAndBody(t *testing.T) {
	body := []byte("archived media")
	ch := &testMediaChannel{testChannel: testChannel{name: "whatsapp", file: dservice.ChannelFile{Name: "photo.jpg", MediaType: "image/jpeg", Data: body}}}
	rec := testGet(testRouter(ch), "/api/channels/whatsapp/media?chat=6281%40s.whatsapp.net&id=M1")
	if rec.Code != 200 || rec.Body.String() != string(body) {
		t.Fatalf("status/body = %d %q", rec.Code, rec.Body.String())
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
	ch := &testMediaChannel{testChannel: testChannel{name: "whatsapp", err: apperror.New(410, "the media has expired on WhatsApp's servers", errors.New("gone"))}}
	r := testRouter(ch)
	if rec := testGet(r, "/api/channels/whatsapp/media?chat=6281%40s.whatsapp.net&id=M1"); rec.Code != 410 {
		t.Fatalf("error status = %d body %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/api/channels/whatsapp/media?id=M1", "/api/channels/whatsapp/media?chat=x"} {
		if rec := testGet(r, path); rec.Code != 400 {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
	}
	plain := &testChannel{name: "telegram"}
	if rec := testGet(testRouter(plain), "/api/channels/telegram/media?chat=1&id=M1"); rec.Code != 404 {
		t.Fatalf("capability status = %d", rec.Code)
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

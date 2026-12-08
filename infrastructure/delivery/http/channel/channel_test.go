package channel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type testChannel struct {
	name string
	file dservice.ChannelFile
	err  error
}

func (c *testChannel) Name() string                                         { return c.name }
func (c *testChannel) Start(context.Context, dservice.InboundHandler) error { return nil }
func (c *testChannel) Stop() error                                          { return nil }
func (c *testChannel) Status() dservice.ChannelStatus                       { return dservice.ChannelStatus{Name: c.name} }
func (c *testChannel) Send(context.Context, valueobject.ChatRef, string) ([]string, error) {
	return nil, nil
}
func (c *testChannel) Typing(context.Context, valueobject.ChatRef) func()    { return func() {} }
func (c *testChannel) Connect(context.Context) error                         { return nil }
func (c *testChannel) Disconnect() error                                     { return nil }
func (c *testChannel) Logout(context.Context) error                          { return nil }
func (c *testChannel) QR(context.Context) ([]byte, error)                    { return nil, errors.New("no qr") }
func (c *testChannel) Settings(context.Context) (json.RawMessage, error)     { return nil, nil }
func (c *testChannel) UpdateSettings(context.Context, json.RawMessage) error { return nil }

type testMediaChannel struct{ testChannel }

func (c *testMediaChannel) MediaFile(context.Context, string, string) (dservice.ChannelFile, error) {
	return c.file, c.err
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

func testRouter(ch dservice.Channel) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), testService{ch: ch})
	return r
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

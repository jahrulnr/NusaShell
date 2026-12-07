package websocket

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	gorilla "github.com/gorilla/websocket"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type browserWatchStub struct {
	frames chan dservice.BrowserFrame
	drive  appbrowser.ViewerDrive
}

func (s browserWatchStub) Watch(context.Context, string) (<-chan dservice.BrowserFrame, appbrowser.ViewerDrive, error) {
	return s.frames, s.drive, nil
}

// Stop is the one input that cannot stand in line: a navigation already
// occupying the serialized worker is exactly what the owner is stopping.
func TestBrowserStopBypassesQueuedNavigation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	navStarted := make(chan struct{})
	releaseNav := make(chan struct{})
	stopCalled := make(chan struct{})
	var navOnce, stopOnce sync.Once
	drive := func(ctx context.Context, viewer string, in appbrowser.Input) (bool, error) {
		switch in.Type {
		case "navigate":
			navOnce.Do(func() { close(navStarted) })
			select {
			case <-releaseNav:
			case <-ctx.Done():
			}
		case "stop":
			stopOnce.Do(func() { close(stopCalled) })
		}
		return false, nil
	}
	svc := browserWatchStub{frames: make(chan dservice.BrowserFrame), drive: drive}
	r := gin.New()
	authority := ""
	r.GET("/api/conversations/:id/browser/ws", func(c *gin.Context) {
		if authority == "" {
			panic("authority not initialized")
		}
		NewBrowserHandler(svc, []string{authority}).Serve(c)
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	authority = u.Host
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/conversations/c1/browser/ws"
	ws, _, err := gorilla.DefaultDialer.Dial(wsURL, map[string][]string{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	write := func(in string) {
		t.Helper()
		if err := ws.WriteMessage(gorilla.TextMessage, []byte(in)); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"type":"navigate","url":"https://example.test/"}`)
	select {
	case <-navStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("the serialized navigation did not start")
	}
	write(`{"type":"stop"}`)
	select {
	case <-stopCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("stop waited behind the serialized navigation")
	}
	close(releaseNav)
}

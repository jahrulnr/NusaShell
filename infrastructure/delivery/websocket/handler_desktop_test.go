package websocket_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
)

// The desktop-admission header is gone: whatever a socket presents under
// X-NusaShell-Desktop-Token is ignored — the upgrade is an ordinary web
// socket, never a 403 forbidden_client, and its turns run like any
// other client's.
func TestUpgradeDesktopTokenIgnored(t *testing.T) {
	hub := wsconversation.NewHub(t.Context(), stubSender{})
	defer hub.Shutdown()
	srv, authority := wsServer(t, hub, httpdelivery.Deps{})
	defer srv.Close()

	for _, tc := range []struct {
		name   string
		values []string
	}{
		{"no header", nil},
		{"one value", []string{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},
		{"wrong value", []string{"not-a-token"}},
		{"repeated", []string{"a", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("Origin", "http://"+authority)
			for _, v := range tc.values {
				h.Add("X-NusaShell-Desktop-Token", v)
			}
			ws, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), h)
			if err != nil {
				t.Fatalf("dial: %v (resp=%v)", err, resp)
			}
			defer ws.Close()
			if resp.StatusCode != http.StatusSwitchingProtocols {
				t.Fatalf("status %d, want 101", resp.StatusCode)
			}
			// An ordinary socket: a turn opens like any web client's.
			if err := ws.WriteMessage(websocket.TextMessage, []byte(
				`{"type":"turn.send","requestId":"r1","payload":{"content":"hi"}}`)); err != nil {
				t.Fatal(err)
			}
			_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, raw, err := ws.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var f struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			if f.Type != "turn.opened" {
				t.Fatalf("first frame %s, want turn.opened", raw)
			}
		})
	}
}

package websocket_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	wsdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
)

// The desktop token is a 64-hex per-spawn secret; the tests use a fixed
// well-formed value — it is never a real credential.
const testDesktopToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// readProblem decodes the problem+json body a rejected upgrade returns.
func readProblem(t *testing.T, resp *http.Response) (code, detail string) {
	t.Helper()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("problem body not JSON: %v (%s)", err, body)
	}
	return p.Code, p.Detail
}

// A socket presenting the configured token attaches as a desktop client:
// its admitted turn fires the hub's desktop-room hook. The same socket
// without the header is an ordinary web client and never fires it.
func TestUpgradeDesktopTokenAccepted(t *testing.T) {
	hub := wsconversation.NewHub(t.Context(), stubSender{})
	defer hub.Shutdown()
	bound := make(chan string, 4)
	hub.UseDesktopRoom(func(convID string) { bound <- convID })
	srv, authority := wsServerToken(t, hub, httpdelivery.Deps{}, testDesktopToken)
	defer srv.Close()

	dial := func(token string) *websocket.Conn {
		t.Helper()
		h := http.Header{}
		h.Set("Origin", "http://"+authority)
		if token != "" {
			h.Set(wsdelivery.HeaderDesktopToken, token)
		}
		ws, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), h)
		if err != nil {
			t.Fatalf("dial token=%q: %v (resp=%v)", token, err, resp)
		}
		return ws
	}
	desktop := dial(testDesktopToken)
	defer desktop.Close()
	web := dial("")
	defer web.Close()

	sendTurn := func(ws *websocket.Conn, requestID string) string {
		t.Helper()
		if err := ws.WriteMessage(websocket.TextMessage, []byte(
			`{"type":"turn.send","requestId":"`+requestID+`","payload":{"content":"hi"}}`)); err != nil {
			t.Fatal(err)
		}
		var convID string
		for {
			_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
			_, raw, err := ws.ReadMessage()
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			var f struct {
				Type           string `json:"type"`
				ConversationID string `json:"conversationId"`
			}
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			if f.Type == "turn.completed" {
				convID = f.ConversationID
				break
			}
			if f.Type == "error" || f.Type == "turn.failed" {
				t.Fatalf("turn rejected: %s", raw)
			}
		}
		return convID
	}

	desktopConv := sendTurn(desktop, "d1")
	select {
	case got := <-bound:
		if got != desktopConv {
			t.Fatalf("desktop hook convID = %q, want %q", got, desktopConv)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("desktop socket's turn never fired the room hook")
	}

	sendTurn(web, "w1")
	// The hook runs before the turn does, so a wrongly-admitted web
	// socket would already have landed its id by turn.completed.
	select {
	case got := <-bound:
		t.Fatalf("web socket fired the desktop hook with %q", got)
	default:
	}
}

// Every presented-but-wrong credential is the same fixed 403 before any
// upgrade: wrong value, empty value, repeated header lines, and a header
// on a server with no token configured.
func TestUpgradeDesktopTokenRejected(t *testing.T) {
	hub := wsconversation.NewHub(t.Context(), stubSender{})
	defer hub.Shutdown()

	cases := []struct {
		name   string
		token  string // configured server token; "" disables admission
		values []string
	}{
		{"wrong token", testDesktopToken, []string{strings.Repeat("0", 64)}},
		{"empty value", testDesktopToken, []string{""}},
		{"two header lines", testDesktopToken, []string{testDesktopToken, testDesktopToken}},
		{"no configured token", "", []string{testDesktopToken}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, authority := wsServerToken(t, hub, httpdelivery.Deps{}, tc.token)
			defer srv.Close()
			h := http.Header{}
			h.Set("Origin", "http://"+authority)
			for _, v := range tc.values {
				h.Add(wsdelivery.HeaderDesktopToken, v)
			}
			_, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), h)
			if err == nil {
				t.Fatal("dial should have been rejected")
			}
			if resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status %v, want 403", resp)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("content-type %q", ct)
			}
			code, detail := readProblem(t, resp)
			if code != "forbidden_client" || detail != "websocket upgrade client token is not accepted" {
				t.Fatalf("problem = %q / %q", code, detail)
			}
		})
	}
}

// The Origin check still runs first: a bad origin with a bad token is
// forbidden_origin, not forbidden_client.
func TestUpgradeOriginStillFirst(t *testing.T) {
	hub := wsconversation.NewHub(t.Context(), stubSender{})
	defer hub.Shutdown()
	srv, _ := wsServerToken(t, hub, httpdelivery.Deps{}, testDesktopToken)
	defer srv.Close()

	h := http.Header{}
	h.Set("Origin", "http://evil.example")
	h.Set(wsdelivery.HeaderDesktopToken, "wrong")
	_, resp, err := websocket.DefaultDialer.Dial(wsURL(srv), h)
	if err == nil {
		t.Fatal("dial should have been rejected")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %v, want 403", resp)
	}
	code, _ := readProblem(t, resp)
	if code != "forbidden_origin" {
		t.Fatalf("code = %q, want forbidden_origin", code)
	}
}

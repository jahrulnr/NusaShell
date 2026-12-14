package deliverymcp

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A blocked call reports progress on every beat, and once stop returns no
// further report happens.
func TestHeartbeatReportsProgressUntilStopped(t *testing.T) {
	prev := beatEvery
	beatEvery = 5 * time.Millisecond
	t.Cleanup(func() { beatEvery = prev })

	var mu sync.Mutex
	count := 0
	message := ""
	stop := beat(t.Context(), func(msg string) {
		mu.Lock()
		count++
		message = msg
		mu.Unlock()
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := count
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the heartbeat never reported progress")
		}
		time.Sleep(2 * time.Millisecond)
	}
	stop()
	mu.Lock()
	after := count
	got := message
	mu.Unlock()
	if got != "NusaShell is still working" {
		t.Fatalf("progress message = %q", got)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	now := count
	mu.Unlock()
	if now != after {
		t.Fatalf("reports after stop = %d, want %d", now, after)
	}
}

// A relayed call whose client sent a progress token keeps its HTTP request
// alive with progress and flags keepAlive for the server; a call without a
// token sends neither.
func TestRelayKeepsProgressCapableCallAlive(t *testing.T) {
	prev := beatEvery
	beatEvery = 5 * time.Millisecond
	t.Cleanup(func() { beatEvery = prev })

	posted := make(chan map[string]json.RawMessage, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"name":"fusion","tools":[`+
				`{"name":"wait","inputSchema":{"type":"object"}},`+
				`{"name":"plain","inputSchema":{"type":"object"}}]}`)
			return
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("post body: %v", err)
		}
		posted <- body
		<-release
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"done"}]}`)
	}))
	defer srv.Close()

	a, b := net.Pipe()
	errc := make(chan error, 1)
	go func() {
		errc <- Relay(t.Context(), b, b, srv.URL, "tok", "fusion")
		b.Close()
	}()
	defer a.Close()
	if err := a.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(a)

	// A call with a progress token: the POST carries keepAlive, and the
	// client hears progress while the POST is still blocked.
	if _, err := a.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{},"_meta":{"progressToken":2}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	first := <-posted
	if string(first["keepAlive"]) != "true" {
		t.Fatalf("keepAlive = %s, want true", first["keepAlive"])
	}
	if string(first["tool"]) != `"wait"` {
		t.Fatalf("tool = %s, want wait", first["tool"])
	}
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("progress line: %v", err)
	}
	var note struct {
		Method string `json:"method"`
		Params struct {
			ProgressToken json.RawMessage `json:"progressToken"`
			Message       string          `json:"message"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(line), &note); err != nil {
		t.Fatal(err)
	}
	if note.Method != "notifications/progress" || string(note.Params.ProgressToken) != "2" ||
		note.Params.Message != "NusaShell is still working" {
		t.Fatalf("progress line = %s", line)
	}
	close(release)
	for {
		line, err = r.ReadString('\n')
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		if strings.Contains(line, `"id":1`) {
			break
		}
		if !strings.Contains(line, `"method":"notifications/progress"`) {
			t.Fatalf("unexpected line before the reply = %s", line)
		}
	}
	if !strings.Contains(line, `"text":"done"`) {
		t.Fatalf("reply = %s", line)
	}

	// A call without a token: no keepAlive field and no progress line.
	if _, err := a.Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"plain","arguments":{}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	second := <-posted
	if _, ok := second["keepAlive"]; ok {
		t.Fatalf("keepAlive sent for a call with no progress token: %v", second)
	}
	line, err = r.ReadString('\n')
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if !strings.Contains(line, `"id":2`) || strings.Contains(line, `"method":"notifications/progress"`) {
		t.Fatalf("a call without a token got %s", line)
	}

	a.Close()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("relay: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the relay did not stop when the client closed")
	}
}

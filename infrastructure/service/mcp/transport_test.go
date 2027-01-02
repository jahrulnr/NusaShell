package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

var echoServer = Server{
	Name: "echo", Version: "1",
	Tools: []Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	Call: func(_ context.Context, _ string, args json.RawMessage) (Result, error) {
		return TextResult("echo " + string(args) + " " + os.Getenv("ECHO_SUFFIX")), nil
	},
}

// The test binary doubles as a stdio server for TestSpawn.
func TestMain(m *testing.M) {
	if os.Getenv("MCP_TEST_SERVE") == "1" {
		_ = Serve(context.Background(), os.Stdin, os.Stdout, echoServer)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func checkEcho(t *testing.T, conn io.ReadWriteCloser, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := Connect(ctx, conn, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.Tools(ctx)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools = %v, %v", tools, err)
	}
	res, err := c.Call(ctx, "echo", json.RawMessage(`{"a":1}`))
	if err != nil || strings.TrimSpace(res.Text()) != want {
		t.Fatalf("call = %q, %v; want %q", res.Text(), err, want)
	}
}

func TestSpawn(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := Spawn(exe, []string{"-test.run=^$"}, map[string]string{"MCP_TEST_SERVE": "1", "ECHO_SUFFIX": "stdio"}, "")
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, conn, `echo {"a":1} stdio`)
}

func shellSingleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func writePathServer(t *testing.T, dir, name string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport ECHO_SUFFIX=\"$PATH\"\nexec " + shellSingleQuoted(exe) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnResolvesACommandOnTheLoginPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	writePathServer(t, bin, "mcp-login-only")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	conn, err := Spawn("mcp-login-only", []string{"-test.run=^$"}, map[string]string{"MCP_TEST_SERVE": "1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, conn, `echo {"a":1} `+system.LoginPath())
}

func TestSpawnConfiguredPathOverridesTheLoginPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	home := t.TempDir()
	custom := t.TempDir()
	writePathServer(t, custom, "mcp-custom-path")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	conn, err := Spawn("mcp-custom-path", []string{"-test.run=^$"}, map[string]string{"MCP_TEST_SERVE": "1", "PATH": custom}, "")
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, conn, `echo {"a":1} `+custom)
}

// printenv answers the child's NUSASHELL_WORK on stdout — empty when the
// variable is absent, since printenv exits 1 then.
func spawnedWorkEnv(t *testing.T, env map[string]string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses printenv")
	}
	conn, err := Spawn("printenv", []string{"NUSASHELL_WORK"}, env, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	out, err := io.ReadAll(io.LimitReader(conn, 256))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestSpawnWorkMarker(t *testing.T) {
	t.Setenv("NUSASHELL_WORK", "conv:stale")
	if got := spawnedWorkEnv(t, nil); got != "" {
		t.Fatalf("inherited marker reached the child: %q", got)
	}
	if got := spawnedWorkEnv(t, map[string]string{"NUSASHELL_WORK": "mcp:docs"}); got != "mcp:docs" {
		t.Fatalf("configured marker = %q, want mcp:docs", got)
	}
}

// streamable answers each POST: JSON for most requests, an event stream
// for tools/call, 202 for notifications; it checks the session header.
// The second return reads the User-Agent of every request it saw.
func streamable(t *testing.T) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	session := ""
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		if r.Header.Get("X-Key") != "k" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		var req message
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if req.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != session {
			mu.Unlock()
			http.Error(w, "bad session", http.StatusBadRequest)
			return
		}
		mu.Unlock()
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			mu.Lock()
			session = "s1"
			mu.Unlock()
			w.Header().Set("Mcp-Session-Id", "s1")
			result = map[string]any{"protocolVersion": ProtocolVersion, "serverInfo": map[string]any{"name": "echo"}}
		case "tools/list":
			result = map[string]any{"tools": echoServer.Tools}
		case "tools/call":
			var p struct {
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": TextResult("echo " + string(p.Arguments) + " http")})
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", body)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), agents...)
	}
}

func TestDialStreamableHTTP(t *testing.T) {
	srv, agents := streamable(t)
	defer srv.Close()
	conn, err := Dial(srv.URL, map[string]string{"X-Key": "k"}, false)
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, conn, `echo {"a":1} http`)

	// Without configured headers every POST carries the product User-Agent.
	seen := agents()
	for _, ua := range seen {
		if ua != wire.UserAgent() {
			t.Fatalf("User-Agent = %q, want %q", ua, wire.UserAgent())
		}
	}
	n := len(seen)

	// A configured User-Agent wins over the default.
	custom, err := Dial(srv.URL, map[string]string{"X-Key": "k", "User-Agent": "custom/1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, custom, `echo {"a":1} http`)
	for _, ua := range agents()[n:] {
		if ua != "custom/1" {
			t.Fatalf("configured User-Agent = %q, want custom/1", ua)
		}
	}
	n = len(agents())

	// A refused request fails the call instead of hanging it.
	bad, _ := Dial(srv.URL, nil, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Connect(ctx, bad, "test", "1"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("connect without key = %v", err)
	}
	for _, ua := range agents()[n:] {
		if ua != wire.UserAgent() {
			t.Fatalf("User-Agent = %q, want %q", ua, wire.UserAgent())
		}
	}
}

// legacySSE is the older transport: GET opens an event stream that names a
// POST endpoint; answers to posts come back on the stream. The second
// return reads the User-Agent of every request it saw.
func legacySSE(t *testing.T) (*httptest.Server, func() []string) {
	events := make(chan []byte, 16)
	var mu sync.Mutex
	var agents []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sse", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: endpoint\ndata: /messages?session=1\n\n")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case b := <-events:
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
				w.(http.Flusher).Flush()
			}
		}
	})
	mux.HandleFunc("POST /messages", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		var req message
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusAccepted)
		if req.ID == nil {
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": ProtocolVersion, "serverInfo": map[string]any{"name": "echo"}}
		case "tools/list":
			result = map[string]any{"tools": echoServer.Tools}
		case "tools/call":
			var p struct {
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			result = TextResult("echo " + string(p.Arguments) + " sse")
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		events <- b
	})
	srv := httptest.NewServer(mux)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), agents...)
	}
}

func TestDialLegacySSE(t *testing.T) {
	srv, agents := legacySSE(t)
	defer srv.Close()
	conn, err := Dial(srv.URL+"/sse", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, conn, `echo {"a":1} sse`)

	// Without configured headers the SSE GET and every POST carry the
	// product User-Agent.
	for _, ua := range agents() {
		if ua != wire.UserAgent() {
			t.Fatalf("User-Agent = %q, want %q", ua, wire.UserAgent())
		}
	}

	// A configured User-Agent wins on both the GET and the POSTs.
	srv2, agents2 := legacySSE(t)
	defer srv2.Close()
	custom, err := Dial(srv2.URL+"/sse", map[string]string{"User-Agent": "custom/1"}, true)
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, custom, `echo {"a":1} sse`)
	for _, ua := range agents2() {
		if ua != "custom/1" {
			t.Fatalf("configured User-Agent = %q, want custom/1", ua)
		}
	}
}

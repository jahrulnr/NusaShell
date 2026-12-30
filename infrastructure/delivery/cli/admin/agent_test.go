package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgentServer answers like a server that asks no login, records every
// API request in order, and replies through respond (default 200 "{}").
type fakeAgentServer struct {
	mu      sync.Mutex
	calls   []string
	queries []string
	bodies  []map[string]any
	respond func(method, path string, call int) (int, string)
	n       int
}

func (f *fakeAgentServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.n++
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.queries = append(f.queries, r.URL.RawQuery)
	f.bodies = append(f.bodies, body)
	n := f.n
	f.mu.Unlock()
	status, reply := 200, `{}`
	if f.respond != nil {
		status, reply = f.respond(r.Method, r.URL.Path, n)
	}
	if status != 200 {
		w.WriteHeader(status)
	}
	w.Write([]byte(reply))
}

func (f *fakeAgentServer) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAgentServer) recordedQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}

func (f *fakeAgentServer) bodyFor(call string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, v := range slices.Backward(f.calls) {
		if v == call {
			return f.bodies[i]
		}
	}
	return nil
}

func runAgent(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Agent(args, &out, &errb)
	return code, out.String(), errb.String()
}

// probe sends exactly {"id":...} for a stored id and the candidate fields
// for --command/--arg/--env; an id mixed with candidate flags — or neither
// form — is a usage error that sends no request.
func TestAgentProbeSendsTheIDOrTheCandidate(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"ok":true,"models":["m1"]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "probe", "x")
	if code != 0 || !strings.Contains(out, "ok: yes") || !strings.Contains(out, "models: m1") {
		t.Fatalf("probe id: %d %q %q", code, out, errOut)
	}
	if got := f.recorded(); len(got) != 1 || got[0] != "POST /api/agents/probe" {
		t.Fatalf("calls = %v", got)
	}
	body := f.bodyFor("POST /api/agents/probe")
	if len(body) != 1 || body["id"] != "x" {
		t.Fatalf("probe body = %v, want exactly {\"id\":\"x\"}", body)
	}

	code, _, errOut = runAgent(t, srv, "probe", "--command", "c", "--arg", "a", "--env", "K=V")
	if code != 0 {
		t.Fatalf("probe candidate: %d %q", code, errOut)
	}
	body = f.bodyFor("POST /api/agents/probe")
	if body["command"] != "c" || body["id"] != nil {
		t.Fatalf("candidate body = %v", body)
	}
	args, _ := body["args"].([]any)
	if len(args) != 1 || args[0] != "a" {
		t.Fatalf("candidate args = %v", body["args"])
	}
	env, _ := body["env"].(map[string]any)
	if env["K"] != "V" {
		t.Fatalf("candidate env = %v", body["env"])
	}

	for _, args := range [][]string{
		{"probe"},                        // neither form
		{"probe", "x", "--command", "c"}, // id plus candidate flags
		{"probe", "--arg", "a"},          // candidate flags without --command
	} {
		before := len(f.recorded())
		if code, _, _ := runAgent(t, srv, args...); code != 2 {
			t.Fatalf("%v: %d, want usage error 2", args, code)
		}
		if len(f.recorded()) != before {
			t.Fatalf("%v sent a request", args)
		}
	}
}

// A failed or timed-out probe prints the server's verdict and exits 1.
func TestAgentProbePrintsTheTimeoutVerdict(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"ok":false,"timedOut":true,"error":"the agent did not answer within 1m30s"}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runAgent(t, srv, "probe", "x")
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(out, "ok: no") || !strings.Contains(out, "timed out: the agent did not answer within 1m30s") {
		t.Fatalf("output = %q", out)
	}
}

// restart reads status, posts the action, reads status again, and says
// what happens next when the agent does not come back running.
func TestAgentRestartPrintsBeforeAndAfter(t *testing.T) {
	statusCalls := 0
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		if path == "/api/agents/x/status" {
			statusCalls++
			if statusCalls == 1 {
				return 200, `{"state":"running","pid":42,"logs":["l"],"authMethods":[]}`
			}
			return 200, `{"state":"stopped","logs":[],"authMethods":[]}`
		}
		return 204, ""
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "restart", "x")
	if code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	want := []string{
		"GET /api/agents/x/status",
		"POST /api/agents/x/restart",
		"GET /api/agents/x/status",
	}
	if got := strings.Join(f.recorded(), ","); got != strings.Join(want, ",") {
		t.Fatalf("calls = %s", got)
	}
	// The after body omits pid — a fresh decode must not keep the before
	// snapshot's 42.
	if !strings.Contains(out, "before: running (pid 42)\n") ||
		!strings.Contains(out, "after: stopped\n") ||
		!strings.Contains(out, "the next turn starts it again") {
		t.Fatalf("output = %q", out)
	}
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(line, "after:") && strings.Contains(line, "pid") {
			t.Fatalf("after line kept the stale pid: %q", line)
		}
	}
}

// authenticate without --method lists the agent's sign-in methods on
// stderr and exits 2 without posting.
func TestAgentAuthenticateListsMethodsWithoutOne(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"state":"stopped","authMethods":[
			{"id":"oauth","name":"OAuth","type":"oauth"},
			{"id":"t","name":"Terminal sign-in","type":"terminal"}]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAgent(t, srv, "authenticate", "x")
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	for _, want := range []string{
		"x offers these sign-in methods:",
		"  oauth  OAuth",
		"  t  Terminal sign-in  (terminal)",
		"pass one with --method",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr missing %q: %q", want, errOut)
		}
	}
	for _, c := range f.recorded() {
		if c != "GET /api/agents/x/status" {
			t.Fatalf("unexpected call %s — no POST without --method", c)
		}
	}
}

// A terminal sign-in method is refused with a pointer to the web app —
// the CLI never fakes an interactive login.
func TestAgentAuthenticateRefusesATerminalMethod(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"state":"stopped","authMethods":[{"id":"t","name":"Terminal","type":"terminal"}]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAgent(t, srv, "authenticate", "x", "--method", "t")
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(errOut, `sign-in method "t" runs in a terminal`) || !strings.Contains(errOut, "Settings → Agents") {
		t.Fatalf("stderr = %q", errOut)
	}
	for _, c := range f.recorded() {
		if strings.HasPrefix(c, "POST") {
			t.Fatalf("terminal method must not POST: %s", c)
		}
	}
}

// A non-terminal method posts {"methodId":...} and reports the new state.
func TestAgentAuthenticatePostsTheMethod(t *testing.T) {
	statusCalls := 0
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		switch {
		case path == "/api/agents/x/status":
			statusCalls++
			if statusCalls == 1 {
				return 200, `{"state":"stopped","authMethods":[{"id":"a","name":"API key","type":"oauth"}]}`
			}
			return 200, `{"state":"running","authNeeded":false}`
		case path == "/api/agents/x/authenticate":
			return 204, ""
		}
		return 200, `{}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "authenticate", "x", "--method", "a")
	if code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if body := f.bodyFor("POST /api/agents/x/authenticate"); body["methodId"] != "a" {
		t.Fatalf("authenticate body = %v", body)
	}
	for _, want := range []string{"signed in: x with a", "state: running", "auth needed: no"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q: %q", want, out)
		}
	}
	want := "GET /api/agents/x/status,POST /api/agents/x/authenticate,GET /api/agents/x/status"
	if got := strings.Join(f.recorded(), ","); got != want {
		t.Fatalf("calls = %s", got)
	}
}

// The after-authenticate status omits authNeeded once signed in; decoding
// into the before snapshot would keep the stale "yes".
func TestAgentAuthenticateClearsStaleAuthNeeded(t *testing.T) {
	statusCalls := 0
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		switch {
		case path == "/api/agents/x/status":
			statusCalls++
			if statusCalls == 1 {
				return 200, `{"state":"running","authNeeded":true,"authMethods":[{"id":"a","name":"API key","type":"oauth"}]}`
			}
			return 200, `{"state":"running","logs":[],"authMethods":[{"id":"a","name":"API key","type":"oauth"}]}`
		case path == "/api/agents/x/authenticate":
			return 204, ""
		}
		return 200, `{}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "authenticate", "x", "--method", "a")
	if code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if !strings.Contains(out, "auth needed: no") || strings.Contains(out, "auth needed: yes") {
		t.Fatalf("output = %q, want auth needed: no", out)
	}
}

// While authenticate is in flight the CLI polls status; the first
// signInPrompt prints its two lines exactly once, then the wait continues.
func TestAgentAuthenticatePrintsSignInPromptOnce(t *testing.T) {
	old := agentAuthPollInterval
	agentAuthPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { agentAuthPollInterval = old })
	statusCalls := 0
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		switch path {
		case "/api/agents/x/status":
			statusCalls++
			if statusCalls == 1 {
				return 200, `{"state":"stopped","authMethods":[{"id":"d","name":"Device code","type":"oauth"}]}`
			}
			return 200, `{"state":"running","signInPrompt":{"url":"https://example.test/device","message":"Enter code FAKE-1234"},"authMethods":[]}`
		case "/api/agents/x/authenticate":
			time.Sleep(80 * time.Millisecond)
			return 204, ""
		}
		return 200, `{}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "authenticate", "x", "--method", "d")
	if code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if n := strings.Count(out, "open: https://example.test/device\nEnter code FAKE-1234\n"); n != 1 {
		t.Fatalf("sign-in prompt printed %d times in %q", n, out)
	}
	if !strings.Contains(out, "signed in: x with d") {
		t.Fatalf("output = %q", out)
	}
}

// A server error reaches stderr through the problem detail and exits 1.
func TestAgentRuntimeServerError(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 404, `{"title":"Not Found","detail":"agent x not found"}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runAgent(t, srv, "status", "x")
	if code != 1 || !strings.Contains(errOut, "agent x not found") {
		t.Fatalf("%d %q", code, errOut)
	}
}

// --json prints the server's body verbatim.
func TestAgentStatusJSONIsVerbatim(t *testing.T) {
	reply := `{"state":"running","pid":42,"logs":[]}`
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, reply
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runAgent(t, srv, "status", "x", "--json")
	if code != 0 || out != reply+"\n" {
		t.Fatalf("%d %q", code, out)
	}
}

// logout prints the state before and after, without restart's
// next-turn line.
func TestAgentLogoutPrintsBeforeAndAfter(t *testing.T) {
	statusCalls := 0
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		if path == "/api/agents/x/status" {
			statusCalls++
			if statusCalls == 1 {
				return 200, `{"state":"running","pid":7,"logs":["l"],"authMethods":[]}`
			}
			return 200, `{"state":"stopped","logs":[],"authMethods":[]}`
		}
		return 204, ""
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runAgent(t, srv, "logout", "x")
	if code != 0 {
		t.Fatalf("%d %q", code, errOut)
	}
	if !strings.Contains(out, "before: running (pid 7)\n") || !strings.Contains(out, "after: stopped\n") {
		t.Fatalf("output = %q", out)
	}
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(line, "after:") && strings.Contains(line, "pid") {
			t.Fatalf("after line kept the stale pid: %q", line)
		}
	}
	if strings.Contains(out, "the next turn starts it again") {
		t.Fatalf("logout must not promise a restart: %q", out)
	}
	want := "GET /api/agents/x/status,POST /api/agents/x/logout,GET /api/agents/x/status"
	if got := strings.Join(f.recorded(), ","); got != want {
		t.Fatalf("calls = %s", got)
	}
}

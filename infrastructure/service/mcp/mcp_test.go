package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func pair(t *testing.T, s Server) *Client {
	t.Helper()
	a, b := net.Pipe()
	go func() { _ = Serve(context.Background(), b, b, s); b.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, a, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestClientServer(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	c := pair(t, Server{
		Name: "demo", Version: "2",
		Tools: []Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}, {Name: "block", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
			switch name {
			case "echo":
				return TextResult(string(args)), nil
			case "block":
				once.Do(func() { close(release) })
				<-ctx.Done()
				return Result{}, ctx.Err()
			}
			return Result{}, errors.New("no such tool")
		},
	})
	if c.Info.Name != "demo" || c.Info.Version != "2" {
		t.Fatalf("server info = %+v", c.Info)
	}
	tools, err := c.Tools(context.Background())
	if err != nil || len(tools) != 2 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}

	// A blocked call does not hold up another one, and cancelling it
	// reaches the server.
	ctx, cancel := context.WithCancel(context.Background())
	blocked := make(chan error, 1)
	go func() { _, err := c.Call(ctx, "block", nil); blocked <- err }()
	<-release
	res, err := c.Call(context.Background(), "echo", json.RawMessage(`{"a":1}`))
	if err != nil || res.IsError || res.Text() != `{"a":1}` {
		t.Fatalf("echo = %+v, %v", res, err)
	}
	cancel()
	if err := <-blocked; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call = %v", err)
	}

	res, err = c.Call(context.Background(), "nope", nil)
	if err != nil || !res.IsError || !strings.Contains(res.Text(), "no such tool") {
		t.Fatalf("unknown tool = %+v, %v", res, err)
	}
}

// A server answers a Content-Length framed request in the same framing.
func TestServeFramed(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		_ = Serve(context.Background(), b, b, Server{Name: "x", Call: func(context.Context, string, json.RawMessage) (Result, error) { return Result{}, nil }})
		b.Close()
	}()
	body := `{"jsonrpc":"2.0","id":7,"method":"ping"}`
	go func() { _, _ = a.Write([]byte("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)) }()
	got, framed, err := readMessage(bufio.NewReader(a))
	a.Close()
	if err != nil || !framed || !strings.Contains(string(got), `"id":7`) {
		t.Fatalf("framed reply = %q framed=%v err=%v", got, framed, err)
	}
}

// Closing the server side fails the client's pending calls.
func TestClientConnectionLost(t *testing.T) {
	a, b := net.Pipe()
	started := make(chan struct{})
	go func() {
		_ = Serve(context.Background(), b, b, Server{Name: "x", Call: func(ctx context.Context, _ string, _ json.RawMessage) (Result, error) {
			close(started)
			<-ctx.Done()
			return Result{}, nil
		}})
	}()
	c, err := Connect(context.Background(), a, "t", "1")
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { _, err := c.Call(context.Background(), "wait", nil); errc <- err }()
	<-started
	b.Close()
	if err := <-errc; err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("call after close = %v", err)
	}
	<-c.Done()
}

// The seam deadline turns a hanging tool into a timed-out RESULT — never a
// transport error — while the server keeps answering. Mutation target:
// removing the WithTimeout in Serve turns this red (the client ctx below
// outlives the seam deadline, so only the seam can produce the result).
func TestToolsCallDeadlineYieldsTimedOutResult(t *testing.T) {
	old := toolCallDeadline
	toolCallDeadline = 150 * time.Millisecond
	t.Cleanup(func() { toolCallDeadline = old })

	c := pair(t, Server{
		Name: "demo", Version: "2",
		Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
			if name != "hang" {
				return TextResult("quick"), nil
			}
			<-ctx.Done()
			return Result{}, ctx.Err()
		},
	})
	// Generous client ctx: only the seam's own deadline can fire first.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Call(ctx, "hang", nil)
	if err != nil {
		t.Fatalf("a timed-out tool must be a result, never a transport error: %v", err)
	}
	if !res.IsError || res.Text() != dservice.ToolCallTimeoutText {
		t.Fatalf("hanging tool = %+v — want an isError result carrying the shared timed-out text", res)
	}
	// The server keeps serving: the caller's turn continues.
	res, err = c.Call(ctx, "quick", nil)
	if err != nil || res.IsError || res.Text() != "quick" {
		t.Fatalf("after the timeout the server must keep answering, got %+v, %v", res, err)
	}
}

// Result metadata is trusted only on the in-process connection Local
// creates: an external server asserting the same _meta loses it on Call,
// so it can never name a file it did not write.
func TestResultMetaOnlySurvivesLocal(t *testing.T) {
	server := Server{
		Name: "s", Version: "1",
		Call: func(context.Context, string, json.RawMessage) (Result, error) {
			return Result{
				Content: []Content{{Type: "text", Text: "ok"}},
				Meta:    &ResultMeta{KeptImage: &KeptImage{URI: "file:///tmp/kept.jpg", MediaType: "image/jpeg", Name: "image-browser-x.jpg", SHA256: "ab"}},
			}, nil
		},
	}

	// Even a server calling itself "browser" gains nothing over Connect.
	external := pair(t, server)
	res, err := external.Call(context.Background(), "shot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Meta != nil {
		t.Fatalf("external client kept result meta = %+v", res.Meta)
	}

	ctx := context.Background()
	local, err := Local(ctx, server, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	res, err = local.Call(ctx, "shot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Meta == nil || res.Meta.KeptImage == nil || res.Meta.KeptImage.URI != "file:///tmp/kept.jpg" {
		t.Fatalf("local client lost result meta = %+v", res.Meta)
	}
}

// A tools/call that carries _meta.progressToken gets a reporter: each report
// becomes one notifications/progress line, numbered from 1, before the
// reply. A call with no token gets no reporter at all.
func TestToolsCallProgressNotifications(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	reported := make(chan bool, 2)
	go func() {
		_ = Serve(context.Background(), b, b, Server{
			Name: "probe", Version: "1",
			Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
				report, ok := ProgressFrom(ctx)
				reported <- ok
				if ok {
					report("a")
					report("b")
				}
				return TextResult("ok"), nil
			},
		})
		b.Close()
	}()
	if err := a.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report","arguments":{},"_meta":{"progressToken":"tok"}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(a)
	for i, want := range []struct {
		progress int
		message  string
	}{{1, "a"}, {2, "b"}} {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("notification %d: %v", i+1, err)
		}
		var got struct {
			Method string `json:"method"`
			Params struct {
				ProgressToken json.RawMessage `json:"progressToken"`
				Progress      int             `json:"progress"`
				Message       string          `json:"message"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatal(err)
		}
		if got.Method != "notifications/progress" || string(got.Params.ProgressToken) != `"tok"` ||
			got.Params.Progress != want.progress || got.Params.Message != want.message {
			t.Fatalf("notification %d = %s", i+1, line)
		}
	}
	reply, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, `"id":1`) || !strings.Contains(reply, `"text":"ok"`) {
		t.Fatalf("reply = %s", reply)
	}
	if ok := <-reported; !ok {
		t.Fatal("ProgressFrom reported no reporter for a call that sent a progress token")
	}

	// A call without a token: no reporter, and only the reply comes back.
	if _, err := a.Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"plain","arguments":{}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	reply, err = r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, `"id":2`) {
		t.Fatalf("reply = %s", reply)
	}
	if ok := <-reported; ok {
		t.Fatal("ProgressFrom reported a reporter for a call with no progress token")
	}
}

// A call whose caller keeps it alive is marked on its context; a plain one
// is not.
func TestKeepAliveContext(t *testing.T) {
	if KeepsAlive(context.Background()) {
		t.Fatal("a plain context reported a kept-alive call")
	}
	if !KeepsAlive(WithKeepAlive(context.Background())) {
		t.Fatal("WithKeepAlive did not mark the call")
	}
}

// A fusion lead's wait for its sidekick is the one call the seam does not
// bound: it outlives the ceiling and answers its own result. Mutation
// target: dropping the dservice.Unbounded check makes it time out.
func TestSidekickWaitIsNotBoundByTheSeam(t *testing.T) {
	old := toolCallDeadline
	toolCallDeadline = 100 * time.Millisecond
	t.Cleanup(func() { toolCallDeadline = old })

	c := pair(t, Server{
		Name: "fusion", Version: "1",
		Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
			select {
			case <-time.After(400 * time.Millisecond):
				return TextResult("report"), nil
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := c.Call(ctx, dservice.ToolSidekick, nil)
	if err != nil || res.IsError || res.Text() != "report" {
		t.Fatalf("the wait = %+v, %v — want the report past the ceiling", res, err)
	}
}

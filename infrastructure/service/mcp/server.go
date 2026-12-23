package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// toolCallDeadline caps one tools/call run — a variable so a test can
// prove the seam without sleeping four minutes. Production keeps the
// domain ceiling; nothing else may set it.
var toolCallDeadline = dservice.ToolCallDeadline

// ProgressFunc reports progress to the client that sent a progress token —
// the activity a client's idle timer watches while a long call blocks.
type ProgressFunc func(message string)

// progressKey carries one call's reporter in its context.
type progressKey struct{}

// progressReporter sends notifications/progress for one tools/call. The
// server's write lock serializes it with the reply and with the counter, so
// every notification lands before the reply and is numbered from 1.
type progressReporter struct {
	token  json.RawMessage
	framed bool
	wmu    *sync.Mutex
	w      *bufio.Writer
	n      int
}

func (p *progressReporter) report(message string) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.n++
	_ = writeMessage(p.w, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/progress",
		"params": map[string]any{
			"progressToken": p.token,
			"progress":      p.n,
			"message":       message,
		},
	}, p.framed)
}

// ProgressFrom returns the reporter for the progress token this request
// carried; ok is false when it carried none, and ok also means the caller
// can keep the call alive with progress. The reporter must not be called
// after the handler returns, because the reply follows it.
func ProgressFrom(ctx context.Context) (ProgressFunc, bool) {
	p, ok := ctx.Value(progressKey{}).(*progressReporter)
	if !ok {
		return nil, false
	}
	return p.report, true
}

// keepAliveKey marks a call whose caller keeps it alive with progress.
type keepAliveKey struct{}

// WithKeepAlive marks ctx as a call the caller keeps alive with progress, so the call may wait without a window.
func WithKeepAlive(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepAliveKey{}, true)
}

// KeepsAlive reports whether the caller keeps this call alive.
func KeepsAlive(ctx context.Context) bool {
	keep, _ := ctx.Value(keepAliveKey{}).(bool)
	return keep
}

// Server is one tool server: its identity, its tools, and the handler that
// runs a call. Call errors become isError results so the caller can read
// them; ctx ends when the client cancels the request or the stream closes.
type Server struct {
	Name    string
	Version string
	Tools   []Tool
	Call    func(ctx context.Context, name string, args json.RawMessage) (Result, error)

	// callers, on an in-process server, binds each tools/call to the
	// context of the client call it came from. Nil for a server on a
	// real stream, where the serving context is the only one there is.
	callers *callers
}

// Serve answers MCP requests from in on out until in closes; ctx bounds
// the tool calls.
// Tool calls run concurrently — a long wait must not hold up a quick read —
// and each can be cancelled with notifications/cancelled.
func Serve(ctx context.Context, in io.Reader, out io.Writer, s Server) error {
	if s.Name == "" || s.Call == nil {
		return fmt.Errorf("mcp server needs a name and a call handler")
	}
	ctx, cancel := context.WithCancel(ctx)
	r := bufio.NewReader(in)
	w := bufio.NewWriter(out)
	var (
		wmu     sync.Mutex
		wg      sync.WaitGroup
		mu      sync.Mutex
		running = map[string]context.CancelFunc{}
	)
	reply := func(id json.RawMessage, result any, rerr *rpcError, framed bool) {
		m := map[string]any{"jsonrpc": "2.0", "id": id}
		if rerr != nil {
			m["error"] = rerr
		} else {
			m["result"] = result
		}
		wmu.Lock()
		defer wmu.Unlock()
		_ = writeMessage(w, m, framed)
	}
	// A closed stream cannot carry results: stop the calls, then wait.
	defer func() { cancel(); wg.Wait() }()
	for {
		body, framed, err := readMessage(r)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var req message
		if json.Unmarshal(body, &req) != nil {
			continue
		}
		if req.ID == nil {
			// A notification: only cancellation needs action.
			if req.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				if stop, ok := running[string(p.RequestID)]; ok {
					stop()
				}
				mu.Unlock()
			}
			continue
		}
		id := *req.ID
		switch req.Method {
		case "initialize":
			reply(id, map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			}, nil, framed)
		case "ping":
			reply(id, map[string]any{}, nil, framed)
		case "tools/list":
			tools := s.Tools
			if tools == nil {
				tools = []Tool{}
			}
			reply(id, map[string]any{"tools": tools}, nil, framed)
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Meta      *struct {
					ProgressToken json.RawMessage `json:"progressToken"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(req.Params, &p)
			callCtx := ctx
			if s.callers != nil {
				bound, ok := s.callers.bind(ctx, string(id))
				if !ok {
					// Without its caller's values the call would read as
					// an unscoped owner call; it must not run.
					res := ErrorResult("the caller has gone")
					if res.Content == nil {
						res.Content = []Content{}
					}
					reply(id, res, nil, framed)
					continue
				}
				callCtx = bound
			}
			callCtx, stop := context.WithCancel(callCtx)
			// A client that names a progress token gets a reporter: the
			// call's own progress reaches it while the handler blocks.
			if p.Meta != nil {
				if token := strings.TrimSpace(string(p.Meta.ProgressToken)); token != "" && token != "null" {
					callCtx = context.WithValue(callCtx, progressKey{}, &progressReporter{
						token: p.Meta.ProgressToken, framed: framed, wmu: &wmu, w: w,
					})
				}
			}
			key := string(id)
			mu.Lock()
			running[key] = stop
			mu.Unlock()
			wg.Go(func() {
				defer func() {
					mu.Lock()
					delete(running, key)
					mu.Unlock()
					stop()
				}()
				// The seam deadline caps any tool this server runs but the
				// one wait the domain exempts — adapters carry no timeout
				// of their own. When it fires
				// the caller reads a timed-out result; the parent ctx
				// dying stays the cancel path, never a tool timeout.
				deadlineCtx, deadlineStop := callCtx, context.CancelFunc(func() {})
				if !dservice.Unbounded(p.Name) {
					deadlineCtx, deadlineStop = context.WithTimeout(callCtx, toolCallDeadline)
				}
				defer deadlineStop()
				var res Result
				if strings.TrimSpace(p.Name) == "" {
					res = ErrorResult("missing tool name")
				} else if out, err := s.Call(deadlineCtx, p.Name, p.Arguments); err != nil {
					if deadlineCtx.Err() == context.DeadlineExceeded && callCtx.Err() == nil {
						res = ErrorResult(dservice.ToolCallTimeoutText)
					} else {
						res = ErrorResult(err.Error())
					}
				} else {
					res = out
				}
				if res.Content == nil {
					res.Content = []Content{}
				}
				reply(id, res, nil, framed)
			})
		default:
			reply(id, nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}, framed)
		}
	}
}

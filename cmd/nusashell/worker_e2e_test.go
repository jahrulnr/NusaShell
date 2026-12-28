package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	wsconv "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
	"github.com/jahrulnr/nusashell/migration"
)

// workerE2E is the whole worker path on real components: the file
// conversation store, the sqlite input queue and board, the conversation
// broker, the websocket hub (which owns Run and the finished-turn fact),
// the control app with its worker caps, the board app, the built-in MCP
// catalogs wrapped by tool/mcp, and the real OpenAI-shaped completion
// adapter pointed at a scripted httptest provider. The only fake is the
// provider's brain; every hop between it and the settlement input is the
// shipping code.
type workerE2E struct {
	t       *testing.T
	base    string
	convs   *repoconversation.ConversationRepository
	app     *appconversation.ConversationApp
	hub     *wsconv.Hub
	control *appcontrol.App
	srv     *httptest.Server
	prov    *aggregate.Provider
	model   entity.Model
	rec     *e2eRecorder
}

// e2eRecorder captures every provider request: the raw body, the offered
// tool names, and the last user message the script keys on.
type e2eRecorder struct {
	mu       sync.Mutex
	bodies   [][]byte
	toolsets [][]string
	texts    []string
}

func (r *e2eRecorder) add(body []byte, tools []string, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bodies = append(r.bodies, body)
	r.toolsets = append(r.toolsets, tools)
	r.texts = append(r.texts, text)
}

func (r *e2eRecorder) snapshot() (bodies [][]byte, toolsets [][]string, texts []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte(nil), r.bodies...), append([][]string(nil), r.toolsets...), append([]string(nil), r.texts...)
}

// e2eRequest is one decoded /chat/completions body.
type e2eRequest struct {
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

// lastUserText returns the text of the newest user message — the input
// this turn answers. Earlier user lines stay in history but must not
// steer the script: a settlement turn still carries the parent's original
// prompt, and a spawn's tool arguments name worker prompts that must not
// be mistaken for the worker's own room. Harness reminders are user-role
// lines too, but they announce standing context — never the turn's input.
func (q e2eRequest) lastUserText() string {
	for _, v := range slices.Backward(q.Messages) {
		if v.Role != "user" {
			continue
		}
		var s string
		if err := json.Unmarshal(v.Content, &s); err == nil {
			if !strings.HasPrefix(s, "<system-reminder>") {
				return s
			}
			continue
		}
		// Some wires send content as typed parts; concatenate their text.
		var parts []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(v.Content, &parts); err == nil {
			var b strings.Builder
			for _, p := range parts {
				b.WriteString(p.Text)
			}
			if !strings.HasPrefix(b.String(), "<system-reminder>") {
				return b.String()
			}
		}
	}
	return ""
}

func (q e2eRequest) toolNames() []string {
	names := make([]string, 0, len(q.Tools))
	for _, t := range q.Tools {
		names = append(names, t.Function.Name)
	}
	return names
}

// scriptAnswer is what the fake provider writes for one request.
type scriptAnswer struct {
	content      string
	toolCalls    []e2eCall
	streamChunks []string        // when non-empty, answer as SSE content deltas before the terminal chunk
	gate         <-chan struct{} // when non-nil the handler waits before the terminal answer
}

type e2eCall struct {
	name string
	args string
}

// e2eMarkers are the user-text markers the fixture's stage counter knows,
// longest-prefix collisions ordered so a worker marker never loses to its
// parent's.
var e2eMarkers = []string{
	"settled:",
	"E2E-RESTART-WORKER",
	"E2E-STREAM-CRASH",
	"E2E-TOOL-CRASH",
	"E2E-WORKER-1", "E2E-WORKER-2", "E2E-WORKER-3",
	"E2E-CAPW-1", "E2E-CAPW-2", "E2E-CAPW-3",
	"E2E-CAPS-A", "E2E-CAPS-B",
	"E2E-RESTART",
	"E2E-FANOUT",
	"E2E-EXIT-QUICK", "E2E-EXIT-POLL", "E2E-EXIT-SLOW",
}

// workerE2EProvider is the scripted OpenAI-shaped endpoint the worker
// fixtures share — in-process and real-binary alike. It records every
// request, keys the script on the last user message's marker, counts a
// stage per marker so a tool loop advances one answer per call, and
// holds a gated answer until the script's channel opens or the client
// goes away.
func workerE2EProvider(rec *e2eRecorder, script func(marker, userText string, stage int, tools []string) scriptAnswer) http.Handler {
	stages := map[string]int{}
	var stageMu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var q e2eRequest
		_ = json.Unmarshal(raw, &q)
		tools := q.toolNames()
		userText := q.lastUserText()
		rec.add(raw, tools, userText)
		marker := "__other__"
		for _, m := range e2eMarkers {
			if strings.Contains(userText, m) {
				marker = m
				break
			}
		}
		stageMu.Lock()
		stages[marker]++
		stage := stages[marker]
		stageMu.Unlock()
		ans := script(marker, userText, stage, tools)
		if len(ans.streamChunks) > 0 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "streaming unsupported", http.StatusInternalServerError)
				return
			}
			writeSSE := func(payload any) bool {
				raw, err := json.Marshal(payload)
				if err != nil {
					return false
				}
				if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
					return false
				}
				flusher.Flush()
				return true
			}
			for _, chunk := range ans.streamChunks {
				if !writeSSE(map[string]any{
					"id": "chatcmpl-e2e", "object": "chat.completion.chunk", "created": 0, "model": "m1",
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": chunk}}},
				}) {
					return
				}
			}
			if ans.gate != nil {
				select {
				case <-ans.gate:
				case <-r.Context().Done():
					return
				}
			}
			delta := map[string]any{}
			reason := "stop"
			if len(ans.toolCalls) > 0 {
				reason = "tool_calls"
				calls := make([]map[string]any, 0, len(ans.toolCalls))
				for i, c := range ans.toolCalls {
					calls = append(calls, map[string]any{
						"index": i,
						"id":    fmt.Sprintf("call_%d_%d", stage, i),
						"type":  "function",
						"function": map[string]any{
							"name":      c.name,
							"arguments": c.args,
						},
					})
				}
				delta["tool_calls"] = calls
			}
			if !writeSSE(map[string]any{
				"id": "chatcmpl-e2e", "object": "chat.completion.chunk", "created": 0, "model": "m1",
				"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": reason}},
				"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			}) {
				return
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		}
		if ans.gate != nil {
			select {
			case <-ans.gate:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		msg := map[string]any{"role": "assistant", "content": ans.content}
		reason := "stop"
		if len(ans.toolCalls) > 0 {
			reason = "tool_calls"
			calls := make([]map[string]any, 0, len(ans.toolCalls))
			for i, c := range ans.toolCalls {
				calls = append(calls, map[string]any{
					"id":   fmt.Sprintf("call_%d_%d", stage, i),
					"type": "function",
					"function": map[string]any{
						"name":      c.name,
						"arguments": c.args,
					},
				})
			}
			msg["tool_calls"] = calls
		}
		resp, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-e2e", "object": "chat.completion", "created": 0, "model": "m1",
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": reason}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
		_, _ = w.Write(resp)
	})
}

// newWorkerE2E builds the fixture. script decides each request's answer
// from (lastUserText, stage, toolNames): stage counts requests already
// seen for the matched marker, so a tool loop advances one stage per call.
func newWorkerE2E(t *testing.T, caps appcontrol.WorkerCaps, script func(marker, userText string, stage int, tools []string) scriptAnswer) *workerE2E {
	t.Helper()
	base := t.TempDir()
	convs := repoconversation.NewConversationRepository(filepath.Join(base, "conversations"))
	db, err := store.Open(context.Background(), filepath.Join(base, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	uploads, err := repoupload.New(filepath.Join(base, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	// File-backed so a "restarted" stack resolves the same provider key.
	secrets, err := reposecret.New(filepath.Join(base, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(filepath.Join(base, "providers"), secrets)

	rec := &e2eRecorder{}
	srv := httptest.NewServer(workerE2EProvider(rec, script))
	t.Cleanup(srv.Close)

	prov, err := aggregate.NewProvider("prov-e2e", "e2e", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("e2e-key"))
	prov.DisableStream()
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{model})
	if err := providers.Save(context.Background(), &prov); err != nil {
		t.Fatal(err)
	}

	workspaceStore := repoworkspace.NewLocal()
	workspaceRoot := filepath.Join(base, "ws")
	if err := os.MkdirAll(workspaceRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := textcompletion.New(coretext.Options{Client: srv.Client()})
	driver := appjob.EnvironmentBundle{
		WorkspaceStore: workspaceStore,
		DefaultRoot:    workspaceRoot,
		Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		Tools:          map[string]dservice.Tool{},
	}

	cfg := config.Config{}
	cfg.Conversation.AutoContinue = true
	app := appconversation.New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: driver},
		cfg, repoconfig.NewLocal(), filepath.Join(base, "config.json"), nil, nil,
		appconversation.WithInputs(repoinputqueue.New(db)), appconversation.WithCredentials(testCredentials{}))
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	hub := wsconv.NewHub(context.Background(), app)

	control := appcontrol.New(context.Background(), app, hub, app, app, app, uploads,
		nil, nil, nil, nil, slog.Default(), nil, nil, caps)
	// Mirror serve.go: a worker spawn that names no runtime resolves from
	// the Worker model; here the e2e provider's m1 plays that role.
	control.UseWorkerDefault(func() (appcontrol.WorkerDefault, error) {
		return appcontrol.WorkerDefault{Provider: prov.ID(), Model: model.ID()}, nil
	})

	boardApp := appboard.New(repoboard.New(db), app, uploads, control, appboard.Options{Log: slog.Default(), Spawner: control})

	pool := toolmcp.NewPool()
	t.Cleanup(pool.Close)
	catalogs := []deliverymcp.Catalog{deliverymcp.Conversation(control), deliverymcp.Board(boardApp, control.ReadAttachment)}
	if err := registerBuiltinMCPTools(context.Background(), catalogs, pool, nil, driver.Tools); err != nil {
		t.Fatal(err)
	}
	// The file tools a provider room carries in production: write_file and
	// read_file are the mutating/read pair the envelope must split.
	writeTool, err := toolfile.NewFileWriteTool(workspaceStore, workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools[writeTool.Schema().Name()] = writeTool
	readTool, err := toolfile.NewFileReadTool(workspaceStore, workspaceRoot, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools[readTool.Schema().Name()] = readTool
	searchTool, err := toolfile.NewFileSearchTool(workspaceStore, workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools[searchTool.Schema().Name()] = searchTool

	// The finished-turn fact reaches control exactly the way serve.go
	// wires it: every turn end runs TurnEnded then WorkerSettled.
	hub.OnFinished(func(convID, _ string, origin valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
		control.TurnEnded(convID, err)
		control.WorkerSettled(convID, err, origin.Kind == enum.TurnOriginContinue)
	})
	wireLiveSurface(app, hub)

	// Diagnostic dump that survives a failed test: every captured request's
	// tool list and last user message plus every room's transcript, so a
	// hang — or a reviewer — sees where the flow actually stopped.
	t.Cleanup(func() {
		dir := os.Getenv("WORKER_E2E_ARTIFACT_DIR")
		if dir == "" {
			return
		}
		_ = os.MkdirAll(dir, 0o755)
		bodies, toolsets, texts := rec.snapshot()
		var b strings.Builder
		for i := range bodies {
			fmt.Fprintf(&b, "--- request %d tools=%v\nuser=%q\n%.400s\n", i, toolsets[i], texts[i], bodies[i])
		}
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("worker-e2e-requests-%d.txt", time.Now().UnixNano())), []byte(b.String()), 0o644)

		infos, err := convs.List(context.Background())
		if err != nil {
			return
		}
		var rooms strings.Builder
		for _, info := range infos {
			fmt.Fprintf(&rooms, "== room %s title=%q workerOf=%q envelope=%q ==\n", info.ID, info.Title, info.WorkerOf, info.WorkerEnvelope)
			if conv, err := convs.Load(context.Background(), info.ID); err == nil {
				for _, m := range conv.Messages() {
					fmt.Fprintf(&rooms, "[%s] %s\n", m.Role(), m.Content())
					for _, tc := range m.ToolCalls() {
						fmt.Fprintf(&rooms, "  tool_call %s %s -> %s\n", tc.Name(), tc.Input(), tc.Output())
					}
				}
			}
			rooms.WriteString("\n")
		}
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("worker-e2e-rooms-%d.txt", time.Now().UnixNano())), []byte(rooms.String()), 0o644)
	})

	return &workerE2E{t: t, base: base, convs: convs, app: app, hub: hub, control: control,
		srv: srv, prov: &prov, model: model, rec: rec}
}

// wireLiveSurface mirrors the composition serve.go installs around the hub:
// the hub journals turns no socket admitted — queued sends, resumes,
// completions wakes — so their seal still reaches the finished hooks, it
// answers which rooms hold a live transport turn, and it reaches back into
// the room workers for cancel, steer, and recall. Without it an
// auto-continued worker turn runs blind and its settlement never fires.
func wireLiveSurface(app *appconversation.ConversationApp, hub *wsconv.Hub) {
	app.UseTurnSurface(hub)
	app.UseLiveTurns(func(convID string) bool {
		_, _, live := hub.ActiveTurn(convID)
		return live
	})
	hub.UseJobControl(
		func(convID string) bool { return app.Cancel(context.Background(), convID) == nil },
		func(convID, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool) {
			return app.AcceptSteer(context.Background(), convID, turnID, in)
		},
		func(convID, turnID, inputID string) error {
			return app.RecallInput(convID, turnID, inputID)
		},
	)
}

// send runs one owner turn to completion.
func (e *workerE2E) send(convID, text string) {
	e.t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := e.app.Send(context.Background(), convID, e.prov.ID(), e.model.ID(), text, nil, appjob.SendOptions{}, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			e.t.Fatalf("send %q: %v", text, err)
		}
	case <-time.After(90 * time.Second):
		e.t.Fatalf("send %q did not finish", text)
	}
}

// roomHistory renders every stored message of a room as text for evidence.
func roomHistory(t *testing.T, convs *repoconversation.ConversationRepository, convID string) string {
	t.Helper()
	conv, err := convs.Load(context.Background(), convID)
	if err != nil {
		t.Fatalf("load %s: %v", convID, err)
	}
	var b strings.Builder
	for _, m := range conv.Messages() {
		fmt.Fprintf(&b, "[%s] %s\n", m.Role(), m.Content())
		for _, tc := range m.ToolCalls() {
			fmt.Fprintf(&b, "  tool_call %s %s -> %s\n", tc.Name(), tc.Input(), tc.Output())
		}
	}
	return b.String()
}

func (e *workerE2E) history(convID string) string {
	return roomHistory(e.t, e.convs, convID)
}

// settlementLines counts the worker settlement inputs a room accepted:
// each lands as a user line whose text opens with the Worker header.
func settlementLines(history string) []string {
	var out []string
	for line := range strings.SplitSeq(history, "\n") {
		if strings.Contains(line, "Worker \"") && strings.Contains(line, "lifecycle worker") && strings.Contains(line, "settled:") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// toolsetsFor returns the recorded tool-name lists of requests whose last
// user message carried marker — the wire-level tool surface per room.
func (e *workerE2E) toolsetsFor(marker string) [][]string {
	_, toolsets, texts := e.rec.snapshot()
	var out [][]string
	for i, tx := range texts {
		if strings.Contains(tx, marker) {
			out = append(out, toolsets[i])
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	waitForDetail(t, what, cond, nil)
}

// waitForDetail is waitFor with a failure that names what was awaited and
// what the last observation saw — a timeout should say which durable state
// never appeared, not just that the deadline passed.
func waitForDetail(t *testing.T, what string, cond func() bool, seen func() string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if seen != nil {
		t.Fatalf("timed out waiting for %s; last seen: %s", what, seen())
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWorkerFanOutEndToEnd(t *testing.T) {
	workersDone := make(chan struct{})
	var doneOnce sync.Once
	servedFinals := 0
	var finMu sync.Mutex

	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		switch marker {
		case "settled:":
			return scriptAnswer{content: "parent acknowledged a worker settlement."}
		case "E2E-FANOUT":
			if stage == 1 {
				var calls []e2eCall
				for i := 1; i <= 3; i++ {
					args, _ := json.Marshal(map[string]any{
						"prompt":    fmt.Sprintf("E2E-WORKER-%d: inspect the workspace and report one finding", i),
						"title":     fmt.Sprintf("worker %d", i),
						"lifecycle": "worker",
						"envelope":  "read",
						"group":     "audit",
					})
					calls = append(calls, e2eCall{name: "conversation_spawn", args: string(args)})
				}
				return scriptAnswer{toolCalls: calls}
			}
			// The post-spawn request: hold the parent turn open until every
			// worker's final answer has been served, so the settlements land
			// while the parent is provably busy and must drain from the
			// durable queue afterwards.
			return scriptAnswer{content: "fan-out dispatched; awaiting settlements.", gate: workersDone}
		case "E2E-WORKER-1":
			if stage == 1 {
				return scriptAnswer{toolCalls: []e2eCall{{name: "read_file", args: `{"path":"notes.txt"}`}}}
			}
			return scriptAnswer{content: "worker one finding: notes.txt says the deploy is green."}
		case "E2E-WORKER-2":
			return scriptAnswer{content: "worker two finding: no drift detected."}
		case "E2E-WORKER-3":
			if stage == 1 {
				// A mutating call from inside the read envelope: the turn
				// must refuse it and the refusal must reach the transcript.
				return scriptAnswer{toolCalls: []e2eCall{{name: "write_file", args: `{"path":"evil.txt","content":"x"}`}}}
			}
			if stage == 2 {
				return scriptAnswer{toolCalls: []e2eCall{{name: "conversation_list", args: `{}`}}}
			}
			return scriptAnswer{content: "worker three finding: write_file was refused; room list read fine."}
		}
		return scriptAnswer{content: "unhandled e2e request."}
	}

	fx := newWorkerE2E(t, appcontrol.WorkerCaps{MaxConcurrent: 3, MaxPerTurn: 4}, func(marker, userText string, stage int, tools []string) scriptAnswer {
		ans := script(marker, userText, stage, tools)
		// Count each worker's terminal answer — the moment its closing
		// text is served — so the parent's gate opens exactly when all
		// three workers are done, not when their turns are merely admitted.
		isWorkerFinal := len(ans.toolCalls) == 0 &&
			(marker == "E2E-WORKER-1" && stage >= 2 ||
				marker == "E2E-WORKER-2" && stage == 1 ||
				marker == "E2E-WORKER-3" && stage >= 3)
		if isWorkerFinal {
			finMu.Lock()
			servedFinals++
			n := servedFinals
			finMu.Unlock()
			if n == 3 {
				doneOnce.Do(func() { close(workersDone) })
			}
		}
		return ans
	})

	if err := os.WriteFile(filepath.Join(fx.base, "ws", "notes.txt"), []byte("deploy is green\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fx.send("c_e2eparent", "E2E-FANOUT: spawn three read workers to inspect the workspace")

	// The parent turn is over the moment its own answer lands; the three
	// settlements were accepted while it was busy and drain afterwards —
	// bounded wait on real state, not a sleep.
	waitFor(t, "three worker settlements in the parent", func() bool {
		return len(settlementLines(fx.history("c_e2eparent"))) == 3
	})
	parentHistory := fx.history("c_e2eparent")
	settled := settlementLines(parentHistory)
	seen := map[string]bool{}
	for _, line := range settled {
		if !strings.Contains(line, "lifecycle worker") || !strings.Contains(line, "settled: completed") {
			t.Fatalf("settlement line malformed: %q", line)
		}
		if seen[line] {
			t.Fatalf("duplicate settlement delivered: %q", line)
		}
		seen[line] = true
	}
	for _, want := range []string{"worker one finding", "worker two finding", "worker three finding"} {
		if !strings.Contains(parentHistory, want) {
			t.Fatalf("parent history lacks worker closing %q:\n%s", want, parentHistory)
		}
	}

	// Exactly three worker rooms exist under the parent, all read-envelope.
	infos, err := fx.convs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	workers := 0
	workerByTitle := map[string]string{}
	for _, info := range infos {
		if info.WorkerOf == "c_e2eparent" {
			workers++
			if info.WorkerEnvelope != enum.WorkerEnvelopeRead {
				t.Fatalf("worker %s envelope = %q", info.ID, info.WorkerEnvelope)
			}
			workerByTitle[info.Title] = info.ID
		}
	}
	if workers != 3 {
		t.Fatalf("worker rooms under parent = %d, want 3", workers)
	}

	// The write_file refusal is visible in the offending worker's own
	// transcript, and its read tools still worked.
	w3History := fx.history(workerByTitle["worker 3"])
	if !strings.Contains(w3History, "write_file") ||
		(!strings.Contains(strings.ToLower(w3History), "refus") && !strings.Contains(w3History, "envelope")) {
		t.Fatalf("worker-3 transcript lacks the visible write_file refusal:\n%s", w3History)
	}

	// Wire-level tool purity: every request a worker room made offered only
	// read tools — no write_file, no spawn/send, no board writes.
	for _, marker := range []string{"E2E-WORKER-1", "E2E-WORKER-2", "E2E-WORKER-3"} {
		sets := fx.toolsetsFor(marker)
		if len(sets) == 0 {
			t.Fatalf("no provider requests recorded for %s", marker)
		}
		for _, names := range sets {
			for _, n := range names {
				switch n {
				case "write_file", "apply_patch", "exec", "conversation_spawn", "conversation_send",
					"conversation_delete", "memory_save", "skill_manage", "generate_image",
					"generate_video", "generate_speech", "browser_click", "browser_type",
					"browser_navigate", "board_create", "board_update", "board_comment",
					"board_assign", "board_archive":
					t.Fatalf("worker tool list contains mutating tool %q (marker %s)", n, marker)
				}
				if strings.HasPrefix(n, "board_") && n != "board_list" && n != "board_get" && n != "board_search" {
					t.Fatalf("worker offered board write tool %q", n)
				}
			}
		}
	}
	// The parent's own requests DID carry the mutating surface — the
	// envelope filtered the worker, not the catalog.
	var parentSawSpawn bool
	for _, names := range fx.toolsetsFor("E2E-FANOUT") {
		for _, n := range names {
			if n == "conversation_spawn" {
				parentSawSpawn = true
			}
		}
	}
	if !parentSawSpawn {
		t.Fatal("parent tool list lacks conversation_spawn — catalog not wired")
	}

	// Forced double-settle: the hook already fired once per turn end; an
	// explicit repeat must not deliver a second settlement input.
	fx.control.WorkerSettled(workerByTitle["worker 1"], nil, false)
	time.Sleep(300 * time.Millisecond)
	parentHistory = fx.history("c_e2eparent")
	if got := len(settlementLines(parentHistory)); got != 3 {
		t.Fatalf("settlements after forced double-settle = %d, want still 3", got)
	}

	if dir := os.Getenv("WORKER_E2E_ARTIFACT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		bodies, toolsets, texts := fx.rec.snapshot()
		var b strings.Builder
		b.WriteString("== parent transcript ==\n" + parentHistory + "\n")
		b.WriteString("== worker-3 transcript (write_file refusal) ==\n" + w3History + "\n")
		b.WriteString("== captured provider requests ==\n")
		for i := range bodies {
			fmt.Fprintf(&b, "--- request %d tools=%v\nuser=%q\n%s\n", i, toolsets[i], texts[i], bodies[i])
		}
		path := filepath.Join(dir, "worker-e2e-fanout.txt")
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("evidence artifact: %s", path)
	}
}

func TestWorkerCapsEndToEnd(t *testing.T) {
	release := make(chan struct{})
	spawnCalls := func(n int) []e2eCall {
		var calls []e2eCall
		for i := range n {
			args, _ := json.Marshal(map[string]any{
				"prompt":    fmt.Sprintf("E2E-CAPW-%d: hold until released then report", i+1),
				"lifecycle": "worker",
				"envelope":  "read",
			})
			calls = append(calls, e2eCall{name: "conversation_spawn", args: string(args)})
		}
		return calls
	}
	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		switch marker {
		case "settled:":
			return scriptAnswer{content: "caps parent acknowledged."}
		case "E2E-CAPS-A":
			if stage == 1 {
				return scriptAnswer{toolCalls: spawnCalls(3)}
			}
			return scriptAnswer{content: "caps turn A done."}
		case "E2E-CAPS-B":
			if stage == 1 {
				return scriptAnswer{toolCalls: spawnCalls(2)}
			}
			return scriptAnswer{content: "caps turn B done."}
		case "E2E-CAPW-1", "E2E-CAPW-2", "E2E-CAPW-3":
			return scriptAnswer{content: "cap worker reporting in.", gate: release}
		}
		return scriptAnswer{content: "unhandled caps request."}
	}

	// Concurrent 3 / per-turn 2: turn A's third spawn hits the per-turn
	// cap; turn B — a fresh turn budget — admits one more worker into the
	// now-full concurrent cap and its second spawn is refused there.
	fx := newWorkerE2E(t, appcontrol.WorkerCaps{MaxConcurrent: 3, MaxPerTurn: 2}, script)

	before, err := fx.convs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fx.send("c_capsparent", "E2E-CAPS-A: spawn three workers")
	fx.send("c_capsparent", "E2E-CAPS-B: spawn two more workers")

	historyAB := fx.history("c_capsparent")
	if !strings.Contains(historyAB, "workers.max_per_turn") {
		t.Fatalf("caps transcript lacks the per-turn cap refusal:\n%s", historyAB)
	}
	if !strings.Contains(historyAB, "workers.max_concurrent") {
		t.Fatalf("caps transcript lacks the concurrent cap refusal:\n%s", historyAB)
	}

	after, err := fx.convs.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Three workers admitted (two in turn A, one in turn B); three
	// refusals created nothing.
	if got := len(after) - len(before); got != 4 {
		t.Fatalf("rooms created = %d, want 4 (parent + 3 workers)", got)
	}
	live := 0
	for _, info := range after {
		if info.WorkerOf == "c_capsparent" {
			live++
		}
	}
	if live != 3 {
		t.Fatalf("worker rooms under caps parent = %d, want 3", live)
	}

	close(release)
	// Let the gated workers finish and settle; the parent drains them.
	waitFor(t, "cap workers to settle", func() bool {
		return len(settlementLines(fx.history("c_capsparent"))) == 3
	})
}

func TestWorkerRestartSettlesOnce(t *testing.T) {
	release := make(chan struct{})
	askedCh := make(chan struct{})
	var askedOnce sync.Once
	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		switch marker {
		case "settled:":
			return scriptAnswer{content: "restart parent acknowledged."}
		case "E2E-RESTART-WORKER":
			askedOnce.Do(func() { close(askedCh) })
			return scriptAnswer{content: "restart worker final report.", gate: release}
		case "E2E-RESTART":
			if stage == 1 {
				args, _ := json.Marshal(map[string]any{
					"prompt":    "E2E-RESTART-WORKER: produce the restart report",
					"lifecycle": "worker",
					"envelope":  "read",
				})
				return scriptAnswer{toolCalls: []e2eCall{{name: "conversation_spawn", args: string(args)}}}
			}
			return scriptAnswer{content: "restart parent dispatched."}
		}
		return scriptAnswer{content: "unhandled restart request."}
	}

	fx := newWorkerE2E(t, appcontrol.WorkerCaps{MaxConcurrent: 3, MaxPerTurn: 4}, script)

	parentDone := make(chan error, 1)
	go func() {
		_, err := fx.app.Send(context.Background(), "c_restartparent", fx.prov.ID(), fx.model.ID(),
			"E2E-RESTART: spawn one worker that will be interrupted", nil, appjob.SendOptions{}, nil)
		parentDone <- err
	}()

	// Real state, not a sleep: the worker's first provider request has
	// arrived, so its turn is in flight when the "server" goes down.
	select {
	case <-askedCh:
	case <-time.After(60 * time.Second):
		t.Fatal("worker turn never reached the provider")
	}
	select {
	case err := <-parentDone:
		if err != nil {
			t.Fatalf("parent send: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("parent turn did not finish")
	}

	// Simulate the restart: shut the stack down with the worker turn
	// still blocked inside the provider call, then rebuild every piece on
	// the same storage.
	if err := fx.app.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	fx.hub.Shutdown()

	base := fx.base
	convs := repoconversation.NewConversationRepository(filepath.Join(base, "conversations"))
	db, err := store.Open(context.Background(), filepath.Join(base, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	uploads, err := repoupload.New(filepath.Join(base, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	secrets2, err := reposecret.New(filepath.Join(base, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets2.Close() })
	providers := repoprovider.NewProviderRepository(filepath.Join(base, "providers"), secrets2)

	// The provider survives the restart — it is the outside world.
	svc := textcompletion.New(coretext.Options{Client: fx.srv.Client()})
	driver := appjob.EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(),
		DefaultRoot:    filepath.Join(base, "ws"),
		Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		Tools:          map[string]dservice.Tool{},
	}
	cfg := config.Config{}
	cfg.Conversation.AutoContinue = true
	app2 := appconversation.New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: driver},
		cfg, repoconfig.NewLocal(), filepath.Join(base, "config.json"), nil, nil,
		appconversation.WithInputs(repoinputqueue.New(db)), appconversation.WithCredentials(testCredentials{}))
	t.Cleanup(func() { _ = app2.Shutdown(context.Background()) })
	hub2 := wsconv.NewHub(context.Background(), app2)
	control2 := appcontrol.New(context.Background(), app2, hub2, app2, app2, app2, uploads,
		nil, nil, nil, nil, slog.Default(), nil, nil, appcontrol.WorkerCaps{MaxConcurrent: 3, MaxPerTurn: 4})
	control2.UseWorkerDefault(func() (appcontrol.WorkerDefault, error) {
		return appcontrol.WorkerDefault{Provider: fx.prov.ID(), Model: fx.model.ID()}, nil
	})
	boardApp2 := appboard.New(repoboard.New(db), app2, uploads, control2, appboard.Options{Log: slog.Default(), Spawner: control2})
	pool2 := toolmcp.NewPool()
	t.Cleanup(pool2.Close)
	catalogs2 := []deliverymcp.Catalog{deliverymcp.Conversation(control2), deliverymcp.Board(boardApp2, control2.ReadAttachment)}
	writeTool, err := toolfile.NewFileWriteTool(driver.WorkspaceStore, driver.DefaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools[writeTool.Schema().Name()] = writeTool
	readTool, err := toolfile.NewFileReadTool(driver.WorkspaceStore, driver.DefaultRoot, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools[readTool.Schema().Name()] = readTool
	if err := registerBuiltinMCPTools(context.Background(), catalogs2, pool2, nil, driver.Tools); err != nil {
		t.Fatal(err)
	}
	hub2.OnFinished(func(convID, _ string, origin valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
		control2.TurnEnded(convID, err)
		control2.WorkerSettled(convID, err, origin.Kind == enum.TurnOriginContinue)
	})
	wireLiveSurface(app2, hub2)

	// Boot sweep: the interrupted worker room resumes on its durable
	// input, asks the provider again, and this time the gate is open.
	// InputSweep follows it, the same order serve.go boots in.
	app2.ContinueSweep(context.Background())
	app2.InputSweep(context.Background())
	close(release)

	// The worker room's id, for the failure dump below.
	var workerID string
	infos2, _ := convs.List(context.Background())
	for _, info := range infos2 {
		if info.WorkerOf == "c_restartparent" {
			workerID = info.ID
		}
	}

	deadline := time.Now().Add(60 * time.Second)
	settled := false
	for time.Now().Before(deadline) {
		if len(settlementLines(roomHistory(t, convs, "c_restartparent"))) == 1 {
			settled = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !settled {
		for _, info := range infos2 {
			if info.WorkerOf == "c_restartparent" || info.ID == "c_restartparent" {
				t.Logf("room %s interruption=%+v autoContinue=%v", info.ID, info.Interruption, info.AutoContinue)
				t.Logf("history:\n%s", roomHistory(t, convs, info.ID))
			}
		}
		_, toolsets, texts := fx.rec.snapshot()
		for i, tx := range texts {
			t.Logf("provider request %d tools=%d user=%q", i, len(toolsets[i]), tx)
		}
		t.Logf("worker continuing=%v", app2.Continuing(workerID))
		t.Logf("worker history after resume:\n%s", roomHistory(t, convs, workerID))
		t.Fatal("timed out waiting for restart settlement")
	}

	// And exactly once: the settlement input id dedupes any repeat.
	h := roomHistory(t, convs, "c_restartparent")
	if got := len(settlementLines(h)); got != 1 {
		t.Fatalf("restart settlements = %d, want exactly 1", got)
	}
	if !strings.Contains(h, "restart worker final report") {
		t.Fatalf("parent never received the worker's closing text:\n%s", h)
	}
}

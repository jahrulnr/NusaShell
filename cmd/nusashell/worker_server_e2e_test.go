package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// workerServerFixture drives the worker path through the shipping
// binary: a real `nusashell serve` process on a temp storage dir, a
// provider seeded through `nusashell provider add`, rooms written through
// the conversation repository, owner turns accepted through
// POST /api/conversations/:id/inputs, transcripts read back through the
// export route, and restarts performed by killing the process. The only
// fake is the provider's brain — the scripted httptest endpoint the
// in-process fixture shares.
type workerServerFixture struct {
	t        *testing.T
	base     string
	storage  string
	home     string
	config   string
	bin      string
	port     int
	url      string
	proc     *exec.Cmd
	starts   int
	provider *httptest.Server
	rec      *e2eRecorder
	client   *http.Client
	artDir   string
}

var workerServerBin = struct {
	once sync.Once
	path string
	err  error
}{}

func workerServerBinary(t *testing.T) string {
	t.Helper()
	workerServerBin.once.Do(func() {
		dir, err := os.MkdirTemp("", "worker-server-e2e-")
		if err != nil {
			workerServerBin.err = err
			return
		}
		suffix := ""
		if goruntime.GOOS == "windows" {
			suffix = ".exe"
		}
		workerServerBin.path = filepath.Join(dir, "nusashell"+suffix)
		repo, err := filepath.Abs("../..")
		if err != nil {
			workerServerBin.err = err
			return
		}
		cmd := exec.Command("go", "build", "-o", workerServerBin.path, "./cmd/nusashell")
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			workerServerBin.err = fmt.Errorf("go build ./cmd/nusashell: %v\n%s", err, out)
		}
	})
	if workerServerBin.err != nil {
		t.Fatal(workerServerBin.err)
	}
	return workerServerBin.path
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// newWorkerServerFixture builds the temp storage, writes the config,
// registers the scripted provider through the real CLI, and boots
// `nusashell serve`. perTurn/concurrent become the room's worker caps —
// config is read at start, so restart() picks up a rewrite.
func newWorkerServerFixture(t *testing.T, perTurn, concurrent int, script func(marker, userText string, stage int, tools []string) scriptAnswer) *workerServerFixture {
	t.Helper()
	return newWorkerServerFixtureMode(t, perTurn, concurrent, false, script)
}

// newStreamingWorkerServerFixture is the same real-server fixture with the
// provider registered in streaming mode, so a crash test can cut the process
// after client-visible deltas but before the provider's terminal chunk.
func newStreamingWorkerServerFixture(t *testing.T, perTurn, concurrent int, script func(marker, userText string, stage int, tools []string) scriptAnswer) *workerServerFixture {
	t.Helper()
	return newWorkerServerFixtureMode(t, perTurn, concurrent, true, script)
}

func newWorkerServerFixtureMode(t *testing.T, perTurn, concurrent int, streaming bool, script func(marker, userText string, stage int, tools []string) scriptAnswer) *workerServerFixture {
	t.Helper()
	f := &workerServerFixture{t: t, rec: &e2eRecorder{}}
	// The storage lease refuses tmpfs, so the fixture cannot live under
	// t.TempDir's /tmp — /var/tmp sits on the root filesystem here.
	base, err := os.MkdirTemp("/var/tmp", "nusashell-worker-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	f.base = base
	f.storage = filepath.Join(f.base, "data")
	f.home = filepath.Join(f.base, "home")
	f.config = filepath.Join(f.base, "config.json")
	f.bin = workerServerBinary(t)
	f.port = freePort(t)
	f.url = fmt.Sprintf("http://127.0.0.1:%d", f.port)
	f.client = &http.Client{Timeout: 15 * time.Second}
	f.artDir = os.Getenv("WORKER_E2E_ARTIFACT_DIR")
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	f.provider = httptest.NewServer(workerE2EProvider(f.rec, script))
	t.Cleanup(f.provider.Close)
	f.writeConfig(perTurn, concurrent, true)
	f.addProvider(streaming)
	f.start()
	t.Cleanup(f.stop)
	return f
}

func (f *workerServerFixture) env() []string {
	return append(os.Environ(),
		"CONFIG_PATH="+f.config,
		"HOME="+f.home,
	)
}

func (f *workerServerFixture) writeConfig(perTurn, concurrent int, autoContinue bool) {
	cfg := map[string]any{
		"server": map[string]any{
			"port": f.port,
			"bind": "127.0.0.1",
			"auth": "off",
		},
		"storage": map[string]any{"dir": f.storage},
		"conversation": map[string]any{
			"auto_continue":          autoContinue,
			"workers_max_concurrent": concurrent,
			"workers_max_per_turn":   perTurn,
		},
		// The Worker model role a runtime-less worker spawn resolves to —
		// the role serve.go reads live, assigned here to the e2e provider.
		"models": map[string]any{
			"worker": map[string]any{"provider": "gw-e2e", "model": "m1"},
		},
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.config, raw, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// addProvider registers the scripted endpoint through the real CLI —
// the same Boot/storage path an operator's `provider add` takes.
func (f *workerServerFixture) addProvider(streaming bool) {
	args := []string{"provider", "add", "gw-e2e",
		"--style", "completion", "--endpoint", f.provider.URL,
		"--model", "m1", "--name", "e2e"}
	if !streaming {
		args = append(args, "--no-stream")
	}
	args = append(args, "--key", "e2e-key")
	cmd := exec.Command(f.bin, args...)
	cmd.Env = f.env()
	cmd.Dir = f.home
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("provider add: %v\n%s", err, out)
	}
}

// seedRoom writes a provider-bound room straight into the storage the
// server is about to read — the same record the owner UI would create.
func (f *workerServerFixture) seedRoom(convID, workspace string) {
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		f.t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(filepath.Join(f.storage, "conversations"))
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		f.t.Fatal(err)
	}
	conv.SetProviderID("gw-e2e")
	conv.SetModelID("m1")
	conv.SetWorkspace(workspace)
	if err := convs.Save(context.Background(), conv); err != nil {
		f.t.Fatal(err)
	}
}

func (f *workerServerFixture) start() {
	f.starts++
	logDir := f.base
	if f.artDir != "" {
		if err := os.MkdirAll(f.artDir, 0o755); err != nil {
			f.t.Fatal(err)
		}
		logDir = f.artDir
	}
	logPath := filepath.Join(logDir, fmt.Sprintf("server-%d-%d.log", f.port, f.starts))
	logFile, err := os.Create(logPath)
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.Command(f.bin, "serve", "--port", strconv.Itoa(f.port))
	cmd.Env = f.env()
	cmd.Dir = f.home
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		f.t.Fatalf("serve start: %v", err)
	}
	f.t.Cleanup(func() { _ = logFile.Close() })
	f.proc = cmd
	waitFor(f.t, "server ready", func() bool {
		resp, err := f.client.Get(f.url + "/api/conversations")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})
}

// stop is a real shutdown: SIGTERM, the same signal an operator's
// `systemctl stop` or Ctrl-C delivers, then a hard kill only if the
// graceful path wedges.
func (f *workerServerFixture) stop() {
	if f.proc == nil || f.proc.ProcessState != nil {
		return
	}
	_ = f.proc.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- f.proc.Wait() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		_ = f.proc.Process.Kill()
		<-done
	}
	f.proc = nil
}

// kill is the hard-death crash injection: SIGKILL with no shutdown barrier,
// the closest a test can get to power loss or an OOM kill.
func (f *workerServerFixture) kill() {
	if f.proc == nil || f.proc.ProcessState != nil {
		return
	}
	_ = f.proc.Process.Kill()
	_ = f.proc.Wait()
	f.proc = nil
}

func (f *workerServerFixture) apiGet(path string) (int, []byte) {
	f.t.Helper()
	resp, err := f.client.Get(f.url + path)
	if err != nil {
		f.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatalf("GET %s: %v", path, err)
	}
	return resp.StatusCode, raw
}

func (f *workerServerFixture) apiPost(path, body string) (int, []byte) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.url+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.url)
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatalf("POST %s: %v", path, err)
	}
	return resp.StatusCode, raw
}

// send accepts one owner input through the real HTTP boundary — the
// same request the web UI's composer makes.
func (f *workerServerFixture) send(convID, inputID, text string) {
	f.t.Helper()
	body, _ := json.Marshal(map[string]string{"inputId": inputID, "content": text})
	code, raw := f.apiPost("/api/conversations/"+convID+"/inputs", string(body))
	if code/100 != 2 {
		f.t.Fatalf("POST inputs %s: %d %s", convID, code, raw)
	}
}

type workerExportMessage struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	UserType string `json:"userType"`
}

// transcript reads the room's whole history through the export route —
// the same document a client downloads — and renders it as text for the
// settlement scan. raw is the untouched export for artifact evidence.
func (f *workerServerFixture) transcript(convID string) (string, []byte) {
	f.t.Helper()
	code, raw := f.apiGet("/api/conversations/" + convID + "/export")
	if code != http.StatusOK {
		f.t.Fatalf("export %s: %d %s", convID, code, raw)
	}
	var ex struct {
		Messages []workerExportMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &ex); err != nil {
		f.t.Fatalf("export %s decode: %v", convID, err)
	}
	var b strings.Builder
	for _, m := range ex.Messages {
		fmt.Fprintf(&b, "%s(%s): %s\n", m.Role, m.UserType, m.Content)
	}
	return b.String(), raw
}

func (f *workerServerFixture) rooms() []drepo.ConversationInfo {
	f.t.Helper()
	convs := repoconversation.NewConversationRepository(filepath.Join(f.storage, "conversations"))
	infos, err := convs.List(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return infos
}

// settlementInputs reads the durable input queue for this storage: one
// row per accepted settlement input, deduplicated by input_id. This is
// the exactly-once evidence the in-process test could only assert
// through a forced second call.
func (f *workerServerFixture) settlementInputs() []string {
	f.t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(f.storage, "nusashell.db"), migration.Files)
	if err != nil {
		f.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(context.Background(),
		`SELECT input_id FROM input_queue WHERE input_id LIKE 'worker:%:settled' ORDER BY input_id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// toolsetsForMarker returns the recorded provider tool lists for every
// request whose last user message carried marker — the wire-level tool
// surface per room, captured at the scripted provider.
func toolsetsForMarker(rec *e2eRecorder, marker string) [][]string {
	_, toolsets, texts := rec.snapshot()
	var out [][]string
	for i, tx := range texts {
		if strings.Contains(tx, marker) {
			out = append(out, toolsets[i])
		}
	}
	return out
}

func (f *workerServerFixture) dumpArtifacts(name string, transcripts map[string]string) {
	if f.artDir == "" {
		return
	}
	var b strings.Builder
	bodies, toolsets, texts := f.rec.snapshot()
	for i := range bodies {
		fmt.Fprintf(&b, "--- request %d tools=%v\nuser=%q\n%s\n", i, toolsets[i], texts[i], bodies[i])
	}
	for id, tr := range transcripts {
		fmt.Fprintf(&b, "\n== %s transcript ==\n%s\n", id, tr)
	}
	path := filepath.Join(f.artDir, name)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.t.Logf("evidence artifact: %s", path)
}

func workerRoomsOf(infos []drepo.ConversationInfo, parentID string) []drepo.ConversationInfo {
	var out []drepo.ConversationInfo
	for _, info := range infos {
		if info.WorkerOf == parentID {
			out = append(out, info)
		}
	}
	return out
}

func TestWorkerServerFanOutEndToEnd(t *testing.T) {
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
				return scriptAnswer{toolCalls: []e2eCall{{name: "write_file", args: `{"path":"evil.txt","content":"x"}`}}}
			}
			if stage == 2 {
				return scriptAnswer{toolCalls: []e2eCall{{name: "conversation_list", args: `{}`}}}
			}
			return scriptAnswer{content: "worker three finding: write_file was refused; room list read fine."}
		}
		return scriptAnswer{content: "unhandled e2e request."}
	}

	f := newWorkerServerFixture(t, 4, 3, func(marker, userText string, stage int, tools []string) scriptAnswer {
		ans := script(marker, userText, stage, tools)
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

	workspace := filepath.Join(f.base, "ws")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("deploy is green\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := len(f.rooms())
	f.seedRoom("c_srvfanout", workspace)
	f.send("c_srvfanout", "in-fanout-1", "E2E-FANOUT: spawn three read workers to inspect the workspace")

	// The parent finishes first by construction — its post-spawn answer
	// is gated on all three worker finals — so every settlement below
	// was accepted while a turn was live or drained from the durable
	// queue afterwards.
	waitFor(t, "three worker settlements in the parent transcript", func() bool {
		tr, _ := f.transcript("c_srvfanout")
		return len(settlementLines(tr)) == 3
	})
	parentTr, _ := f.transcript("c_srvfanout")
	settled := settlementLines(parentTr)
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
		if !strings.Contains(parentTr, want) {
			t.Fatalf("parent transcript lacks worker closing %q:\n%s", want, parentTr)
		}
	}

	infos := f.rooms()
	if got := len(infos) - before; got != 4 {
		t.Fatalf("rooms created = %d, want 4 (parent + 3 workers)", got)
	}
	workers := workerRoomsOf(infos, "c_srvfanout")
	if len(workers) != 3 {
		t.Fatalf("worker rooms under parent = %d, want 3", len(workers))
	}

	// Durable dedupe: the input queue holds exactly one settlement row
	// per worker — the real boundary's record of exactly-once delivery.
	settleRows := f.settlementInputs()
	if len(settleRows) != 3 {
		t.Fatalf("worker settlement input rows = %v, want 3", settleRows)
	}
	workerIDs := map[string]bool{}
	for _, w := range workers {
		workerIDs[w.ID] = true
	}
	for _, id := range settleRows {
		wid := strings.TrimSuffix(strings.TrimPrefix(id, "worker:"), ":settled")
		if !workerIDs[wid] {
			t.Fatalf("settlement input %q names no worker room of this parent", id)
		}
	}

	// Wire purity: every request a worker room made offered only the
	// read surface — no mutating tool name reached its tools array.
	for _, marker := range []string{"E2E-WORKER-1", "E2E-WORKER-2", "E2E-WORKER-3"} {
		for _, set := range toolsetsForMarker(f.rec, marker) {
			for _, name := range set {
				switch name {
				case "write_file", "apply_patch", "exec", "exec_session", "write_stdin",
					"conversation_spawn", "conversation_send", "conversation_edit",
					"conversation_delete", "board_create", "board_update", "board_comment":
					t.Fatalf("worker request offered mutating tool %q (marker %s): %v", name, marker, set)
				}
			}
		}
	}
	// The parent kept the full surface — conversation_spawn must be there.
	parentSets := toolsetsForMarker(f.rec, "E2E-FANOUT")
	if len(parentSets) == 0 {
		t.Fatal("no provider requests recorded for the parent marker")
	}
	foundSpawn := false
	for _, set := range parentSets {
		for _, name := range set {
			if name == "conversation_spawn" {
				foundSpawn = true
			}
		}
	}
	if !foundSpawn {
		t.Fatalf("parent tool list lacks conversation_spawn: %v", parentSets[0])
	}

	// The read envelope is enforced at execution, not just at listing:
	// worker 3's write_file attempt is refused inside its own transcript.
	var w3raw []byte
	for _, w := range workers {
		_, raw := f.transcript(w.ID)
		if strings.Contains(string(raw), "write_file") {
			w3raw = raw
		}
	}
	if w3raw == nil {
		t.Fatal("no worker transcript contains the write_file attempt")
	}
	if !strings.Contains(string(w3raw), "tool not permitted") {
		t.Fatalf("worker write_file refusal missing from transcript:\n%s", w3raw)
	}

	transcripts := map[string]string{"c_srvfanout": parentTr}
	for _, w := range workers {
		tr, _ := f.transcript(w.ID)
		transcripts[w.ID] = tr
	}
	f.dumpArtifacts("worker-server-fanout.txt", transcripts)
}

func TestWorkerServerCapsEndToEnd(t *testing.T) {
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

	// Concurrent 3 / per-turn 2 through the real config file: turn A's
	// third spawn hits the per-turn cap; turn B — a fresh turn budget —
	// admits one more worker into the now-full concurrent cap and its
	// second spawn is refused there.
	f := newWorkerServerFixture(t, 2, 3, script)
	workspace := filepath.Join(f.base, "ws")
	before := len(f.rooms())
	f.seedRoom("c_srvcaps", workspace)

	f.send("c_srvcaps", "in-caps-a", "E2E-CAPS-A: spawn three workers")
	f.send("c_srvcaps", "in-caps-b", "E2E-CAPS-B: spawn two more workers")

	// Cap refusals land as tool results — they live in the export's
	// parts, so the raw document is the honest place to look.
	waitFor(t, "both cap refusals in the parent export", func() bool {
		_, raw := f.transcript("c_srvcaps")
		return strings.Contains(string(raw), "workers.max_per_turn") &&
			strings.Contains(string(raw), "workers.max_concurrent")
	})

	infos := f.rooms()
	if got := len(infos) - before; got != 4 {
		t.Fatalf("rooms created = %d, want 4 (parent + 3 workers)", got)
	}
	if live := len(workerRoomsOf(infos, "c_srvcaps")); live != 3 {
		t.Fatalf("worker rooms under caps parent = %d, want 3", live)
	}

	close(release)
	waitFor(t, "cap workers to settle", func() bool {
		tr, _ := f.transcript("c_srvcaps")
		return len(settlementLines(tr)) == 3
	})
	tr, _ := f.transcript("c_srvcaps")
	f.dumpArtifacts("worker-server-caps.txt", map[string]string{"c_srvcaps": tr})
}

func TestWorkerServerRestartSettlesOnce(t *testing.T) {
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

	f := newWorkerServerFixture(t, 4, 3, script)
	workspace := filepath.Join(f.base, "ws")
	f.seedRoom("c_srvrstart", workspace)

	f.send("c_srvrstart", "in-restart-1", "E2E-RESTART: spawn one worker that will be interrupted")

	// Real state, not a sleep: the worker's provider request has arrived,
	// so its turn is in flight inside the server process when SIGTERM
	// lands, and the parent has already answered.
	select {
	case <-askedCh:
	case <-time.After(60 * time.Second):
		t.Fatal("worker turn never reached the provider")
	}
	waitFor(t, "parent dispatched before shutdown", func() bool {
		tr, _ := f.transcript("c_srvrstart")
		return strings.Contains(tr, "restart parent dispatched")
	})

	f.stop()
	close(release)
	f.start()

	// The boot sweep resumes the interrupted worker; its completion must
	// settle the parent exactly once — a premature "cancelled" settlement
	// at shutdown would show up here as a second or wrong-outcome line.
	waitForDetail(t, "exactly one settlement after restart", func() bool {
		tr, _ := f.transcript("c_srvrstart")
		return len(settlementLines(tr)) == 1
	}, func() string {
		tr, _ := f.transcript("c_srvrstart")
		lines := settlementLines(tr)
		tail := tr
		if len(tail) > 600 {
			tail = tail[len(tail)-600:]
		}
		infos := f.rooms()
		var workers []string
		for _, info := range infos {
			if info.WorkerOf == "c_srvrstart" {
				workers = append(workers, info.ID+" terminal="+info.Terminal)
			}
		}
		return fmt.Sprintf("settlement lines = %d %q; worker rooms = %v; transcript tail = %q", len(lines), lines, workers, tail)
	})
	tr, _ := f.transcript("c_srvrstart")
	lines := settlementLines(tr)
	if !strings.Contains(lines[0], "settled: completed") {
		t.Fatalf("post-restart settlement outcome wrong: %q", lines[0])
	}
	if strings.Contains(tr, "settled: cancelled") {
		t.Fatalf("a cancelled settlement leaked into the parent transcript:\n%s", tr)
	}
	if !strings.Contains(tr, "restart worker final report") {
		t.Fatalf("parent transcript lacks the resumed worker's closing:\n%s", tr)
	}

	workers := workerRoomsOf(f.rooms(), "c_srvrstart")
	if len(workers) != 1 {
		t.Fatalf("worker rooms under restart parent = %d, want 1", len(workers))
	}
	wtr, wraw := f.transcript(workers[0].ID)
	if !strings.Contains(string(wraw), "restart worker final report") {
		t.Fatalf("worker transcript lacks its final report:\n%s", wtr)
	}
	f.dumpArtifacts("worker-server-restart.txt", map[string]string{
		"c_srvrstart": tr,
		workers[0].ID: wtr,
	})
}

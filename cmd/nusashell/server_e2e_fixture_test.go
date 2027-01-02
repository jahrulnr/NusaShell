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
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// serverFixture drives the shipped binary: a real `nusashell serve` process
// on a temp storage dir, a provider seeded through `nusashell provider add`,
// rooms written through the conversation repository, owner turns accepted
// through POST /api/conversations/:id/inputs, transcripts read back through
// the export route, and restarts performed by killing the process. The only
// fake is the provider's brain — the scripted httptest endpoint the
// in-process fixtures share.
type serverFixture struct {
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
}

var serverBin = struct {
	once sync.Once
	path string
	err  error
}{}

func serverBinary(t *testing.T) string {
	t.Helper()
	serverBin.once.Do(func() {
		dir, err := os.MkdirTemp("", "server-e2e-")
		if err != nil {
			serverBin.err = err
			return
		}
		suffix := ""
		if goruntime.GOOS == "windows" {
			suffix = ".exe"
		}
		serverBin.path = filepath.Join(dir, "nusashell"+suffix)
		repo, err := filepath.Abs("../..")
		if err != nil {
			serverBin.err = err
			return
		}
		cmd := exec.Command("go", "build", "-o", serverBin.path, "./cmd/nusashell")
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			serverBin.err = fmt.Errorf("go build ./cmd/nusashell: %v\n%s", err, out)
		}
	})
	if serverBin.err != nil {
		t.Fatal(serverBin.err)
	}
	return serverBin.path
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

// newServerFixture builds the temp storage, writes the config, registers
// the scripted provider through the real CLI, and boots `nusashell serve`.
func newServerFixture(t *testing.T, script func(marker, userText string, stage int, tools []string) scriptAnswer) *serverFixture {
	t.Helper()
	return newServerFixtureMode(t, false, script)
}

// newStreamingServerFixture is the same real-server fixture with the
// provider registered in streaming mode, so a crash test can cut the process
// after client-visible deltas but before the provider's terminal chunk.
func newStreamingServerFixture(t *testing.T, script func(marker, userText string, stage int, tools []string) scriptAnswer) *serverFixture {
	t.Helper()
	return newServerFixtureMode(t, true, script)
}

func newServerFixtureMode(t *testing.T, streaming bool, script func(marker, userText string, stage int, tools []string) scriptAnswer) *serverFixture {
	t.Helper()
	f := &serverFixture{t: t, rec: &e2eRecorder{}}
	f.base = t.TempDir()
	f.storage = filepath.Join(f.base, "data")
	f.home = filepath.Join(f.base, "home")
	f.config = filepath.Join(f.base, "config.json")
	f.bin = serverBinary(t)
	f.port = freePort(t)
	f.url = fmt.Sprintf("http://127.0.0.1:%d", f.port)
	f.client = &http.Client{Timeout: 15 * time.Second}
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	f.provider = httptest.NewServer(e2eProvider(f.rec, script))
	t.Cleanup(f.provider.Close)
	f.writeConfig(true)
	f.addProvider(streaming)
	f.start()
	t.Cleanup(f.stop)
	return f
}

func (f *serverFixture) env() []string {
	return append(os.Environ(),
		"CONFIG_PATH="+f.config,
		"HOME="+f.home,
	)
}

func (f *serverFixture) writeConfig(autoContinue bool) {
	cfg := map[string]any{
		"server": map[string]any{
			"port": f.port,
			"bind": "127.0.0.1",
			"auth": "off",
		},
		"storage": map[string]any{"dir": f.storage},
		// Nothing here runs a skill script, so do not download what it needs.
		"skills": map[string]any{"runtime_prefetch": "off"},
		"conversation": map[string]any{
			"auto_continue": autoContinue,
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
func (f *serverFixture) addProvider(streaming bool) {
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
func (f *serverFixture) seedRoom(convID, workspace string) {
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

func (f *serverFixture) start() {
	f.starts++
	logDir := f.base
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
func (f *serverFixture) stop() {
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
func (f *serverFixture) kill() {
	if f.proc == nil || f.proc.ProcessState != nil {
		return
	}
	_ = f.proc.Process.Kill()
	_ = f.proc.Wait()
	f.proc = nil
}

func (f *serverFixture) apiGet(path string) (int, []byte) {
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

func (f *serverFixture) apiPost(path, body string) (int, []byte) {
	f.t.Helper()
	return f.api(http.MethodPost, path, body)
}

func (f *serverFixture) api(method, path, body string) (int, []byte) {
	f.t.Helper()
	req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.url)
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

// skipWithoutAgents reads path, which starts a local agent, and skips the
// test on a host that cannot run one.
func (f *serverFixture) skipWithoutAgents(path string) {
	f.t.Helper()
	code, raw := f.apiGet(path)
	if code == http.StatusOK {
		return
	}
	log, _ := os.ReadFile(filepath.Join(f.base, fmt.Sprintf("server-%d-%d.log", f.port, f.starts)))
	if strings.Contains(string(log), "workload isolation unavailable") {
		f.t.Skip("this host cannot start local agents")
	}
	f.t.Fatalf("GET %s = %d %s", path, code, raw)
}

// send accepts one owner input through the real HTTP boundary — the
// same request the web UI's composer makes.
func (f *serverFixture) send(convID, inputID, text string) {
	f.t.Helper()
	body, _ := json.Marshal(map[string]string{"inputId": inputID, "content": text})
	code, raw := f.apiPost("/api/conversations/"+convID+"/inputs", string(body))
	if code/100 != 2 {
		f.t.Fatalf("POST inputs %s: %d %s", convID, code, raw)
	}
}

type exportMessage struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	UserType string `json:"userType"`
}

// transcript reads the room's whole history through the export route —
// the same document a client downloads — and renders it as text. raw is the
// untouched export for artifact evidence.
func (f *serverFixture) transcript(convID string) (string, []byte) {
	f.t.Helper()
	code, raw := f.apiGet("/api/conversations/" + convID + "/export")
	if code != http.StatusOK {
		f.t.Fatalf("export %s: %d %s", convID, code, raw)
	}
	var ex struct {
		Messages []exportMessage `json:"messages"`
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

package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// panicHandler dies inside whichever callback the test arms.
type panicHandler struct {
	notifyPanic  bool
	requestPanic bool
}

func (h *panicHandler) OnNotification(string, string, json.RawMessage, uint64) {
	if h.notifyPanic {
		panic("notify boom")
	}
}
func (h *panicHandler) OnRequest(context.Context, string, json.RawMessage) (any, *RPCError) {
	if h.requestPanic {
		panic("request boom")
	}
	return map[string]any{}, nil
}
func (*panicHandler) OnStderr(string) {}
func (*panicHandler) OnExit(error)    {}

func openPanicLog(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { _ = serverlog.ClosePanicFile() })
	if err := serverlog.OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	return filepath.Join(dir, "panic.log")
}

func waitForRecord(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("panic.log never recorded %q:\n%s", want, b)
}

// A panicking agent request is answered with the internal-error response
// it always was — and the panic reaches panic.log under its site.
func TestRequestPanicIsReported(t *testing.T) {
	path := openPanicLog(t)
	p := NewProcess(ProcessConfig{}, &panicHandler{requestPanic: true})
	defer close(p.done)
	p.handleRequest(rpcMessage{ID: json.RawMessage(`7`), Method: "session/request_permission", Params: json.RawMessage(`{"sessionId":"s"}`)})
	waitForRecord(t, path, "acp.Process.handleRequest")
}

// A panicking notification handler is contained by the loop — and the
// panic reaches panic.log under its site.
func TestNotificationPanicIsReported(t *testing.T) {
	path := openPanicLog(t)
	p := NewProcess(ProcessConfig{}, &panicHandler{notifyPanic: true})
	go p.notificationLoop()
	defer func() { close(p.done); <-p.notifDone }()
	p.handleMessage(rpcMessage{Method: "session/update", Params: json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk"}}`)})
	waitForRecord(t, path, "acp.Process.notificationLoop")
}

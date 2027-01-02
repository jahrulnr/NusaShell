package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gorilla "github.com/gorilla/websocket"
)

// streamCrashFrame is the test-side view of one server envelope. Payload
// stays raw because each frame kind carries its own body.
type streamCrashFrame struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

func dialStreamCrashSocket(t *testing.T, f *serverFixture) *gorilla.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/api/ws"
	header := http.Header{"Origin": []string{f.url}}
	conn, resp, err := gorilla.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket dial: %v (status %d)", err, status)
	}
	return conn
}

func sendStreamCrashTurn(t *testing.T, conn *gorilla.Conn, convID, requestID, content string) {
	t.Helper()
	cmd := map[string]any{
		"type":           "turn.send",
		"requestId":      requestID,
		"conversationId": convID,
		"payload": map[string]any{
			"providerId": "gw-e2e",
			"modelId":    "m1",
			"content":    content,
		},
	}
	if err := conn.WriteJSON(cmd); err != nil {
		t.Fatalf("turn.send write: %v", err)
	}
}

// readStreamText collects payload text frames of one kind in wire order.
// It proves what the client actually saw before the kill: recovery is
// judged against these frames, not against what the fake provider wrote.
func readStreamText(t *testing.T, conn *gorilla.Conn, kind string, want int) string {
	t.Helper()
	var out strings.Builder
	frames := 0
	deadline := time.Now().Add(30 * time.Second)
	for frames < want {
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		var fr streamCrashFrame
		if err := conn.ReadJSON(&fr); err != nil {
			t.Fatalf("waiting for %s: %v", kind, err)
		}
		if fr.Type == "error" {
			t.Fatalf("socket error frame: %s %s", fr.Code, fr.Message)
		}
		if fr.Type != kind {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(fr.Payload, &payload); err != nil {
			t.Fatalf("%s payload is not text: %v", kind, err)
		}
		out.WriteString(payload.Text)
		frames++
	}
	return out.String()
}

type streamCrashExportMessage struct {
	Role           string `json:"role"`
	Content        string `json:"content"`
	FinishReason   string `json:"finishReason"`
	InterruptCause string `json:"interruptCause"`
	ToolCalls      []struct {
		ID     string  `json:"id"`
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Output *string `json:"output"`
	} `json:"toolCalls"`
}

func streamCrashExport(t *testing.T, raw []byte) []streamCrashExportMessage {
	t.Helper()
	var ex struct {
		Messages []streamCrashExportMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &ex); err != nil {
		t.Fatalf("export decode: %v", err)
	}
	return ex.Messages
}

// letTheHistoryCatchUp waits out the second that streamed text may still be in
// memory. A kill after it loses nothing the client saw before it.
func letTheHistoryCatchUp() { time.Sleep(1500 * time.Millisecond) }

// requireOneHistory checks that the room holds no second file of its reply.
func requireOneHistory(t *testing.T, f *serverFixture, convID string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.storage, "conversations", convID))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && name != "active.jsonl" && name != "meta.json" && name != "side.json" {
			t.Fatalf("the room keeps %s beside its history", name)
		}
	}
}

// A SIGKILL mid-provider-stream: every delta the owning socket received a
// second earlier is in the history after the next boot, sealed as an
// interrupted reply, and never duplicated by a second boot.
func TestStreamedReplySurvivesHardDeathEndToEnd(t *testing.T) {
	never := make(chan struct{})
	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		if marker == "E2E-STREAM-CRASH" {
			return scriptAnswer{
				streamChunks: []string{"stream-one ", "stream-two ", "stream-three "},
				gate:         never,
			}
		}
		return scriptAnswer{content: "unhandled stream-crash request."}
	}
	f := newStreamingServerFixture(t, script)
	// Auto-continue is orthogonal here: the boot must only materialize the
	// watched partial, not start a second provider call behind the assertion.
	f.writeConfig(false)
	workspace := filepath.Join(f.base, "ws")
	f.seedRoom("c_streamcrash", workspace)

	conn := dialStreamCrashSocket(t, f)
	defer conn.Close()
	sendStreamCrashTurn(t, conn, "c_streamcrash", "req-stream-crash", "E2E-STREAM-CRASH: stream three chunks then hang")
	observed := readStreamText(t, conn, "turn.delta", 2)
	if observed == "" {
		t.Fatal("no client-visible delta observed before crash injection")
	}

	letTheHistoryCatchUp()
	f.kill()
	f.start()

	code, raw := f.apiGet("/api/conversations/c_streamcrash/export")
	if code != http.StatusOK {
		t.Fatalf("export after reboot: %d %s", code, raw)
	}
	msgs := streamCrashExport(t, raw)
	var assistants []streamCrashExportMessage
	for _, m := range msgs {
		if m.Role == "assistant" {
			assistants = append(assistants, m)
		}
	}
	if len(assistants) != 1 {
		t.Fatalf("assistant messages after recovery = %d, want 1: %+v", len(assistants), msgs)
	}
	got := assistants[0]
	if !strings.HasPrefix(got.Content, observed) {
		t.Fatalf("recovered content %q does not include the client-watched prefix %q", got.Content, observed)
	}
	if got.FinishReason != "interrupted" || got.InterruptCause != "died" {
		t.Fatalf("recovered finish/cause = %q/%q, want interrupted/died", got.FinishReason, got.InterruptCause)
	}
	requireOneHistory(t, f, "c_streamcrash")

	// Recovery is idempotent: a second boot finds the canonical id and
	// neither appends a twin nor rewrites the partial.
	f.stop()
	f.start()
	code, raw = f.apiGet("/api/conversations/c_streamcrash/export")
	if code != http.StatusOK {
		t.Fatalf("export after second boot: %d %s", code, raw)
	}
	msgs = streamCrashExport(t, raw)
	count := 0
	for _, m := range msgs {
		if m.Role == "assistant" {
			count++
			if m.Content != got.Content {
				t.Fatalf("second boot rewrote recovered content: first %q, second %q", got.Content, m.Content)
			}
		}
	}
	if count != 1 {
		t.Fatalf("assistant messages after second boot = %d, want 1", count)
	}
}

// A SIGKILL inside a streaming provider tool commits neither the tool's
// final result nor a rerun: boot recovery patches the exact pending call
// with the output chunks the socket watched plus the died marker.
func TestToolPreviewSurvivesHardDeathEndToEnd(t *testing.T) {
	script := func(marker, userText string, stage int, tools []string) scriptAnswer {
		if marker == "E2E-TOOL-CRASH" && stage == 1 {
			return scriptAnswer{toolCalls: []e2eCall{{name: "exec", args: `{"command":"printf 'TOOL-PARTIAL'; sleep 5; printf ' TOOL-TAIL'","timeout_ms":30000}`}}}
		}
		return scriptAnswer{content: "tool crash turn continued unexpectedly."}
	}
	f := newServerFixture(t, script)
	f.writeConfig(false)
	workspace := filepath.Join(f.base, "ws")
	f.seedRoom("c_toolcrash", workspace)

	conn := dialStreamCrashSocket(t, f)
	defer conn.Close()
	sendStreamCrashTurn(t, conn, "c_toolcrash", "req-tool-crash", "E2E-TOOL-CRASH: run the partial-output tool")
	observed := readStreamText(t, conn, "turn.tool_output", 1)
	if !strings.Contains(observed, "TOOL-PARTIAL") {
		t.Fatalf("client watched tool output %q, want TOOL-PARTIAL", observed)
	}

	letTheHistoryCatchUp()
	f.kill()
	f.start()

	code, raw := f.apiGet("/api/conversations/c_toolcrash/export")
	if code != http.StatusOK {
		t.Fatalf("export after reboot: %d %s", code, raw)
	}
	msgs := streamCrashExport(t, raw)
	var call struct {
		ID     string  `json:"id"`
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Output *string `json:"output"`
	}
	assistantCount := 0
	for _, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		assistantCount++
		for _, tc := range m.ToolCalls {
			if tc.Name == "exec" {
				call = tc
			}
		}
	}
	if assistantCount != 1 {
		t.Fatalf("assistant messages after recovery = %d, want 1: %+v", assistantCount, msgs)
	}
	if call.ID == "" || call.Output == nil {
		t.Fatalf("recovered exec call missing or has no output: %+v", call)
	}
	want := observed + "\ninterrupted — nusashell died before this tool finished"
	if *call.Output != want {
		t.Fatalf("recovered tool output = %q, want %q", *call.Output, want)
	}
	if call.Status != "failed" {
		t.Fatalf("recovered exec status = %q, want failed", call.Status)
	}
	if strings.Contains(*call.Output, "TOOL-TAIL") {
		t.Fatalf("tool appears rerun or completed after death: %q", *call.Output)
	}
	requireOneHistory(t, f, "c_toolcrash")

	// A second boot leaves the canonical patch untouched.
	f.stop()
	f.start()
	code, raw = f.apiGet("/api/conversations/c_toolcrash/export")
	if code != http.StatusOK {
		t.Fatalf("export after second boot: %d %s", code, raw)
	}
	for _, m := range streamCrashExport(t, raw) {
		for _, tc := range m.ToolCalls {
			if tc.Name == "exec" {
				if tc.Output == nil || *tc.Output != want {
					t.Fatalf("second boot rewrote tool output: %v", tc.Output)
				}
			}
		}
	}
}

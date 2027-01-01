package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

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
// steer the script. Harness reminders are user-role lines too, but they
// announce standing context — never the turn's input.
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
// longest-prefix collisions ordered so a shorter marker never loses to its
// prefix.
var e2eMarkers = []string{
	"E2E-STREAM-CRASH",
	"E2E-TOOL-CRASH",
	"E2E-EXIT-QUICK", "E2E-EXIT-POLL", "E2E-EXIT-SLOW",
	"E2E-STOP-EXEC", "E2E-STOP-SESSION", "E2E-CRASH",
}

// e2eProvider is the scripted OpenAI-shaped endpoint the fixtures share —
// in-process and real-binary alike. It records every request, keys the
// script on the last user message's marker, counts a stage per marker so a
// tool loop advances one answer per call, and holds a gated answer until the
// script's channel opens or the client goes away.
func e2eProvider(rec *e2eRecorder, script func(marker, userText string, stage int, tools []string) scriptAnswer) http.Handler {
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

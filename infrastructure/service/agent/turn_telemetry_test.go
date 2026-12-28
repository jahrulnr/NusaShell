package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

func telemetryUpdate(t *testing.T, body string) acp.SessionUpdate {
	t.Helper()
	var u acp.SessionUpdate
	if err := json.Unmarshal([]byte(body), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func newTelemetrySink(events *[]event.TurnEvent) *turnSink {
	return newTurnSink(context.Background(), func(ev event.TurnEvent) { *events = append(*events, ev) }, nil)
}

func finishTelemetry(t *testing.T, sink *turnSink, events *[]event.TurnEvent, res acp.PromptResult) valueobject.AgentTurnTelemetry {
	t.Helper()
	if _, err := sink.finish(res, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, ev := range *events {
		if ev.Kind() == enum.TurnEventFinished {
			return ev.AgentTelemetry()
		}
	}
	t.Fatal("finish emitted no finished event")
	return valueobject.AgentTurnTelemetry{}
}

// The wait for the first token is the prompt write to the first agent
// activity. A session info update is not activity; the answer chunk after it
// is.
func TestAgentTelemetryFirstActivitySetsTTFT(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().Add(-60 * time.Millisecond).UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"session_info_update","title":"agent session"}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}`))

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if telemetry.TTFTMS < 50 || telemetry.TTFTMS >= 2000 {
		t.Fatalf("ttft = %dms, want the measured wait (50ms..2s)", telemetry.TTFTMS)
	}
}

// A steer gate delays applying an update, not its arrival: the measured TTFT
// is the stamp taken when the chunk reached the sink, before the release.
func TestAgentTelemetrySteerGateDoesNotDistortTTFT(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().Add(-40 * time.Millisecond).UnixMilli())
	if !sink.gate() {
		t.Fatal("gate refused")
	}
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"held"}}`))
	time.Sleep(150 * time.Millisecond)
	if !sink.release(valueobject.UserInput{Text: "steer"}, nil, true, nil) {
		t.Fatal("release refused a live turn")
	}

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if telemetry.TTFTMS < 10 || telemetry.TTFTMS >= 120 {
		t.Fatalf("ttft = %dms, want arrival before the gate release", telemetry.TTFTMS)
	}
}

// Everything the model wrote feeds the estimate: reasoning, tool input counted
// once however often it is re-sent, and the answer. Tool output, the owner's
// echo, media, and plans are not the model's output.
func TestAgentTelemetryEstimatesWhatTheModelWrote(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().Add(-20 * time.Millisecond).UnixMilli())
	thought, input, answer := "hidden reasoning", `{"file_path":"/tmp/x"}`, "the visible answer the owner reads"
	for _, body := range []string{
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":` + strconv.Quote(thought) + `}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"call-1","title":"Read file","kind":"read","status":"pending","rawInput":{}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-1","rawInput":` + input + `}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-1","status":"in_progress","rawInput":` + input + `}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-1","status":"completed","rawOutput":"tool output"}`,
		`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"the owner's echo"}}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"image","data":"","mimeType":"image/png"}}`,
		`{"sessionUpdate":"plan","entries":[{"content":"Step 1","priority":"high","status":"pending"}]}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":` + strconv.Quote(answer) + `}}`,
	} {
		sink.update(telemetryUpdate(t, body))
	}

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if want := (len(thought) + len(input) + len(answer)) / 4; telemetry.StreamedTokens != want {
		t.Fatalf("streamed tokens = %d, want %d", telemetry.StreamedTokens, want)
	}
}

// The model time is the turn without its local work. Each script replays the
// order real agents send: at is milliseconds after the prompt, and the turn
// ends at 10 s.
func TestAgentTelemetryModelTimeLeavesOutLocalWork(t *testing.T) {
	type step struct {
		at   int64
		body string
	}
	call := func(kind, id, status, input string) string {
		b := `{"sessionUpdate":"` + kind + `","toolCallId":"` + id + `","title":"t"`
		if status != "" {
			b += `,"status":"` + status + `"`
		}
		if input != "" {
			b += `,"rawInput":` + input
		}
		return b + `}`
	}
	text := `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}`
	for _, tc := range []struct {
		name  string
		steps []step
		want  int64
	}{
		{"no tools", []step{{9000, text}}, 10000},
		{"claude streams the input while pending", []step{
			{1000, call("tool_call", "a", "pending", `{}`)},
			{2000, call("tool_call_update", "a", "", `{"c":"sl"}`)},
			{3000, call("tool_call_update", "a", "", `{"c":"sleep"}`)},
			{8000, call("tool_call_update", "a", "completed", "")},
			{9000, text},
		}, 5000},
		{"opencode announces, then runs", []step{
			{1000, call("tool_call", "a", "pending", `{"d":""}`)},
			{2000, call("tool_call_update", "a", "in_progress", `{"c":"sleep"}`)},
			{4000, call("tool_call_update", "a", "in_progress", `{"c":"sleep"}`)},
			{8000, call("tool_call_update", "a", "completed", "")},
		}, 4000},
		{"parallel calls count once", []step{
			{1000, call("tool_call", "a", "in_progress", `{"c":1}`)},
			{2000, call("tool_call", "b", "in_progress", `{"c":2}`)},
			{5000, call("tool_call_update", "a", "completed", "")},
			{7000, call("tool_call_update", "b", "failed", "")},
		}, 4000},
		{"a background call stops counting when the model writes", []step{
			{1000, call("tool_call", "a", "in_progress", `{"c":1}`)},
			{3000, text},
			{9000, text},
		}, 8000},
		{"a call still open at the end", []step{{4000, call("tool_call", "a", "in_progress", `{"c":1}`)}}, 4000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := newTelemetrySink(new([]event.TurnEvent))
			sink.promptedAt = 1_000_000
			for _, s := range tc.steps {
				sink.noteArrivalLocked(telemetryUpdate(t, s.body), sink.promptedAt+s.at)
			}
			if got := sink.modelTimeLocked(sink.promptedAt + 10000); got != tc.want {
				t.Fatalf("model time = %d, want %d", got, tc.want)
			}
		})
	}
}

// The time the owner takes to answer a permission request is not the model's.
func TestAgentTelemetryModelTimeLeavesOutThePermissionWait(t *testing.T) {
	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) },
		func(context.Context, valueobject.ApprovalRequest) (string, error) {
			time.Sleep(200 * time.Millisecond)
			return "ok", nil
		})
	start := time.Now()
	sink.markPrompted(start.UnixMilli())
	sink.permission(context.Background(), acp.PermissionRequest{
		ToolCall: json.RawMessage(`{"toolCallId":"a","title":"run","kind":"execute","rawInput":{"c":1}}`),
		Options:  []acp.PermissionOption{{OptionID: "ok", Name: "Allow", Kind: "allow_once"}},
	})
	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if away := time.Since(start).Milliseconds() - telemetry.ModelMS; away < 190 {
		t.Fatalf("model time = %d, want the 200ms wait left out", telemetry.ModelMS)
	}
}

// A prompt result's usage lands as uncached input whichever layout the agent
// reports. The payloads are what each agent sent for a two-word answer
// (claude-agent-acp 0.101.0, codex-acp 2.14.1, Devin 3000.17.16): the first
// two report uncached input beside the cache counters, Devin an inclusive
// input with its cached subset. Read the wrong way, a disjoint report has
// cache counters above its input and was dropped as zero usage.
func TestAgentUsageReadsEitherCacheLayout(t *testing.T) {
	cases := []struct {
		name                     string
		raw                      string
		input, read, write, outp int
	}{
		{"claude disjoint", `{"inputTokens":2,"outputTokens":4,"cachedReadTokens":9076,"cachedWriteTokens":11465,"totalTokens":20547}`, 2, 9076, 11465, 4},
		{"codex disjoint", `{"totalTokens":18001,"inputTokens":5279,"cachedReadTokens":12672,"cachedWriteTokens":0,"outputTokens":50,"thoughtTokens":43}`, 5279, 12672, 0, 50},
		{"codex disjoint, input above cache", `{"totalTokens":1600,"inputTokens":1000,"cachedReadTokens":500,"outputTokens":100}`, 1000, 500, 0, 100},
		{"devin inclusive", `{"totalTokens":17774,"inputTokens":17746,"outputTokens":28,"cachedReadTokens":10624}`, 7122, 10624, 0, 28},
		{"opencode, thoughts beside output", `{"inputTokens":15492,"outputTokens":420,"totalTokens":34365,"thoughtTokens":789,"cachedReadTokens":17664}`, 15492, 17664, 0, 1209},
		{"no total, input below cache", `{"inputTokens":3,"outputTokens":7,"cachedReadTokens":4000}`, 3, 4000, 0, 7},
		{"no total, inclusive", `{"inputTokens":5000,"outputTokens":7,"cachedReadTokens":4000}`, 1000, 4000, 0, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var events []event.TurnEvent
			sink := newTelemetrySink(&events)
			finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn", Usage: json.RawMessage(tc.raw)})
			var got valueobject.Usage
			for _, ev := range events {
				if ev.Kind() == enum.TurnEventFinished {
					got = ev.Usage()
				}
			}
			if got.InputTokens() != tc.input || got.CacheReadTokens() != tc.read || got.CacheWriteTokens() != tc.write || got.OutputTokens() != tc.outp {
				t.Fatalf("usage = in %d read %d write %d out %d, want in %d read %d write %d out %d",
					got.InputTokens(), got.CacheReadTokens(), got.CacheWriteTokens(), got.OutputTokens(),
					tc.input, tc.read, tc.write, tc.outp)
			}
		})
	}
}

// ACP v2 whole-message updates upsert by message id: the latest text replaces
// the earlier content instead of appending to the estimate.
func TestAgentTelemetryV2UpsertReplacesText(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().Add(-20 * time.Millisecond).UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"aaaaaaaaaa"}]}`))
	latest := "bbbbbbbb"
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":`+strconv.Quote(latest)+`}]}`))

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if want := len(latest) / 4; telemetry.StreamedTokens != want {
		t.Fatalf("output estimate = %d, want latest upsert only %d", telemetry.StreamedTokens, want)
	}
}

// The prompt result's _meta.quota.model_usage names the model that served
// the turn; the finished event's telemetry carries it for the row.
func TestAgentTelemetryServedModel(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.askedModel = "opus"
	res := acp.PromptResult{
		StopReason: "end_turn",
		Meta:       json.RawMessage(`{"quota":{"model_usage":[{"model":"claude-opus-5-6[1m]","token_count":{"totalTokens":1234}}]}}`),
	}
	telemetry := finishTelemetry(t, sink, &events, res)
	if telemetry.Model != "claude-opus-5-6" {
		t.Fatalf("telemetry model = %q, want claude-opus-5-6", telemetry.Model)
	}
}

// Anything that arrived before the prompt write belongs to session setup, not
// this prompt's wait or answer.
func TestAgentTelemetryBeforePromptMeasuresNothing(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"before the prompt"}}`))
	sink.markPrompted(time.Now().UnixMilli())

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if telemetry.TTFTMS != 0 || telemetry.StreamedTokens != 0 {
		t.Fatalf("pre-prompt telemetry = %+v, want zero", telemetry)
	}
}

func TestAgentUsageReturnsRawWhenNormalizationRejects(t *testing.T) {
	u, raw := usage(json.RawMessage(`{"inputTokens":-1,"outputTokens":2,"totalTokens":1}`))
	if u != (valueobject.Usage{}) {
		t.Fatalf("invalid normalized usage = %+v, want zero", u)
	}
	if raw.Input == nil || *raw.Input != -1 || raw.Output == nil || *raw.Output != 2 || raw.Total == nil || *raw.Total != 1 {
		t.Fatalf("raw usage did not survive normalization rejection: %+v", raw)
	}
}

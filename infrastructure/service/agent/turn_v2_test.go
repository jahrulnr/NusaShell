package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

func v2FinishMessage(t *testing.T, sink *turnSink) *entity.Message {
	t.Helper()
	msg, err := sink.finish(acp.PromptResult{StopReason: "end_turn"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if msg == nil {
		t.Fatal("finish returned no message")
	}
	return msg
}

func v2EventTexts(events []event.TurnEvent, kind enum.TurnEventKind) []string {
	var out []string
	for _, ev := range events {
		if ev.Kind() == kind {
			out = append(out, ev.Delta())
		}
	}
	return out
}

func v2PartsOfKind(msg *entity.Message, kind string) []entity.MessagePart {
	var out []entity.MessagePart
	for _, p := range msg.Parts() {
		if p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

func TestAgentV2WholeMessageReachesTheReply(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	text := "A whole message arrives in one update."
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"A whole message arrives in one update."}]}`))

	msg := v2FinishMessage(t, sink)
	if msg.Content() != text {
		t.Fatalf("content = %q, want %q", msg.Content(), text)
	}
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 1 || parts[0].Text != text {
		t.Fatalf("text parts = %+v, want one part %q", parts, text)
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); !slices.Equal(deltas, []string{text}) {
		t.Fatalf("deltas = %q, want [%q]", deltas, text)
	}
}

func TestAgentV2LongerWholeMessageReplacesTheEarlierOne(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"one"}]}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"one and two"}]}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 1 || parts[0].Text != "one and two" {
		t.Fatalf("text parts = %+v, want one part %q", parts, "one and two")
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); !slices.Equal(deltas, []string{"one", " and two"}) {
		t.Fatalf("deltas = %q, want %q", deltas, []string{"one", " and two"})
	}
}

func TestAgentV2ShorterWholeMessageKeepsStoredTextAndSendsNothing(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"a long first answer"}]}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"short"}]}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 1 || parts[0].Text != "short" {
		t.Fatalf("text parts = %+v, want one part %q", parts, "short")
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); !slices.Equal(deltas, []string{"a long first answer"}) {
		t.Fatalf("deltas = %q, want only the first text", deltas)
	}
}

func TestAgentV2ChunksThenWholeMessageKeepOnePart(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"A"}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"B"}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"CD"}]}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 1 || parts[0].Text != "CD" {
		t.Fatalf("text parts = %+v, want one part %q", parts, "CD")
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); !slices.Equal(deltas, []string{"A", "B"}) {
		t.Fatalf("deltas = %q, want %q and no third delta", deltas, []string{"A", "B"})
	}
}

func TestAgentAdjacentNamedMessagesKeepTheirBoundary(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"first","content":{"type":"text","text":"First "}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"first","content":{"type":"text","text":"update."}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"second","content":{"type":"text","text":"Second"}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"second","content":[{"type":"text","text":"Second update."}]}`))
	msg := v2FinishMessage(t, sink)
	want := "First update.\n\nSecond update."
	if msg.Content() != want {
		t.Fatalf("content = %q, want %q", msg.Content(), want)
	}
	var streamed string
	for _, delta := range v2EventTexts(events, enum.TurnEventDelta) {
		streamed += delta
	}
	if streamed != want {
		t.Fatalf("streamed = %q, want %q", streamed, want)
	}
	var stored string
	for _, part := range v2PartsOfKind(msg, entity.MessagePartText) {
		stored += part.Text
	}
	if stored != want {
		t.Fatalf("parts = %q, want %q", stored, want)
	}
}

func TestAgentV2ThoughtUpsertsShareOneReasoningPart(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_thought","messageId":"t1","content":[{"type":"text","text":"think"}]}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_thought","messageId":"t1","content":[{"type":"text","text":"think more"}]}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartReasoning)
	if len(parts) != 1 || parts[0].Text != "think more" {
		t.Fatalf("reasoning parts = %+v, want one part %q", parts, "think more")
	}
	if reasoning := v2EventTexts(events, enum.TurnEventReasoning); !slices.Equal(reasoning, []string{"think", " more"}) {
		t.Fatalf("reasoning events = %q, want %q", reasoning, []string{"think", " more"})
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); len(deltas) != 0 {
		t.Fatalf("deltas = %q, want none", deltas)
	}
}

func TestAgentV2PlanUpdateReplacesThePlan(t *testing.T) {
	var markdownEvents []event.TurnEvent
	markdownSink := newTelemetrySink(&markdownEvents)
	markdownSink.markPrompted(time.Now().UnixMilli())
	markdownSink.update(telemetryUpdate(t, `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"plan-1","content":"# Plan"}}`))
	markdownMsg := v2FinishMessage(t, markdownSink)
	if parts := v2PartsOfKind(markdownMsg, entity.MessagePartPlan); len(parts) != 0 {
		t.Fatalf("markdown plan parts = %+v, want none", parts)
	}

	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"plan-1","entries":[{"content":"first","status":"pending"}]}}`))
	lastEntries := `[{"content":"last","status":"completed"}]`
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"plan-1","entries":[{"content":"last","status":"completed"}]}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"plan-1","content":"# Plan"}}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartPlan)
	if len(parts) != 1 || parts[0].Text != lastEntries {
		t.Fatalf("plan parts = %+v, want one part holding %s", parts, lastEntries)
	}
}

func TestAgentV2MediaInsideAWholeMessageIsShownOnce(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	var kept []string
	sink.save = func(_ context.Context, name, mediaType string, raw []byte) (valueobject.Attachment, error) {
		kept = append(kept, name)
		return valueobject.NewAttachment("file:///tmp/kept/"+name, mediaType)
	}
	sink.markPrompted(time.Now().UnixMilli())
	body := `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"with picture"},{"type":"image","mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==","name":"pixel.png"}]}`
	sink.update(telemetryUpdate(t, body))
	sink.update(telemetryUpdate(t, body))

	msg := v2FinishMessage(t, sink)
	if parts := v2PartsOfKind(msg, entity.MessagePartMedia); len(parts) != 1 {
		t.Fatalf("media parts = %+v, want one", parts)
	}
	if len(kept) != 1 {
		t.Fatalf("kept media = %v, want the picture kept once", kept)
	}
	if parts := v2PartsOfKind(msg, entity.MessagePartText); len(parts) != 1 || parts[0].Text != "with picture" {
		t.Fatalf("text parts = %+v, want one part %q", parts, "with picture")
	}
}

func TestAgentV2TelemetryCountsStreamedThenResentMessageOnce(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"hello "}}`))
	time.Sleep(5 * time.Millisecond)
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"world"}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"hello world"}]}`))

	telemetry := finishTelemetry(t, sink, &events, acp.PromptResult{StopReason: "end_turn"})
	if want := len("hello world") / 4; telemetry.StreamedTokens != want {
		t.Fatalf("output estimate = %d, want %d for the message counted once", telemetry.StreamedTokens, want)
	}
}

func TestAgentV2UnnamedChunkMergesIntoANamedChunkStream(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"A"}}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"B"}}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 1 || parts[0].Text != "AB" {
		t.Fatalf("text parts = %+v, want one part %q", parts, "AB")
	}
	if deltas := v2EventTexts(events, enum.TurnEventDelta); !slices.Equal(deltas, []string{"A", "B"}) {
		t.Fatalf("deltas = %q, want %q", deltas, []string{"A", "B"})
	}
}

func TestAgentV2UnnamedChunkNeverMergesIntoANamedMessagesPart(t *testing.T) {
	var events []event.TurnEvent
	sink := newTelemetrySink(&events)
	sink.markPrompted(time.Now().UnixMilli())
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message","messageId":"m1","content":[{"type":"text","text":"named"}]}`))
	sink.update(telemetryUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" bare"}}`))

	msg := v2FinishMessage(t, sink)
	parts := v2PartsOfKind(msg, entity.MessagePartText)
	if len(parts) != 2 || parts[0].Text != "named" || parts[1].Text != " bare" {
		t.Fatalf("text parts = %+v, want %q then %q", parts, "named", " bare")
	}
}

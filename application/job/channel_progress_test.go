package job

import (
	"context"
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// channelProgressFact is the destination a channel turn's progress
// reports carry: the chat source a send or resume built, with the room's
// default routing.
func channelProgressFact() *valueobject.ChannelTurnFact {
	src := channelSource()
	return &valueobject.ChannelTurnFact{Source: *src, Routing: valueobject.DefaultRouting()}
}

// progressReports collects what ChannelProgress heard, in order.
type progressReports struct {
	texts []string
	facts []valueobject.ChannelTurnFact
	conv  []string
}

func (p *progressReports) dep() func(string, valueobject.ChannelTurnFact, string) {
	return func(convID string, fact valueobject.ChannelTurnFact, text string) {
		p.conv = append(p.conv, convID)
		p.facts = append(p.facts, fact)
		p.texts = append(p.texts, text)
	}
}

func toolCallKind(t *testing.T, id string) event.TurnEvent {
	t.Helper()
	return event.NewToolCallEvent(mustTypedCall(t, id, "read_file", `{}`, enum.TooltypeOrigin))
}

// Each stretch of answer text is reported once a boundary event ends it;
// the stretch still open when the turn finishes is never reported, and
// every event still reaches the turn's own handler, in order.
func TestChannelProgressReportsEndedStretches(t *testing.T) {
	var reports progressReports
	d := Deps{ChannelProgress: reports.dep()}
	var kinds []enum.TurnEventKind
	h := d.reportChannelProgress(context.Background(), "room", channelProgressFact(), func(ev event.TurnEvent) {
		kinds = append(kinds, ev.Kind())
	})
	events := []event.TurnEvent{
		event.NewDeltaEvent("I'll look"),
		toolCallKind(t, "c1"),
		event.NewDeltaEvent("Done."),
		event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}),
	}
	for _, ev := range events {
		h(ev)
	}
	if want := []string{"I'll look"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("reports = %q, want %q", reports.texts, want)
	}
	wantKinds := []enum.TurnEventKind{
		enum.TurnEventDelta, enum.TurnEventToolCall, enum.TurnEventDelta, enum.TurnEventFinished,
	}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("forwarded kinds = %v, want %v", kinds, wantKinds)
	}
	if reports.conv[0] != "room" || reports.facts[0].Source.Channel != "telegram" {
		t.Fatalf("report carried %+v for %q", reports.facts[0], reports.conv[0])
	}
}

// Reasoning between two stretches of text joins them into one report with
// a blank line — it is narration, not a boundary.
func TestChannelProgressJoinsReasoningParagraphs(t *testing.T) {
	var reports progressReports
	d := Deps{ChannelProgress: reports.dep()}
	h := d.reportChannelProgress(context.Background(), "room", channelProgressFact(), nil)
	h(event.NewDeltaEvent("first"))
	h(event.NewReasoningEvent("thinking"))
	h(event.NewDeltaEvent("second"))
	h(toolCallKind(t, "c1"))
	if want := []string{"first\n\nsecond"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("reports = %q, want %q", reports.texts, want)
	}
}

// A boundary with no text since the last one reports nothing.
func TestChannelProgressSkipsEmptyStretches(t *testing.T) {
	var reports progressReports
	d := Deps{ChannelProgress: reports.dep()}
	h := d.reportChannelProgress(context.Background(), "room", channelProgressFact(), nil)
	h(event.NewDeltaEvent("one"))
	h(toolCallKind(t, "c1"))
	h(toolCallKind(t, "c2")) // nothing said between the two calls
	h(event.NewDeltaEvent("two"))
	h(toolCallKind(t, "c3"))
	if want := []string{"one", "two"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("reports = %q, want %q", reports.texts, want)
	}
}

// The reply checkpoint judges one whole reply, so a turn under it reports
// no progress; input and tool checkpoints alone do not suppress it.
func TestChannelProgressGuardReplyCheckpoint(t *testing.T) {
	var reports progressReports
	d := Deps{ChannelProgress: reports.dep()}
	feed := func(ctx context.Context) {
		h := d.reportChannelProgress(ctx, "room", channelProgressFact(), func(event.TurnEvent) {})
		h(event.NewDeltaEvent("mid"))
		h(toolCallKind(t, "c1"))
	}

	feed(withGuardScope(context.Background(), &guardScope{checkpoints: valueobject.GuardCheckpoints{Reply: true}}))
	if len(reports.texts) != 0 {
		t.Fatalf("reply-guarded turn reported %q", reports.texts)
	}
	feed(withGuardScope(context.Background(), &guardScope{checkpoints: valueobject.GuardCheckpoints{Input: true, Tool: true}}))
	if want := []string{"mid"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("input/tool-guarded turn reports = %q, want %q", reports.texts, want)
	}
}

// No sink or no channel fact leaves the handler untouched.
func TestChannelProgressUnwiredPassesThrough(t *testing.T) {
	var kinds []enum.TurnEventKind
	onEvent := func(ev event.TurnEvent) { kinds = append(kinds, ev.Kind()) }
	events := []event.TurnEvent{event.NewDeltaEvent("x"), toolCallKind(t, "c1")}

	noSink := Deps{}
	h := noSink.reportChannelProgress(context.Background(), "room", channelProgressFact(), onEvent)
	for _, ev := range events {
		h(ev)
	}
	if !reflect.DeepEqual(kinds, []enum.TurnEventKind{enum.TurnEventDelta, enum.TurnEventToolCall}) {
		t.Fatalf("nil sink dropped events: %v", kinds)
	}

	kinds = nil
	withSink := Deps{ChannelProgress: func(string, valueobject.ChannelTurnFact, string) { t.Error("nil fact reported") }}
	h = withSink.reportChannelProgress(context.Background(), "room", nil, onEvent)
	for _, ev := range events {
		h(ev)
	}
	if !reflect.DeepEqual(kinds, []enum.TurnEventKind{enum.TurnEventDelta, enum.TurnEventToolCall}) {
		t.Fatalf("nil fact dropped events: %v", kinds)
	}
}

// A channel send's mid-answer stretches reach ChannelProgress; the text
// still open at the end stays with the reply the fact carries.
func TestSendChannelTurnReportsProgress(t *testing.T) {
	dir := t.TempDir()
	svc := &streamSvc{
		events: []event.TurnEvent{
			event.NewDeltaEvent("I'll look"),
			toolCallKind(t, "c1"),
			event.NewDeltaEvent("Done."),
		},
		appendText: "done",
		finish:     enum.FinishReasonStop,
	}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	var reports progressReports
	d.ChannelProgress = reports.dep()
	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"I'll look"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("reports = %q, want %q", reports.texts, want)
	}
	if len(reports.conv) != 1 || reports.conv[0] != "room" {
		t.Fatalf("report conversations = %q", reports.conv)
	}
	fact := reports.facts[0]
	if fact.Source.Channel != "telegram" || fact.Source.Actor == nil || fact.Source.Actor.ChatID != "42" {
		t.Fatalf("report fact source = %+v", fact.Source)
	}
	if fact.Routing.ReplyToOrigin != true {
		t.Fatalf("report fact routing = %+v", fact.Routing)
	}
}

// A web turn carries no channel fact, so nothing reports — the sink is
// wired but the wrapper never engages.
func TestWebTurnReportsNoProgress(t *testing.T) {
	dir := t.TempDir()
	svc := &streamSvc{
		events:     []event.TurnEvent{event.NewDeltaEvent("I'll look"), toolCallKind(t, "c1")},
		appendText: "done",
		finish:     enum.FinishReasonStop,
	}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	var reports progressReports
	d.ChannelProgress = reports.dep()
	if err := send(t, d, nil, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(reports.texts) != 0 {
		t.Fatalf("a web turn reported %q", reports.texts)
	}
}

// A retried channel line reports its turn's progress too: the resume
// path builds the same channel fact a send would and wraps the handler
// the executor receives.
func TestResumeChannelTurnReportsProgress(t *testing.T) {
	dir := t.TempDir()
	svc := &streamSvc{
		events: []event.TurnEvent{
			event.NewDeltaEvent("checking"),
			toolCallKind(t, "c1"),
		},
		appendText: "done",
		finish:     enum.FinishReasonStop,
	}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}

	var reports progressReports
	d.ChannelProgress = reports.dep()
	j, _ := resumeJob(t, d)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"checking"}; !reflect.DeepEqual(reports.texts, want) {
		t.Fatalf("reports = %q, want %q", reports.texts, want)
	}
}

// An agent-runtime message is one message whose content glues every
// stretch together; the channel reply is the closing text — what the
// turn ends with — not the whole narration.
func TestCaptureChannelReplyUsesClosingText(t *testing.T) {
	d := hydrationDeps(t, &scriptedTurn{})
	seedRoom(t, d.Convs, "room", "hi")
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	answer, err := entity.NewMessage(enum.RoleAssistant, "ab")
	if err != nil {
		t.Fatal(err)
	}
	answer.SetFinishReason(enum.FinishReasonStop)
	answer.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "a"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "c1"},
		{Kind: entity.MessagePartText, Text: "b"},
	})
	conv.Append(answer)

	fact := &valueobject.ChannelTurnFact{}
	if err := d.captureChannelReply(t.Context(), "room", conv, fact, func(entity.Message) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if fact.ReplyText != "b" || fact.ReplyID != answer.ID() {
		t.Fatalf("reply = %q/%q, want the closing text b", fact.ReplyText, fact.ReplyID)
	}
}

package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// agentJournalStub is an AgentRuntime whose Prompt and Follow hand the
// test the call's context and event sink, so a test can watch what the
// history held mid-callback and whether a storage failure cut the
// attempt's own context. The approver the turn installs is captured so a
// test can run a real broker resolution through it.
type agentJournalStub struct {
	dservice.AgentRuntime
	mu       sync.Mutex
	prompts  int
	follows  int
	approver dservice.Approver
	promptFn func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error
	followFn func(ctx context.Context, f dservice.AgentFollow, on event.TurnEventHandler) error
}

func (s *agentJournalStub) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *agentJournalStub) Prompt(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler, approve dservice.Approver) error {
	s.mu.Lock()
	s.prompts++
	s.approver = approve
	s.mu.Unlock()
	if s.promptFn != nil {
		return s.promptFn(ctx, p, on)
	}
	return nil
}

func (s *agentJournalStub) Follow(ctx context.Context, f dservice.AgentFollow, on event.TurnEventHandler, approve dservice.Approver) error {
	s.mu.Lock()
	s.follows++
	s.approver = approve
	s.mu.Unlock()
	if s.followFn != nil {
		return s.followFn(ctx, f, on)
	}
	return nil
}

func (s *agentJournalStub) Steer(context.Context, string, valueobject.UserInput, *entity.Message, string, func()) bool {
	return false
}

// Every transcript event — text, reasoning, a delegated call with its output
// and verdict — reaches the history while Prompt still runs. A clean return
// commits one assistant message under the stream's reserved id, which closes
// the stream.
func TestAgentStreamReachesTheHistoryWhileItRuns(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	var headID string
	var midPieces int
	stub.promptFn = func(_ context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		tc, err := entity.NewToolCall("call-1", "read_file", `{"path":"a.txt"}`, enum.TooltypeDelegated)
		if err != nil {
			return err
		}
		on(event.NewDeltaEvent("agent says "))
		on(event.NewReasoningEvent("thinking it over"))
		on(event.NewToolCallEvent(tc))
		on(event.NewToolOutputEvent(tc, "partial out"))
		on(event.NewToolResultEvent(tc, false))
		time.Sleep(streamFlushAfter + streamFlushAfter/2)
		head, pieces := openStream(t, dir, p.Conversation.ID())
		headID, midPieces = head.MessageID, len(pieces)
		m, err := entity.NewMessage(enum.RoleAssistant, "agent says done")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, input := agentRoom(t, d, "room-stream", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if headID == "" {
		t.Fatal("stream never observed mid-prompt")
	}
	if midPieces != 5 {
		t.Fatalf("mid-prompt pieces = %d, want delta+reasoning+call+output+result", midPieces)
	}
	loaded, err := convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	var assistants []entity.Message
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleAssistant {
			assistants = append(assistants, m)
		}
	}
	if len(assistants) != 1 {
		t.Fatalf("assistant messages = %d, want 1", len(assistants))
	}
	if assistants[0].ID() != headID {
		t.Fatalf("canonical id = %q, stream reserved %q", assistants[0].ID(), headID)
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after success = %d", len(pieces))
	}
}

// A Follow attempt runs the same recorder: its reply streams into the history
// and its message adopts the reserved id.
func TestAgentFollowStreamsLikePrompt(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	var headID string
	stub.followFn = func(_ context.Context, f dservice.AgentFollow, on event.TurnEventHandler) error {
		on(event.NewDeltaEvent("followed up "))
		on(event.NewDeltaEvent("with more"))
		on(event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"}))
		head, _ := openStream(t, dir, f.Conversation.ID())
		headID = head.MessageID
		m, err := entity.NewMessage(enum.RoleAssistant, "followed up with more")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		f.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, _ := agentRoom(t, d, "room-follow", "hello")
	if err := d.runAgentTurnMode(t.Context(), conv.ID(), conv, nil, entity.Message{}, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "", true); err != nil {
		t.Fatal(err)
	}
	if stub.follows != 1 || stub.prompts != 0 {
		t.Fatalf("calls = %d prompts / %d follows, want one follow", stub.prompts, stub.follows)
	}
	loaded, err := convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	var assistants []entity.Message
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleAssistant {
			assistants = append(assistants, m)
		}
	}
	if len(assistants) != 1 || assistants[0].ID() != headID {
		t.Fatalf("assistants = %+v, want one adopting %q", assistants, headID)
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after follow = %d", len(pieces))
	}
}

// A failed write mid-prompt suppresses the event that needed it and everything
// after, cancels the attempt's own context promptly, and ends the turn on the
// storage error — the runtime's appended suffix is never persisted and what was
// written stays recoverable.
func TestAgentStreamWriteErrorEndsTheTurn(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
	stub := &agentJournalStub{}
	var published []string
	var cancelSeen error
	stub.promptFn = func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		on(event.NewDeltaEvent("chunk one "))
		on(event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"})) // written
		on(event.NewInputSteerEvent(valueobject.UserInput{Text: "again", InputID: "in_2"})) // refused
		cancelSeen = ctx.Err()                                                              // the child ctx is already dead
		on(event.NewDeltaEvent("chunk two"))                                                // suppressed
		m, err := entity.NewMessage(enum.RoleAssistant, "all chunks")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = repo
	conv, input := agentRoom(t, d, "room-jfail", "hello")
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventDelta {
			published = append(published, ev.Delta())
		}
	}
	err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "")
	if err == nil {
		t.Fatal("a failed write must surface")
	}
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("error = %v, want the storage 500", err)
	}
	if len(published) != 1 || published[0] != "chunk one " {
		t.Fatalf("published = %v", published)
	}
	if cancelSeen == nil {
		t.Fatal("attempt ctx not canceled on a failed write")
	}
	loaded, lerr := inner.Load(t.Context(), conv.ID())
	if lerr != nil {
		t.Fatal(lerr)
	}
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleAssistant {
			t.Fatalf("canonical assistant %q persisted despite the failed write", m.Content())
		}
	}
	// What was written survives for recovery.
	recovered, rerr := RecoverReplyStream(t.Context(), inner, conv.ID(), enum.InterruptCauseDied)
	if rerr != nil || !recovered {
		t.Fatalf("recovery = %v,%v", recovered, rerr)
	}
	reloaded, lerr := inner.Load(t.Context(), conv.ID())
	if lerr != nil {
		t.Fatal(lerr)
	}
	var assistants []entity.Message
	for _, m := range reloaded.Messages() {
		if m.Role() == enum.RoleAssistant {
			assistants = append(assistants, m)
		}
	}
	if len(assistants) != 1 || assistants[0].Content() != "chunk one " {
		t.Fatalf("recovered assistants = %+v, want the written chunk", assistants)
	}
}

// Callbacks arrive on the runtime's own goroutines: concurrent emits are
// serialized by the turn mutex — every chunk is kept whole and no
// callback ever touches the aggregate.
func TestAgentStreamConcurrentCallbacksSerialized(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	const workers = 8
	stub.promptFn = func(_ context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				on(event.NewDeltaEvent(fmt.Sprintf("c%d ", i)))
			}(i)
		}
		wg.Wait()
		on(event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"}))
		_, pieces := openStream(t, dir, p.Conversation.ID())
		for i := range workers {
			if want := fmt.Sprintf("c%d ", i); len(pieces) == 0 || !strings.Contains(pieces[0].Part.Text, want) {
				t.Errorf("history lost %q: %+v", want, pieces)
			}
		}
		m, err := entity.NewMessage(enum.RoleAssistant, "concurrent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, input := agentRoom(t, d, "room-race", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after success = %d", len(pieces))
	}
}

// While Prompt is active the shared emit records every durable
// transcript event — proven here through the real brokers: an approval
// resolved via the turn's Approver and an elicitation resolved via its
// Elicitor both land their canonical parts in the history before they
// publish, a steer fold through the same emit joins them in arrival
// order, and the clean finish's canonical parts are exactly those parts.
func TestAgentStreamInteractionPartsJournaled(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	d := honestDeps(t, stub)
	d.Convs = convs
	approvals := NewApprovals()
	d.Approvals = approvals
	elicitations := NewElicitations(time.Minute)
	d.Elicitations = elicitations
	conv, input := agentRoom(t, d, "room-interact", "hello")

	approvalReq, err := valueobject.NewApprovalRequest("ap_1", "call_1", "run ls", `{"command":"ls"}`,
		enum.ToolActionExecute, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
		})
	if err != nil {
		t.Fatal(err)
	}
	elicitation, err := valueobject.NewElicitation("eli_1", "form", "Pick", json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	record, err := entity.NewMessage(enum.RoleUser, "fold this")
	if err != nil {
		t.Fatal(err)
	}

	var midParts []entity.MessagePart
	stub.promptFn = func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		if p.Elicit == nil {
			return errors.New("turn installed no elicitor")
		}
		approve := stub.approver
		if approve == nil {
			return errors.New("turn installed no approver")
		}
		on(event.NewDeltaEvent("working "))

		// Approval through the real broker the turn installed: the
		// resolved event must write its canonical part before publish.
		answered := make(chan string, 1)
		go func() {
			id, err := approve(ctx, approvalReq)
			if err != nil {
				t.Errorf("approver: %v", err)
				return
			}
			answered <- id
		}()
		deadline := time.Now().Add(5 * time.Second)
		for len(approvals.Pending(p.Conversation.ID())) == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if err := approvals.Answer(p.Conversation.ID(), approvalReq.ID(), "allow"); err != nil {
			return err
		}
		if id := <-answered; id != "allow" {
			t.Fatalf("approval answer = %q, want allow", id)
		}

		// Elicitation through the real broker likewise.
		resolved := make(chan valueobject.ElicitationAnswer, 1)
		go func() {
			a, err := p.Elicit(ctx, elicitation)
			if err != nil {
				t.Errorf("elicit: %v", err)
				return
			}
			resolved <- a
		}()
		for len(elicitations.Pending(p.Conversation.ID())) == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if err := elicitations.Answer(p.Conversation.ID(), elicitation.ID(), valueobject.ElicitationAnswer{
			Action: "accept", Content: json.RawMessage(`{"env":"dev"}`),
		}); err != nil {
			return err
		}
		if a := <-resolved; a.Action != "accept" {
			t.Fatalf("elicitation answer = %+v", a)
		}

		// A steer fold through the same shared emit.
		on(event.NewSteerRecordEvent(record))

		// Every part was written before it was published: the history
		// has them while Prompt still runs.
		_, pieces := openStream(t, dir, p.Conversation.ID())
		for _, pc := range pieces {
			if pc.Part != nil {
				midParts = append(midParts, *pc.Part)
			}
		}
		wantParts := []entity.MessagePart{
			{Kind: entity.MessagePartText, Text: "working "},
			entity.NewApprovalPart(approvalReq, "allow"),
			entity.NewElicitationPart(elicitation, valueobject.ElicitationAnswer{
				Action: "accept", Content: json.RawMessage(`{"env":"dev"}`), ResolvedBy: "owner",
			}),
			entity.NewSteerPart(valueobject.UserInput{
				Text: record.Content(), Attachments: record.Attachments(),
				References: record.References(), Annotations: record.Annotations(),
			}, record.ID()),
		}
		if len(midParts) != len(wantParts) {
			t.Fatalf("stored parts mid-prompt = %+v, want %+v", midParts, wantParts)
		}
		for i := range wantParts {
			if !reflect.DeepEqual(midParts[i], wantParts[i]) {
				t.Fatalf("stored part %d = %+v, want %+v", i, midParts[i], wantParts[i])
			}
		}
		// The canonical finish assembles the same parts.
		m, err := entity.NewMessage(enum.RoleAssistant, "working done")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		m.SetParts(wantParts)
		p.Conversation.Append(m)
		return nil
	}
	onEvent := func(ev event.TurnEvent) {}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	loaded, err := convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	var reply *entity.Message
	for i := range loaded.Messages() {
		if m := loaded.Messages()[i]; m.Role() == enum.RoleAssistant {
			cp := m
			reply = &cp
		}
	}
	if reply == nil {
		t.Fatal("no assistant reply persisted")
	}
	parts := reply.Parts()
	if len(parts) != 4 {
		t.Fatalf("canonical parts = %+v", parts)
	}
	wantKinds := []string{entity.MessagePartText, entity.MessagePartApproval, entity.MessagePartElicitation, entity.MessagePartSteer}
	for i, k := range wantKinds {
		if parts[i].Kind != k {
			t.Fatalf("canonical part %d kind = %q, want %q", i, parts[i].Kind, k)
		}
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after clean finish = %d", len(pieces))
	}
}

// The same parts survive a hard death mid-prompt: with no canonical
// append the stream alone reconstructs the interrupted reply — parts
// and order intact, the wire's expired action already canonicalized.
func TestAgentStreamInterruptedProjectsInteractionParts(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, input := agentRoom(t, d, "room-interrupted", "hello")

	approvalReq, err := valueobject.NewApprovalRequest("ap_1", "call_1", "run ls", `{"command":"ls"}`,
		enum.ToolActionExecute, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
		})
	if err != nil {
		t.Fatal(err)
	}
	elicitation, err := valueobject.NewElicitation("eli_1", "form", "Pick", json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	record, err := entity.NewMessage(enum.RoleUser, "fold this")
	if err != nil {
		t.Fatal(err)
	}

	var headID string
	stub.promptFn = func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		on(event.NewDeltaEvent("partial "))
		on(event.NewApprovalResolvedEvent(approvalReq, "allow"))
		on(event.NewElicitationResolvedEvent(elicitation, "expired", "expired", nil))
		on(event.NewSteerRecordEvent(record))
		head, _ := openStream(t, dir, p.Conversation.ID())
		headID = head.MessageID
		return errors.New("agent process died")
	}
	err = d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "")
	if err == nil {
		t.Fatal("the runtime error must surface")
	}
	if headID == "" {
		t.Fatal("stream never observed mid-prompt")
	}

	loaded, err := convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	var reply *entity.Message
	for i := range loaded.Messages() {
		if m := loaded.Messages()[i]; m.ID() == headID {
			cp := m
			reply = &cp
		}
	}
	if reply == nil {
		t.Fatal("interrupted reply missing from history")
	}
	if reply.FinishReason() != enum.FinishReasonInterrupted {
		t.Fatalf("finish = %s, want interrupted", reply.FinishReason())
	}
	wantParts := []entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "partial "},
		entity.NewApprovalPart(approvalReq, "allow"),
		entity.NewElicitationPart(elicitation, valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "expired"}),
		entity.NewSteerPart(valueobject.UserInput{
			Text: record.Content(), Attachments: record.Attachments(),
			References: record.References(), Annotations: record.Annotations(),
		}, record.ID()),
	}
	parts := reply.Parts()
	if len(parts) != len(wantParts) {
		t.Fatalf("interrupted parts = %+v, want %+v", parts, wantParts)
	}
	for i := range wantParts {
		if !reflect.DeepEqual(parts[i], wantParts[i]) {
			t.Fatalf("interrupted part %d = %+v, want %+v", i, parts[i], wantParts[i])
		}
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after materialization = %d", len(pieces))
	}
}

// An approval resolution is a transcript part the owner watches before the
// prompt returns. The turn's shared callback path writes that exact part
// before the resolved event may publish, and the runtime-assembled canonical
// reply then carries the same part once.
func TestAgentApprovalResolutionIsWrittenBeforePublish(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	approvals := NewApprovals()
	stub := &agentJournalStub{}
	req, err := valueobject.NewApprovalRequest("apr_journal", "call_1", "run ls", `{"command":"ls"}`,
		enum.ToolActionExecute, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
		})
	if err != nil {
		t.Fatal(err)
	}
	published := false
	durableAtPublish := false
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventApprovalResolved {
			return
		}
		published = true
		_, pieces := openStream(t, dir, "room-approval")
		for _, piece := range pieces {
			if piece.Part != nil && piece.Part.Kind == entity.MessagePartApproval {
				durableAtPublish = true
			}
		}
	}
	stub.promptFn = func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		type answer struct {
			option string
			err    error
		}
		answered := make(chan answer, 1)
		go func() {
			option, err := stub.approver(ctx, req)
			answered <- answer{option: option, err: err}
		}()
		deadline := time.Now().Add(5 * time.Second)
		for len(approvals.Pending(p.Conversation.ID())) == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if len(approvals.Pending(p.Conversation.ID())) == 0 {
			return errors.New("approval never reached the broker")
		}
		if err := approvals.Answer(p.Conversation.ID(), req.ID(), "allow"); err != nil {
			return err
		}
		got := <-answered
		if got.err != nil {
			return got.err
		}
		m, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			return err
		}
		m.SetParts([]entity.MessagePart{entity.NewApprovalPart(req, got.option)})
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	d.Approvals = approvals
	conv, input := agentRoom(t, d, "room-approval", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !published || !durableAtPublish {
		t.Fatalf("resolution published=%v durableAtPublish=%v, want both true", published, durableAtPublish)
	}
	loaded, err := convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range loaded.Messages() {
		for _, part := range m.Parts() {
			if part.Kind == entity.MessagePartApproval {
				count++
				want := entity.NewApprovalPart(req, "allow")
				if part.Text != want.Text {
					t.Fatalf("canonical approval part = %q, want %q", part.Text, want.Text)
				}
			}
		}
	}
	if count != 1 {
		t.Fatalf("canonical approval parts = %d, want 1", count)
	}
	if _, pieces := openStream(t, dir, conv.ID()); len(pieces) != 0 {
		t.Fatalf("open pieces after success = %d", len(pieces))
	}
}

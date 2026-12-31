package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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
// journal held mid-callback and whether a storage failure cut the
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

func streamJournalHead(t *testing.T, dir, convID string) (string, int) {
	t.Helper()
	head, pieces, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	return head.MessageID, len(pieces)
}

// Every durable transcript event — text, reasoning, a delegated call with
// its output and verdict — is journaled before it may publish: a fresh
// repository read inside the callback, before Prompt returns, already
// shows all five pieces. A clean return commits one canonical assistant
// that adopted the journal's reserved id, then clears the journal.
func TestAgentStreamJournalsBeforePublish(t *testing.T) {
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
		head, pieces, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), p.Conversation.ID())
		if err != nil {
			return err
		}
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
		t.Fatal("journal head never observed mid-prompt")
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
		t.Fatalf("canonical id = %q, journal reserved %q", assistants[0].ID(), headID)
	}
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after success = %d, want cleared", n)
	}
}

// A Follow attempt runs the same recorder: its streamed reply journals,
// its canonical assistant adopts the reserved id, and the journal clears
// — the held-run path is not a journaling exemption.
func TestAgentFollowJournalsLikePrompt(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	var headID string
	stub.followFn = func(_ context.Context, f dservice.AgentFollow, on event.TurnEventHandler) error {
		on(event.NewDeltaEvent("followed up "))
		on(event.NewDeltaEvent("with more"))
		head, _, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), f.Conversation.ID())
		if err != nil {
			return err
		}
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
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after follow = %d, want cleared", n)
	}
}

// A journal write failure mid-prompt suppresses the failed event and
// everything after it, cancels the attempt's own context promptly, and
// ends the turn on the storage error — the runtime's appended suffix is
// never persisted and the durable prefix stays recoverable.
func TestAgentStreamJournalErrorSuppresses(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
	stub := &agentJournalStub{}
	var published []string
	var cancelSeen error
	stub.promptFn = func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
		on(event.NewDeltaEvent("chunk one "))  // Begin lands — published
		on(event.NewDeltaEvent("chunk two"))   // Append fails — suppressed
		cancelSeen = ctx.Err()                 // the child ctx is already dead
		on(event.NewDeltaEvent("chunk three")) // latched — suppressed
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
		t.Fatal("journal failure must surface")
	}
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("error = %v, want the storage 500", err)
	}
	if len(published) != 1 || published[0] != "chunk one " {
		t.Fatalf("published = %v — only the durable first chunk may publish", published)
	}
	if cancelSeen == nil {
		t.Fatal("attempt ctx not canceled on journal failure")
	}
	loaded, lerr := inner.Load(t.Context(), conv.ID())
	if lerr != nil {
		t.Fatal(lerr)
	}
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleAssistant {
			t.Fatalf("canonical assistant %q persisted despite journal failure", m.Content())
		}
	}
	// The durable prefix survives for startup recovery.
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
		t.Fatalf("recovered assistants = %+v, want the durable chunk", assistants)
	}
}

// Callbacks arrive on the runtime's own goroutines: concurrent emits are
// serialized by the turn mutex — journal order stays intact and no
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
		// Every callback returned only after its journal write landed.
		if _, n := streamJournalHead(t, dir, p.Conversation.ID()); n != workers {
			t.Fatalf("journal pieces = %d, want %d", n, workers)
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
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after success = %d, want cleared", n)
	}
}

// While Prompt is active the shared emit journals every durable
// transcript event — proven here through the real brokers: an approval
// resolved via the turn's Approver and an elicitation resolved via its
// Elicitor both land their canonical parts in the journal before they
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
		// resolved event must journal its canonical part before publish.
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

		// Every part is already durable before publish — read the
		// journal mid-prompt, before Prompt returns.
		_, pieces, err := convs.ReadReplyStream(ctx, p.Conversation.ID())
		if err != nil {
			return err
		}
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
			t.Fatalf("journaled parts mid-prompt = %+v, want %+v", midParts, wantParts)
		}
		for i := range wantParts {
			if !reflect.DeepEqual(midParts[i], wantParts[i]) {
				t.Fatalf("journaled part %d = %+v, want %+v", i, midParts[i], wantParts[i])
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
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after clean finish = %d, want cleared", n)
	}
}

// The same parts survive a hard death mid-prompt: with no canonical
// append the journal alone reconstructs the interrupted reply — parts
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
		head, _, err := convs.ReadReplyStream(ctx, p.Conversation.ID())
		if err != nil {
			return err
		}
		headID = head.MessageID
		return errors.New("agent process died")
	}
	err = d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "")
	if err == nil {
		t.Fatal("the runtime error must surface")
	}
	if headID == "" {
		t.Fatal("journal head never observed mid-prompt")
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
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after materialization = %d, want cleared", n)
	}
}

// An approval resolution is a transcript part the owner watches before the
// prompt returns. The turn's shared callback path journals that exact part
// before the resolved event may publish, and the runtime-assembled canonical
// reply then carries the same part once.
func TestAgentApprovalResolutionJournalsBeforePublish(t *testing.T) {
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
	var readErr error
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventApprovalResolved {
			return
		}
		published = true
		_, pieces, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), "room-approval")
		if err != nil {
			readErr = err
			return
		}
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
	if readErr != nil {
		t.Fatal(readErr)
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
	if _, n := streamJournalHead(t, dir, conv.ID()); n != 0 {
		t.Fatalf("journal pieces after success = %d, want cleared", n)
	}
}

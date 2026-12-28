package job

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// factSurface is a TurnSurface that records every published fact and answers
// Open with a fixed turn id, so a job's fact lands somewhere assertable.
type factSurface struct {
	mu        sync.Mutex
	turnID    string
	miss      bool
	published []valueobject.TurnFact
}

func (s *factSurface) Open(string, string, valueobject.TurnOrigin) (event.TurnEventHandler, func(bool, error), string) {
	return func(event.TurnEvent) {}, func(bool, error) {}, s.turnID
}

func (s *factSurface) PublishTurnFact(_ string, fact valueobject.TurnFact) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.miss {
		return false
	}
	s.published = append(s.published, fact)
	return true
}

func (s *factSurface) last(t *testing.T) valueobject.TurnFact {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.published) == 0 {
		t.Fatal("no fact was published")
	}
	return s.published[len(s.published)-1]
}

// boundRoom seeds room with a stored provider binding, the way a room that
// already ran turns looks to the next send.
func boundRoom(t *testing.T, convs repository.Conversation, convID, providerID, modelID string) {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID(providerID)
	conv.SetModelID(modelID)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

// A turn that runs publishes the fact its finish will carry: resolved on the
// room's stored binding, titled as loaded.
func TestSendPublishesResolvedFactOnStoredBinding(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	boundRoom(t, d.Convs, "room", "gw1", "m1")
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	if err := send(t, d, nil, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	fact := surface.last(t)
	if fact.Resolution != enum.TurnFactResolved {
		t.Fatalf("resolution = %q, want resolved", fact.Resolution)
	}
	if fact.ProviderID != "gw1" || fact.ModelID != "m1" || fact.AgentID != "" {
		t.Fatalf("binding = agent %q provider %q model %q; want gw1/m1", fact.AgentID, fact.ProviderID, fact.ModelID)
	}
	if fact.BindingSource != enum.TurnBindingStored {
		t.Fatalf("bindingSource = %q, want stored", fact.BindingSource)
	}
	if fact.FactsLost {
		t.Fatal("factsLost on a fact the surface took")
	}
}

// A turn refused before its room was read keeps the admission default:
// none-before-load, factsLost false — silence by design, not a lost fact.
func TestCanceledSendKeepsNoneBeforeLoad(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	j := &Send{Deps: d, Ctx: ctx, Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(ctx)
	if err := <-j.Result; err == nil {
		t.Fatal("a canceled send succeeded")
	}
	fact := surface.last(t)
	if fact.Resolution != enum.TurnFactNoneBeforeLoad {
		t.Fatalf("resolution = %q, want none-before-load", fact.Resolution)
	}
	if fact.FactsLost {
		t.Fatal("factsLost on a fact that was never lost")
	}
}

// The stored agent deleted before the turn is the intended binding failing:
// the fact stays intended — the room was read, no runtime ran — and still
// names the agent, so the listener counts it.
func TestMissingAgentPublishesIntendedFact(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Delete(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	if err := <-j.Result; err == nil {
		t.Fatal("a send on a deleted agent succeeded")
	}
	fact := surface.last(t)
	if fact.Resolution != enum.TurnFactIntended {
		t.Fatalf("resolution = %q, want intended", fact.Resolution)
	}
	if fact.AgentID != "claude" {
		t.Fatalf("agentID = %q, want claude", fact.AgentID)
	}
	if fact.BindingSource != enum.TurnBindingStored {
		t.Fatalf("bindingSource = %q, want stored", fact.BindingSource)
	}
}

// A turn carrying its own provider pick keys on the override, not the room's
// stored binding — drift of intent is the wrong classification this fact
// exists to remove.
func TestOverrideSendPublishesOverrideFact(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	boundRoom(t, d.Convs, "room", "gw1", "m1")
	// A second provider the pick can name.
	prov2, err := aggregate.NewProvider("gw2", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := entity.NewModel("m2")
	if err != nil {
		t.Fatal(err)
	}
	prov2.SetModels([]entity.Model{m2})
	if err := d.Providers.Save(t.Context(), &prov2); err != nil {
		t.Fatal(err)
	}
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw2", ModelID: "m2", Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-j.Result; err != nil {
		t.Fatal(err)
	}
	fact := surface.last(t)
	if fact.Resolution != enum.TurnFactResolved {
		t.Fatalf("resolution = %q, want resolved", fact.Resolution)
	}
	if fact.ProviderID != "gw2" || fact.ModelID != "m2" {
		t.Fatalf("binding = %q/%q, want the override gw2/m2", fact.ProviderID, fact.ModelID)
	}
	if fact.BindingSource != enum.TurnBindingOverride {
		t.Fatalf("bindingSource = %q, want override", fact.BindingSource)
	}
}

// A publish that finds no live turn is a defect: counted, and the job says
// so at error level — never a silent drop, never a fallback read.
func TestFactPublishMissIsCounted(t *testing.T) {
	before := turnFactMisses.Load()
	surface := &factSurface{turnID: "t_gone", miss: true}
	fact := newTurnFact(surface, "t_gone", "room", "send", valueobject.TurnOrigin{}, nil)
	fact.loaded(context.Background(), mustConversation(t), nil)
	fact.publish()
	if got := turnFactMisses.Load() - before; got != 1 {
		t.Fatalf("turnFactMisses delta = %d, want 1", got)
	}
}

func mustConversation(t *testing.T) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

// A binding that never resolves — the pick names a provider the store does
// not have — is the band between load and dispatch: intended, named by the
// effective pick, so the listener counts the runtime the turn meant to run.
func TestUnresolvedBindingPublishesIntendedFact(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	boundRoom(t, d.Convs, "room", "gw1", "m1")
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "ghost", ModelID: "m9", Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	if err := <-j.Result; err == nil {
		t.Fatal("a send on a missing provider succeeded")
	}
	fact := surface.last(t)
	if fact.Resolution != enum.TurnFactIntended {
		t.Fatalf("resolution = %q, want intended", fact.Resolution)
	}
	if fact.ProviderID != "ghost" || fact.BindingSource != enum.TurnBindingOverride {
		t.Fatalf("binding = %q source %q; want the ghost pick, override", fact.ProviderID, fact.BindingSource)
	}
}

// An event turn's fact carries the event line it answered and, at publish,
// the reply the room produced — the fields a resident-room listener reads.
func TestEventTurnFactCarriesLineAndReply(t *testing.T) {
	conv := mustConversation(t)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.full", "disk", enum.EventUrgent, "Disk full"))
	conv.Append(line)
	answer, err := entity.NewMessage(enum.RoleAssistant, "the disk is almost full")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(answer)

	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}
	f := newTurnFact(nil, "", "room", "send", origin, nil)
	f.loaded(context.Background(), conv, nil)
	f.eventLine(line)
	f.fact.Resolution = enum.TurnFactResolved
	f.publish()
	if f.fact.EventName != "disk" || f.fact.EventSeverity != enum.EventUrgent.String() || f.fact.EventLineID != line.ID() {
		t.Fatalf("event fields = %+v", f.fact)
	}
	if f.fact.ReplyID != answer.ID() || f.fact.ReplyText != "the disk is almost full" {
		t.Fatalf("reply = %q %q; want the assistant line", f.fact.ReplyID, f.fact.ReplyText)
	}
}

// The reply a fact carries is the answer's closing text: a turn that
// narrated, ran a tool, and then closed with the report must not hand the
// listener the narration glued to it.
func TestEventTurnFactReplyIsClosingText(t *testing.T) {
	conv := mustConversation(t)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.full", "disk", enum.EventUrgent, "Disk full"))
	conv.Append(line)
	answer, err := entity.NewMessage(enum.RoleAssistant, "narrationfinal")
	if err != nil {
		t.Fatal(err)
	}
	answer.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "mid-turn narration"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "c1"},
		{Kind: entity.MessagePartText, Text: "the final report"},
	})
	conv.Append(answer)

	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}
	f := newTurnFact(nil, "", "room", "send", origin, nil)
	f.loaded(context.Background(), conv, nil)
	f.eventLine(line)
	f.fact.Resolution = enum.TurnFactResolved
	f.publish()
	if f.fact.ReplyID != answer.ID() || f.fact.ReplyText != "the final report" {
		t.Fatalf("reply = %q %q; want the closing text", f.fact.ReplyID, f.fact.ReplyText)
	}
}

// An event turn that ends before it replies carries no reply — the assistant
// line an earlier turn left in the room is not this turn's answer.
func TestEventTurnWithoutReplyCarriesNone(t *testing.T) {
	conv := mustConversation(t)
	older, err := entity.NewMessage(enum.RoleAssistant, "an earlier answer")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(older)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.full", "disk", enum.EventUrgent, "Disk full"))
	conv.Append(line)

	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}
	f := newTurnFact(nil, "", "room", "send", origin, nil)
	f.loaded(context.Background(), conv, nil)
	f.eventLine(line)
	f.fact.Resolution = enum.TurnFactIntended // failed before a runtime ran
	f.publish()
	if f.fact.ReplyID != "" || f.fact.ReplyText != "" {
		t.Fatalf("reply = %q %q; want empty — the older assistant line is not this turn's", f.fact.ReplyID, f.fact.ReplyText)
	}
}

// factProjects is the narrow project store the fact's local-only mark
// reads: every id answers one project with the switch the test set.
type factProjects struct {
	repository.Project
	on  bool
	err error
}

func (p factProjects) Get(context.Context, string) (*aggregate.Project, error) {
	if p.err != nil {
		return nil, p.err
	}
	proj, err := aggregate.NewProject("p1", "P", []string{"/tmp"}, time.Now())
	if err != nil {
		return nil, err
	}
	proj.SetLocalModelsOnly(p.on)
	return proj, nil
}

// The finished-turn fact carries whether the room's project keeps model
// calls on this machine, so a listener never reads the store for it — and
// a project it cannot read counts as under the rule.
func TestFactLoadedMarksLocalOnlyRoom(t *testing.T) {
	conv := mustConversation(t)
	if err := conv.SetProject("p1"); err != nil {
		t.Fatal(err)
	}
	bare := mustConversation(t)
	for _, tc := range []struct {
		name     string
		conv     *aggregate.Conversation
		projects repository.Project
		want     bool
	}{
		{"no projects wired", conv, nil, false},
		{"switch on", conv, factProjects{on: true}, true},
		{"switch off", conv, factProjects{}, false},
		{"unreadable project fails closed", conv, factProjects{err: errors.New("db down")}, true},
		{"room without a project", bare, factProjects{on: true}, false},
	} {
		fact := newTurnFact(nil, "", "room", "send", valueobject.TurnOrigin{}, nil)
		fact.loaded(context.Background(), tc.conv, tc.projects)
		if fact.fact.LocalOnly != tc.want {
			t.Fatalf("%s: LocalOnly = %v, want %v", tc.name, fact.fact.LocalOnly, tc.want)
		}
	}
}

// infoOnlyConvs answers Info and LoadAt alone — the sidekick settlement's
// only store reads — over the embedded nil port.
type infoOnlyConvs struct {
	repository.Conversation
	info repository.ConversationInfo
	err  error
	hist []entity.Message
}

func (f infoOnlyConvs) Info(context.Context, string) (repository.ConversationInfo, error) {
	return f.info, f.err
}

func (f infoOnlyConvs) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	return f.hist, nil
}

// sidekickBrief builds the aggregate a handoff opens: the lead's sidekick
// link and the brief the turn answers — before any reply lands.
func sidekickBrief(t *testing.T, convID, leadID string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSidekickOf(leadID); err != nil {
		t.Fatal(err)
	}
	brief, err := entity.NewUserMessage(valueobject.UserInput{Text: "the brief", Handoff: &valueobject.Handoff{Kind: enum.HandoffFirst}})
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(brief)
	return conv
}

// sidekickPrompt appends another handoff brief — the next turn's prompt.
func sidekickPrompt(t *testing.T, conv *aggregate.Conversation, text string) entity.Message {
	t.Helper()
	brief, err := entity.NewUserMessage(valueobject.UserInput{Text: text, Handoff: &valueobject.Handoff{Kind: enum.HandoffFirst}})
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(brief)
	return brief
}

// sidekickReply appends the assistant line a turn writes.
func sidekickReply(t *testing.T, conv *aggregate.Conversation, text string) entity.Message {
	t.Helper()
	reply, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(reply)
	return reply
}

// A sidekick's handoff turn marks its fact with the turn's own identity and
// the report's persisted sequence — read from the stored window the lead's
// wait reads, so the two always name the same reply.
func TestSidekickSettlementMarksHandoffTurn(t *testing.T) {
	conv := sidekickBrief(t, "c_side", "c_lead")
	f := newTurnFact(nil, "t_1", "c_side", "send", valueobject.TurnOrigin{}, nil)
	f.loaded(t.Context(), conv, nil)
	f.sidekickTurn("t_1", true)
	reply := sidekickReply(t, conv, "report a")
	msgs := conv.Messages()
	convs := infoOnlyConvs{info: repository.ConversationInfo{MessageCount: len(msgs)}, hist: msgs}
	f.sidekickReport(t.Context(), convs, "c_side")
	if f.fact.SidekickTurnID != "t_1" {
		t.Fatalf("SidekickTurnID = %q", f.fact.SidekickTurnID)
	}
	want := len(msgs) - 1 // the reply's index in history
	if f.fact.SidekickReportSeq == nil || *f.fact.SidekickReportSeq != want {
		t.Fatalf("SidekickReportSeq = %v, want %d — the reply's global seq", f.fact.SidekickReportSeq, want)
	}
	if f.fact.SidekickReportID != reply.ID() {
		t.Fatalf("SidekickReportID = %q, want %q", f.fact.SidekickReportID, reply.ID())
	}
}

// The report pointer is read from the store on every exit, so a turn whose
// room the counts cannot vouch for still names the same reply the wait
// will read — sequence and id together, never one without the other.
func TestSidekickSettlementReadsTheStoredWindow(t *testing.T) {
	sealed, err := entity.NewUserMessage(valueobject.UserInput{Text: "the sealed brief", Handoff: &valueobject.Handoff{Kind: enum.HandoffFirst}})
	if err != nil {
		t.Fatal(err)
	}
	older, err := entity.NewMessage(enum.RoleAssistant, "an older report")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "the windowed report")
	if err != nil {
		t.Fatal(err)
	}
	conv := sidekickBrief(t, "c_side", "c_lead")
	f := newTurnFact(nil, "t_4", "c_side", "resume", valueobject.TurnOrigin{}, nil)
	f.loaded(t.Context(), conv, nil)
	f.sidekickTurn("t_4", true)
	// MessageCount 105 puts the window's start at index 5; the reply sits
	// at index 2 of the returned window, so its sequence is 7.
	convs := infoOnlyConvs{info: repository.ConversationInfo{MessageCount: 105}, hist: []entity.Message{sealed, older, reply}}
	f.sidekickReport(t.Context(), convs, "c_side")
	if f.fact.SidekickReportSeq == nil || *f.fact.SidekickReportSeq != 7 {
		t.Fatalf("SidekickReportSeq = %v, want 7 — the reply's index in history", f.fact.SidekickReportSeq)
	}
	if f.fact.SidekickReportID != reply.ID() {
		t.Fatalf("SidekickReportID = %q, want %q", f.fact.SidekickReportID, reply.ID())
	}
}

// A handoff that ends without writing a closing — the lead re-briefed the
// sidekick and the turn produced nothing — reports no written report: the
// latest input's window holds no reply.
func TestSidekickSettlementSilentTurnReportsNothing(t *testing.T) {
	conv := sidekickBrief(t, "c_side", "c_lead")
	sidekickReply(t, conv, "first report")
	// The second handoff's prompt is already the room's last line when its
	// turn marks — production order: input persists, then the turn opens.
	sidekickPrompt(t, conv, "the follow-up brief")
	f := newTurnFact(nil, "t_2", "c_side", "send", valueobject.TurnOrigin{}, nil)
	f.loaded(t.Context(), conv, nil)
	f.sidekickTurn("t_2", true)
	// ...and the turn ends without an assistant closing.
	msgs := conv.Messages()
	convs := infoOnlyConvs{info: repository.ConversationInfo{MessageCount: len(msgs)}, hist: msgs}
	f.sidekickReport(t.Context(), convs, "c_side")
	if f.fact.SidekickTurnID != "t_2" {
		t.Fatalf("SidekickTurnID = %q", f.fact.SidekickTurnID)
	}
	if f.fact.SidekickReportSeq != nil || f.fact.SidekickReportID != "" {
		t.Fatalf("report mark = seq %v id %q; a silent turn must report nothing", f.fact.SidekickReportSeq, f.fact.SidekickReportID)
	}
}

// A resume that writes nothing still names the partial reply of the same
// handoff — the report the lead's wait already returned — while a resume
// that writes its own closing names that one instead.
func TestSidekickSettlementContinuationKeepsOwnReport(t *testing.T) {
	conv := sidekickBrief(t, "c_side", "c_lead")
	partial := sidekickReply(t, conv, "partial answer")
	msgs := conv.Messages()
	convs := infoOnlyConvs{info: repository.ConversationInfo{MessageCount: len(msgs)}, hist: msgs}

	// The resume marks on the room as loaded and writes nothing: the fact
	// names the handoff's last closing reply — the partial one.
	f := newTurnFact(nil, "t_3", "c_side", "resume", valueobject.TurnOrigin{}, nil)
	f.loaded(t.Context(), conv, nil)
	f.sidekickTurn("t_3", true)
	f.sidekickReport(t.Context(), convs, "c_side")
	want := len(msgs) - 1
	if f.fact.SidekickReportSeq == nil || *f.fact.SidekickReportSeq != want {
		t.Fatalf("SidekickReportSeq = %v, want %d — the handoff's partial reply %q", f.fact.SidekickReportSeq, want, partial.ID())
	}
	if f.fact.SidekickReportID != partial.ID() {
		t.Fatalf("SidekickReportID = %q, want the partial reply %q", f.fact.SidekickReportID, partial.ID())
	}

	// A resume that writes its own report names that one.
	own := sidekickReply(t, conv, "the finished report")
	msgs = conv.Messages()
	convs = infoOnlyConvs{info: repository.ConversationInfo{MessageCount: len(msgs)}, hist: msgs}
	f2 := newTurnFact(nil, "t_4", "c_side", "resume", valueobject.TurnOrigin{}, nil)
	f2.loaded(t.Context(), conv, nil)
	f2.sidekickTurn("t_4", true)
	f2.sidekickReport(t.Context(), convs, "c_side")
	want = len(msgs) - 1
	if f2.fact.SidekickReportSeq == nil || *f2.fact.SidekickReportSeq != want {
		t.Fatalf("SidekickReportSeq = %v, want %d — the continuation's own reply %q", f2.fact.SidekickReportSeq, want, own.ID())
	}
	if f2.fact.SidekickReportID != own.ID() {
		t.Fatalf("SidekickReportID = %q, want %q", f2.fact.SidekickReportID, own.ID())
	}
}

// A turn the lead's handoff did not prompt — the owner's own words in the
// sidekick's thread, an ordinary room's turn — marks nothing.
func TestSidekickSettlementSkipsUnpromptedTurns(t *testing.T) {
	conv := sidekickBrief(t, "c_side", "c_lead")
	sidekickReply(t, conv, "report a")
	f := newTurnFact(nil, "t_1", "c_side", "send", valueobject.TurnOrigin{}, nil)
	f.loaded(t.Context(), conv, nil)
	convs := infoOnlyConvs{info: repository.ConversationInfo{MessageCount: 3, ActiveCount: 3}}
	// prompted=false: the same aggregate, a turn that is not the handoff's.
	f.sidekickTurn("t_1", false)
	f.sidekickReport(t.Context(), convs, "c_side")
	if f.fact.SidekickTurnID != "" || f.fact.SidekickReportSeq != nil || f.fact.SidekickReportID != "" {
		t.Fatal("an unprompted turn marked the sidekick settlement")
	}
	// An ordinary room never marks, prompted or not.
	plain, err := aggregate.NewConversation("c_plain")
	if err != nil {
		t.Fatal(err)
	}
	f2 := newTurnFact(nil, "t_2", "c_plain", "send", valueobject.TurnOrigin{}, nil)
	f2.loaded(t.Context(), plain, nil)
	f2.sidekickTurn("t_2", true)
	f2.sidekickReport(t.Context(), convs, "c_plain")
	if f2.fact.SidekickTurnID != "" {
		t.Fatal("an ordinary room marked the sidekick settlement")
	}
}

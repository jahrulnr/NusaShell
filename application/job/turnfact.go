package job

import (
	"context"
	"log/slog"
	"sync/atomic"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// turnFactMisses counts fact publishes that found no live turn to take them —
// each one a defect: the id was wrong, or the turn sealed and evicted before
// the job finished. A lost fact is loud, never a silent fallback read.
var turnFactMisses atomic.Int64

// servedModelSink is the turn's served-model recorder: the agent attempt's
// report drain calls it on the job goroutine — never a runtime callback —
// so the fact learns what actually served without the call ledger being
// wired. A turn that never bound one (harness, studio, edit, resume,
// follow) carries none.
type servedModelSink func(string)

// servedModelKey carries the send turn's served-model sink to the agent
// attempt that drains its reports.
type servedModelKey struct{}

// withServedModelSink binds the fact's served-model recorder to the turn's
// context for the agent attempt to find at its drain.
func withServedModelSink(ctx context.Context, fn servedModelSink) context.Context {
	return context.WithValue(ctx, servedModelKey{}, fn)
}

// servedModelSinkFrom answers the turn's served-model recorder, nil when
// the turn wired none.
func servedModelSinkFrom(ctx context.Context) servedModelSink {
	fn, _ := ctx.Value(servedModelKey{}).(servedModelSink)
	return fn
}

// turnFact accumulates the finished-turn fact one turn job publishes once, at
// exit, to the live-turn surface that journaled it. The job builds it from
// the aggregate it already owns: none-before-load until the room is read,
// intended once the binding is known, resolved or fallback at dispatch. A
// turn refused before its job ran keeps the admission default — the same
// value, distinguishable from a lost publish by factsLost.
type turnFact struct {
	sink   TurnSurface
	turnID string
	convID string
	kind   string
	origin valueobject.TurnOrigin
	log    *slog.Logger

	conv         *aggregate.Conversation
	storedAgent  string
	storedProv   string
	storedModel  string
	failedBefore valueobject.TurnFailure
	hadFailure   bool
	fact         valueobject.TurnFact
}

// newTurnFact binds the fact to the turn the job runs under: opts.LiveTurn for
// a socket-admitted turn, the id the surface's Open returned for one the job
// opened itself. An empty id or a nil surface means the turn is unjournaled —
// nothing will ever hear the fact, so publish stays a no-op.
func newTurnFact(sink TurnSurface, turnID, convID, kind string, origin valueobject.TurnOrigin, log *slog.Logger) *turnFact {
	return &turnFact{
		sink:   sink,
		turnID: turnID,
		convID: convID,
		kind:   kind,
		origin: origin,
		log:    log,
		fact:   valueobject.TurnFact{Resolution: enum.TurnFactNoneBeforeLoad},
	}
}

// loaded records the room as read: the stored binding and title the turn
// started from, and the intended resolution. A turn that ends before this —
// a canceled context, a load error — keeps none-before-load and counts
// nothing.
func (f *turnFact) loaded(ctx context.Context, conv *aggregate.Conversation, projects drepo.Project) {
	if f == nil {
		return
	}
	f.conv = conv
	f.failedBefore, f.hadFailure = conv.Failure()
	f.storedAgent, f.storedProv, f.storedModel = conv.AgentID(), conv.ProviderID(), conv.ModelID()
	f.fact.Title = conv.Title()
	f.fact.Role = conv.Role()
	f.fact.LocalOnly = roomUnderLocalRule(ctx, projects, conv.ProjectID())
	f.fact.Resolution = enum.TurnFactIntended
	f.fact.BindingSource = enum.TurnBindingStored
	f.fact.Runtime = conv.Runtime()
	f.fact.AgentID, f.fact.ProviderID, f.fact.ModelID = f.storedAgent, f.storedProv, f.storedModel
}

// roomUnderLocalRule reports whether the room's project keeps model calls
// on this machine. A project that cannot be read answers true — the
// finished-turn listener withholds what it cannot place (ADR-0021 point 5).
func roomUnderLocalRule(ctx context.Context, projects drepo.Project, projectID string) bool {
	if projects == nil || projectID == "" {
		return false
	}
	p, err := projects.Get(ctx, projectID)
	if err != nil {
		return true
	}
	return p.LocalModelsOnly()
}

// bound refines the intended binding once this turn's picks are applied:
// providerID/modelID are the request's, "" meaning the room's. The effective
// binding — stored with the override applied — is what the fact carries and
// what the streak keys on; bindingSource says which side it came from.
func (f *turnFact) bound(conv *aggregate.Conversation, providerID, modelID string) {
	if f == nil {
		return
	}
	agent := conv.AgentID()
	prov, model := conv.ProviderID(), conv.ModelID()
	if providerID != "" {
		prov = providerID
	}
	if modelID != "" {
		model = modelID
	}
	f.fact.AgentID, f.fact.ProviderID, f.fact.ModelID = agent, prov, model
	f.fact.ComboID = conv.ComboID()
	f.fact.Runtime = conv.Runtime()
	f.fact.BindingSource = enum.TurnBindingStored
	if agent != f.storedAgent || prov != f.storedProv || model != f.storedModel {
		f.fact.BindingSource = enum.TurnBindingOverride
	}
}

// combo names the combo the turn runs on.
func (f *turnFact) combo(ct *comboTurn) {
	if f != nil && ct != nil {
		f.fact.ComboName = ct.walk.Combo.Name()
	}
}

// eventLine records the event line this turn answers, when the origin says
// one prompted it.
func (f *turnFact) eventLine(user entity.Message) {
	if f == nil {
		return
	}
	origin, ok := f.origin.Normalized()
	if !ok || origin.Kind != enum.TurnOriginEvent {
		return
	}
	ev := user.Event()
	if !ev.Set() {
		return
	}
	f.fact.EventName = ev.Source
	if f.fact.EventName == "" {
		f.fact.EventName = ev.Key
	}
	f.fact.EventSeverity = ev.Severity.String()
	f.fact.EventLineID = user.ID()
}

// dispatched marks the runtime chosen: resolved, or fallback when a BL-35
// cover answered — providerID/modelID then name what answered, kept in the
// fallback fields so the intended binding above them stays untouched.
// service is the billing service the route's provider endpoint belonged to
// at this moment — the resolved provider's own kind, the fallback's when a
// cover answered, unknown for an agent route.
func (f *turnFact) dispatched(providerID, modelID string, usedFallback bool, service enum.ProviderService) {
	if f == nil {
		return
	}
	if usedFallback {
		f.fact.Resolution = enum.TurnFactFallback
		f.fact.FallbackProviderID, f.fact.FallbackModelID = providerID, modelID
	} else {
		f.fact.Resolution = enum.TurnFactResolved
	}
	f.fact.DispatchedService = service
}

// switched moves the fact to the combo member that goes on with the turn: what
// an earlier member was bound to or reported describes no answer.
func (f *turnFact) switched(conv *aggregate.Conversation, rt resolvedRoute) {
	if f == nil {
		return
	}
	f.bound(conv, "", "")
	f.fact.ServedModelID = ""
	service := enum.ServiceUnknown
	if rt.prov != nil {
		service = rt.prov.ServiceKind()
	}
	f.dispatched(rt.providerID, rt.modelID, false, service)
}

// servedModel records the model the agent reported serving the turn with.
// The last nonempty report of the turn's attempts wins — each attempt's
// report drain calls once — while the intended ModelID the binding falls
// back to stays untouched. It runs on the job goroutine at the drain,
// never from a runtime callback, through the sink withServedModelSink
// binds for a send turn.
func (f *turnFact) servedModel(model string) {
	if f == nil || model == "" {
		return
	}
	f.fact.ServedModelID = model
}

// handoffTurn marks the fact when this turn is a side room's handed work:
// the room works for a lead and the turn's own input line carried the
// lead's
// handoff. An owner typing into the sidekick's thread directly, or a wake
// the room spent on its own finishes, is not the lead's work ending — and
// marking before the run is what lets a failed or stopped turn still
// settle for the lead.
func (f *turnFact) handoffTurn(turnID string, prompted bool) {
	if f == nil || f.conv == nil || !f.conv.Role().WorksForLead() || !prompted {
		return
	}
	f.fact.HandoffTurnID = turnID
}

// unmarkHandoff clears the mark when the job ends without running the
// turn — a withdrawn acceptance settles nothing for the lead, and the
// report read deferred past this point finds the mark already gone.
func (f *turnFact) unmarkHandoff() {
	if f == nil {
		return
	}
	f.fact.HandoffTurnID = ""
}

// handoffReport names where the marked turn's report landed: the last
// assistant line with closing text the handoff's window holds — the same
// rule the lead's wait reads, so a failed or stopped turn's partial reply
// is the report both sides name. The turn still holds the room, so no
// other turn can have moved it. A turn that never reached its save still
// reports no written report.
func (f *turnFact) handoffReport(ctx context.Context, convs drepo.Conversation, convID string) {
	if f == nil || f.fact.HandoffTurnID == "" {
		return
	}
	info, err := convs.Info(ctx, convID)
	if err != nil {
		return
	}
	start := max(info.MessageCount-entity.HandoffWindow, 0)
	hist, err := convs.LoadAt(ctx, convID, start, info.MessageCount)
	if err != nil {
		return
	}
	idx, ok := entity.HandoffReport(hist)
	if !ok {
		return
	}
	seq := start + idx
	f.fact.HandoffReportID = hist[idx].ID()
	f.fact.HandoffReportSeq = &seq
}

// publish is the deferred close of every turn exit, panic included: it fills
// the reply half of an event fact, then hands the fact to the surface by
// turn id. A miss is a defect — logged at error level and counted — never a
// fallback read of the store.
func (f *turnFact) publish() {
	if f == nil {
		return
	}
	// AfterText is the stored failure's own word, never a re-derivation: a
	// turn refused before its line was written leaves the room's previous
	// outcome in place, and only a failure recorded during this turn — a
	// new At — may set the flag.
	if f.conv != nil {
		if fl, ok := f.conv.Failure(); ok && f.conv.Terminal() == "failed" && (!f.hadFailure || !fl.At.Equal(f.failedBefore.At)) {
			f.fact.AfterText = fl.AfterText
		}
	}
	if f.fact.EventLineID != "" && f.conv != nil {
		// Only an answer to THIS event line counts: an assistant message from
		// an earlier turn would otherwise be reported as this turn's reply.
		afterLine := false
		for _, m := range f.conv.Messages() {
			if m.ID() == f.fact.EventLineID {
				afterLine = true
				continue
			}
			if afterLine && m.Role() == enum.RoleAssistant {
				f.fact.ReplyID = m.ID()
				f.fact.ReplyText = m.Closing()
			}
		}
	}
	if f.turnID == "" || f.sink == nil {
		return
	}
	if f.sink.PublishTurnFact(f.turnID, f.fact) {
		return
	}
	turnFactMisses.Add(1)
	log := f.log
	if log == nil {
		log = slog.Default()
	}
	log.Error("finished-turn fact found no live turn", "conversation", f.convID, "kind", f.kind, "phase", f.fact.Resolution, "turn", f.turnID)
}

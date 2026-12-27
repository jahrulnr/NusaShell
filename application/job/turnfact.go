package job

import (
	"context"
	"log/slog"
	"slices"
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
	// sidekickBoundary is the id of the last message the room held when its
	// handoff mark was taken — the turn's prompt side of the window its
	// report must come from. IDs survive compaction where slice offsets do
	// not, so the report search bounds by it, never by position alone.
	sidekickBoundary string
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
	f.fact.SidekickOf, f.fact.WorkerOf, f.fact.WatchOf = conv.SidekickOf(), conv.WorkerOf(), conv.WatchOf()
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
	f.fact.Runtime = conv.Runtime()
	f.fact.BindingSource = enum.TurnBindingStored
	if agent != f.storedAgent || prov != f.storedProv || model != f.storedModel {
		f.fact.BindingSource = enum.TurnBindingOverride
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
func (f *turnFact) dispatched(providerID, modelID string, usedFallback bool) {
	if f == nil {
		return
	}
	if usedFallback {
		f.fact.Resolution = enum.TurnFactFallback
		f.fact.FallbackProviderID, f.fact.FallbackModelID = providerID, modelID
		return
	}
	f.fact.Resolution = enum.TurnFactResolved
}

// sidekickTurn marks the fact when this turn is a sidekick's handed work:
// the room is a sidekick and the turn's own input line carried the lead's
// handoff. An owner typing into the sidekick's thread directly, or a wake
// the room spent on its own finishes, is not the lead's work ending — and
// marking before the run is what lets a failed or stopped turn still
// settle for the lead.
func (f *turnFact) sidekickTurn(turnID string, prompted bool) {
	if f == nil || f.conv == nil || f.conv.SidekickOf() == "" || !prompted {
		return
	}
	f.fact.SidekickTurnID = turnID
	if msgs := f.conv.Messages(); len(msgs) > 0 {
		f.sidekickBoundary = msgs[len(msgs)-1].ID()
	}
}

// sidekickReport names where the marked turn's report landed: the last
// assistant line with closing text written after the turn's boundary — its
// own window, so a silent handoff reports nothing rather than inheriting a
// predecessor's reply. While the boundary is still in the active tail the
// stored counts place the reply's sequence exactly; once compaction seals
// the boundary, the full history — where ids outlive the seal — bounds the
// window and the reply's index is the sequence itself. A tail the counts
// cannot vouch for falls back to the message id rather than an invented
// seq, and a turn that never reached its save keeps "no written report" —
// its partial text is not the handoff's report.
func (f *turnFact) sidekickReport(ctx context.Context, convs drepo.Conversation, convID string) {
	if f == nil || f.fact.SidekickTurnID == "" || f.sidekickBoundary == "" {
		return
	}
	msgs := f.conv.Messages()
	boundary := slices.IndexFunc(msgs, func(m entity.Message) bool { return m.ID() == f.sidekickBoundary })
	if boundary >= 0 {
		for i := len(msgs) - 1; i > boundary; i-- {
			m := msgs[i]
			if m.Role() != enum.RoleAssistant || m.Closing() == "" {
				continue
			}
			if info, err := convs.Info(ctx, convID); err == nil && info.ActiveCount == len(msgs) {
				seq := info.MessageCount - info.ActiveCount + i
				f.fact.SidekickReportSeq = &seq
			} else {
				f.fact.SidekickReportID = m.ID()
			}
			return
		}
		return
	}
	// The boundary left the active tail: compaction sealed it mid-turn.
	// LoadAt reads the sealed-plus-active history, where the id still
	// marks where this turn's window starts.
	hist, err := convs.LoadAt(ctx, convID, 0, 0)
	if err != nil {
		return
	}
	boundary = slices.IndexFunc(hist, func(m entity.Message) bool { return m.ID() == f.sidekickBoundary })
	if boundary < 0 {
		return
	}
	for i := len(hist) - 1; i > boundary; i-- {
		m := hist[i]
		if m.Role() != enum.RoleAssistant || m.Closing() == "" {
			continue
		}
		seq := i
		f.fact.SidekickReportSeq = &seq
		return
	}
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

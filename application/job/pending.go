package job

import (
	"context"
	"fmt"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	repo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// PendingOptionPicks checks a room's session-option picks against the catalog its
// agent reports now, answering the ones it still offers and a reason for each one
// it does not. One rule serves both moments: a pick is checked when it arrives
// (where a refusal is the answer) and again when the turn it waited for starts
// (where the turn must run anyway). A catalog that cannot be read is an error,
// never "anything goes".
func PendingOptionPicks(ctx context.Context, d Deps, conv *aggregate.Conversation, picks map[string]string) (kept map[string]string, dropped map[string]string, err error) {
	kept = map[string]string{}
	dropped = map[string]string{}
	if len(picks) == 0 {
		return kept, dropped, nil
	}
	if !conv.Runtime().QueriesAgentSessionOptions() {
		for id := range picks {
			dropped[id] = "the room runs no agent"
		}
		return kept, dropped, nil
	}
	if d.Agents == nil || d.AgentRuntime == nil {
		return nil, nil, apperror.New(503, "agent options are unavailable", nil)
	}
	agent, err := d.Agents.Load(ctx, conv.AgentID())
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			for id := range picks {
				dropped[id] = "the agent is gone"
			}
			return kept, dropped, nil
		}
		return nil, nil, err
	}
	opts, _, _, err := d.AgentRuntime.Options(ctx, agent, conv.ID(), conv.ModelID())
	if err != nil {
		return nil, nil, apperror.New(503, "agent options are unavailable", err)
	}
	// An option the agent will offer later is still a pick it knows: the stored
	// catalog is the memory that keeps a deferred pick alive until it
	// materializes, exactly as it does at accept time.
	var stored []dservice.AgentOption
	if d.AgentCatalog != nil {
		if cat, err := d.AgentCatalog.Catalog(ctx, conv.AgentID()); err == nil {
			stored = cat.Options
		}
	}
	ids := make([]string, 0, len(picks))
	for id := range picks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		value := picks[id]
		i := slices.IndexFunc(opts, func(o dservice.AgentOption) bool { return o.ID == id })
		j := slices.IndexFunc(stored, func(o dservice.AgentOption) bool { return o.ID == id })
		switch {
		case i >= 0 && value != "" && !opts[i].Offers(value):
			dropped[id] = fmt.Sprintf("option %q does not offer %q", id, value)
		case i < 0 && j < 0:
			dropped[id] = fmt.Sprintf("the agent offers no option %q", id)
		case i < 0 && value != "" && !stored[j].Offers(value):
			dropped[id] = fmt.Sprintf("option %q does not offer %q", id, value)
		default:
			kept[id] = value
		}
	}
	return kept, dropped, nil
}

// ApplyPendingSelection folds a room's parked pick into the conversation a turn
// just loaded: the runtime binding first (a turn runs on it), then effort and
// upstream, then the session-option picks. Every part is checked again here —
// the agent may have been upgraded, deleted, or narrowed between the pick and
// this turn — and a part that no longer holds is dropped with a notice instead
// of failing the turn. A room whose pick is stale must still answer its owner.
func ApplyPendingSelection(ctx context.Context, d Deps, conv *aggregate.Conversation, sel repo.PendingSelection, onEvent event.TurnEventHandler) error {
	beforeFusion := conv.FusionID()
	notice := func(text string) {
		slog.Warn("pending selection dropped", "conversation", conv.ID(), "why", text)
		if onEvent != nil {
			onEvent(event.NewNoticeEvent(enum.NoticeWarning, "Pick not applied", text))
		}
	}
	if sel.Binding != nil && !sel.Binding.IsZero() {
		if err := BindRuntime(ctx, d, conv, *sel.Binding); err != nil {
			notice("the runtime you picked is no longer available: " + userReason(err))
		}
	}
	// Effort and upstream are a provider call's picks, and an agent applies
	// neither. The park path refuses such a pick at the source, so a row that
	// reaches this turn was parked before that rule: an agent room drops the
	// pick with the notice a refused pick gets — applying it would store a value
	// nothing honours, and dropping it silently would hide the refusal from the
	// owner. An unset marker is no pick and is stored as the room's own.
	if conv.ComboID() != "" {
		// A combo's models bring their own settings.
		sel.Effort, sel.Upstream, sel.Options = nil, nil, nil
	}
	dropped := agentPickFields(conv.Runtime(), sel.Effort, sel.Upstream)
	if len(dropped) > 0 {
		notice(agentPickMessage(dropped) + ", so it is not applied")
	}
	if sel.Effort != nil && !slices.Contains(dropped, "effort") {
		conv.SetEffort(*sel.Effort)
	}
	if sel.Upstream != nil && !slices.Contains(dropped, "upstream") {
		conv.SetUpstream(*sel.Upstream)
	}
	// A persona deleted while its pick waited is caught when the turn reads
	// it: the room runs the default one again.
	if sel.Persona != nil {
		if err := conv.SetPersona(*sel.Persona); err != nil {
			notice("the persona you picked is not valid: " + err.Error())
		}
	}
	// A fusion deleted while its pick waited is caught when the turn reads
	// it: the room runs its lead alone.
	if sel.Fusion != nil {
		if err := conv.SetFusion(*sel.Fusion); err != nil {
			notice("the fusion you picked is not valid: " + err.Error())
		} else if err := DetachSidesForFusionChange(ctx, d, conv, beforeFusion, conv.FusionID()); err != nil {
			return apperror.New(500, "the fusion changed but its old side rooms could not be detached", err)
		}
	}
	if len(sel.Options) > 0 {
		kept, dropped, err := PendingOptionPicks(ctx, d, conv, sel.Options)
		if err != nil {
			notice(userReason(err))
			return nil
		}
		ids := make([]string, 0, len(kept))
		for id := range kept {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if err := conv.SetAgentOption(id, kept[id]); err != nil {
				notice(fmt.Sprintf("option %q: %v", id, err))
			}
		}
		droppedIDs := make([]string, 0, len(dropped))
		for id := range dropped {
			droppedIDs = append(droppedIDs, id)
		}
		slices.Sort(droppedIDs)
		for _, id := range droppedIDs {
			notice(dropped[id])
		}
	}
	return nil
}

// effortPick reports whether an effort names a pick. The unset markers ("" and
// "default") return a room to its own setting, so they are not picks.
func effortPick(e *enum.Effort) bool {
	return e != nil && !e.IsUnset()
}

// upstreamPick reports whether an upstream names a pin. "" returns the room to
// the provider's own choice, so it is not a pick.
func upstreamPick(u *string) bool {
	return u != nil && strings.TrimSpace(*u) != ""
}

// agentPickFields names the provider picks an agent room cannot take, in the
// order the owner reads them. A provider room refuses none.
func agentPickFields(kind enum.Runtime, effort *enum.Effort, upstream *string) []string {
	if kind.AcceptsProviderPicks() {
		return nil
	}
	var what []string
	if effortPick(effort) {
		what = append(what, "effort")
	}
	if upstreamPick(upstream) {
		what = append(what, "upstream")
	}
	return what
}

// agentPickMessage is the sentence a refused pick and a dropped pick share.
func agentPickMessage(what []string) string {
	return "this room runs an agent, which takes no " + strings.Join(what, " or ") + " pick"
}

// AgentPickRefusal refuses an effort or upstream pick that would land on an
// agent room: the agent takes neither, so the pick would sit in the record where
// no turn reads it. Every write path that can carry a pick asks here, before it
// stores anything. The unset markers pass, because they store nothing an agent
// room lacks.
func AgentPickRefusal(kind enum.Runtime, effort *enum.Effort, upstream *string) error {
	what := agentPickFields(kind, effort, upstream)
	if len(what) == 0 {
		return nil
	}
	return apperror.New(400, agentPickMessage(what)+": effort and upstream are settings of a provider room", nil)
}

// ComboPickRefusal refuses an effort, an upstream, or a session option picked
// for a room on a model combo: each of its models brings its own, so the pick
// would sit in the record where no turn reads it.
func ComboPickRefusal(comboID string, effort *enum.Effort, upstream *string, options int) error {
	if comboID == "" || (!effortPick(effort) && !upstreamPick(upstream) && options == 0) {
		return nil
	}
	return apperror.New(400, "this thread runs a model combo, and each of its models brings its own settings: change them in Settings → Combos", nil)
}

// userReason is the public half of an app error — what a notice may say without
// leaking a cause.
func userReason(err error) string {
	if e := apperror.As(err); e != nil && e.Error() != "" {
		return e.Error()
	}
	return err.Error()
}

// applyPendingSelection folds the room's parked pick into conv — the turn that is
// starting is the one it waited for — and tells the projection it is in play. It
// answers whether anything was taken.
//
// It reads the store directly, never a projection accessor: a filtered read would
// report "nothing pending" to the very turn that has to apply it.
// It answers the generation it took (the pick's acceptedAt) so the caller can
// clear exactly that one after its save — a pick parked while this turn ran is a
// newer generation and must survive.
func applyPendingSelection(ctx context.Context, d Deps, conv *aggregate.Conversation, onEvent event.TurnEventHandler) (consumedAt time.Time, applied bool, err error) {
	sel, ok, err := d.Convs.PendingSelection(ctx, conv.ID())
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	retainedBefore := retainedSidesSnapshot(conv)
	fusionBefore := conv.FusionID()
	if err := ApplyPendingSelection(ctx, d, conv, sel, onEvent); err != nil {
		return time.Time{}, false, err
	}
	if conv.FusionID() != fusionBefore {
		if err := d.Convs.Save(context.WithoutCancel(ctx), conv); err != nil {
			if !retainedSidesEqual(conv, retainedBefore) {
				return time.Time{}, false, apperror.New(500, "the old side detached, but the thread state could not be saved", err)
			}
			return time.Time{}, false, apperror.New(500, "the fusion changed, but the thread state could not be saved", err)
		}
		// The fusion change itself is already durable, including its retained
		// side pointer. Replaying this parked selection after a pre-model
		// failure would only repeat a change the room has already taken.
		if err := d.Convs.ClearPendingSelection(context.WithoutCancel(ctx), conv.ID(), sel.AcceptedAt); err != nil {
			slog.Warn("pending fusion selection not cleared", "conversation", conv.ID(), "error", err)
		}
	}
	if d.Turns != nil {
		d.Turns.ConsumePending(conv.ID(), sel.AcceptedAt)
	}
	return sel.AcceptedAt, true, nil
}

// clearConsumedPending drops the parked file once the turn's own save landed.
// Callers invoke it only on success: a failed save leaves the file, and the claim
// release makes the pick visible again — both honest.
func clearConsumedPending(ctx context.Context, d Deps, convID string, consumedAt time.Time, applied bool) {
	if !applied {
		return
	}
	if err := d.Convs.ClearPendingSelection(context.WithoutCancel(ctx), convID, consumedAt); err != nil {
		slog.Warn("pending selection not cleared", "conversation", convID, "error", err)
	}
}

// liveTurn answers the handler a turn job runs with: its own when it already has
// one — a socket admitted turn carries the journal the hub opened — and the
// live-turn surface's when it has none. The seal it answers runs on every exit,
// including a failed turn: a journal left open holds a pool slot and its watchers
// wait for a terminal that never comes. A wired LiveActivity then wraps whatever
// handler exists — or stands alone when none does: the tracker is a real
// subscriber, not journal capacity that may be refused, so even a turn with no
// surface and no socket handler comes back non-nil and its tool calls stay
// readable while it runs. The third answer is the turn's id — "" for a
// socket-admitted turn, whose id the job already holds as opts.LiveTurn, and
// whenever no surface opened one: the activity record never mints an id.
func liveTurn(d Deps, convID, kind string, origin valueobject.TurnOrigin, onEvent event.TurnEventHandler) (event.TurnEventHandler, func(persisted bool, err error), string) {
	handler := onEvent
	seal := func(bool, error) {}
	turnID := ""
	if onEvent == nil && d.TurnSurface != nil {
		if h, s, id := d.TurnSurface.Open(convID, kind, origin); h != nil {
			handler, seal, turnID = h, s, id
		}
	}
	if d.LiveActivity != nil {
		observe, end := d.LiveActivity.begin(convID)
		downstream := handler
		handler = func(ev event.TurnEvent) {
			observe(ev)
			if downstream != nil {
				downstream(ev)
			}
		}
		innerSeal := seal
		seal = func(persisted bool, err error) {
			end()
			innerSeal(persisted, err)
		}
	}
	return handler, seal, turnID
}

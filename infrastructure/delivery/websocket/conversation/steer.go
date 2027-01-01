package wsconversation

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"strings"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// turnOutcome records the emitted terminal verdict so a late
// turn.resync_required can replay the stored outcome instead of a bare
// frame.
type turnOutcome struct {
	typ     string // "completed" or "failed"
	payload terminalPayload
}

// steerAckFrame is the unsequenced command reply for turn.steer — it
// answers the issuing socket only. The journaled sequenced ack stays
// the watcher-visible record for a live turn; a terminal turn's ack is
// this direct reply alone, carrying the disposition the durable record
// proved. Retries and unattached issuers get this reply so an accepted
// submission is never indistinguishable from silence, and re-acks can
// never burn the bounded journal.
func steerAckFrame(requestID, convID, turnID, inputID, disposition string) serverFrame {
	return serverFrame{
		Type:           "turn.steer_ack",
		RequestID:      requestID,
		ConversationID: convID,
		TurnID:         turnID,
		Payload:        steerInputPayload{InputID: inputID, Disposition: disposition},
	}
}

// steerRecalledFrame is the unsequenced command reply for
// turn.steer_recall — same contract as steerAckFrame.
func steerRecalledFrame(requestID, convID, turnID, inputID string) serverFrame {
	return serverFrame{
		Type:           "turn.steer_recalled",
		RequestID:      requestID,
		ConversationID: convID,
		TurnID:         turnID,
		Payload:        steerInputPayload{InputID: inputID},
	}
}

// steerFingerprint is what a retried requestId is compared against: the same
// complete input re-acks, a different one is refused. The hub does not keep
// the input — the mailbox that holds it does.
func steerFingerprint(p messageInputPayload) uint64 {
	raw, err := json.Marshal(p)
	if err != nil {
		return 0
	}
	h := fnv.New64a()
	h.Write(raw)
	return h.Sum64()
}

// steeringSnapshotLocked reads the turn's accepted submissions in order — the
// bounded snapshot terminal and resync frames carry. It is a projection of
// what this turn reported (ack, fold, recall), not a mailbox: the inputs live
// with the worker that folds them. Callers hold h.mu.
func (t *turn) steeringSnapshotLocked() []steerStatePayload {
	if t.live == nil {
		return nil
	}
	return t.live.steerSnapshot()
}

// resyncForLocked builds the resync_required body for a found turn:
// "active" while it runs, the stored terminal verdict once finished —
// the retained outcome replays instead of a bare frame. Callers hold
// h.mu.
func (h *Hub) resyncForLocked(t *turn) resyncPayload {
	p := resyncPayload{Steering: t.steeringSnapshotLocked()}
	if t.terminal && t.outcome != nil {
		p.Turn = t.outcome.typ
		p.Terminal = &t.outcome.payload
	} else {
		// An active turn replays its clock and the bounded live
		// snapshot — a watcher that lost the journal still sees every
		// part produced so far, marked when content had to drop.
		p.Turn = "active"
		p.StartedAt = t.startedAt.UnixMilli()
		p.Steerable = h.steerableLocked(t)
		if t.clock != "" {
			p.Clock = t.clock
		}
		if t.promptedAt > 0 {
			at := t.promptedAt
			p.PromptedAt = &at
		}
		if t.lastUpdateAt > 0 {
			at := t.lastUpdateAt
			p.LastUpdateAt = &at
		}
		if t.live != nil {
			p.Parts = append([]*livePart{}, t.live.parts...)
			p.Dropped = t.live.dropped
			p.Phase = t.live.phase
			boundSnapshot(&p, t.live.committed)
		}
	}
	return p
}

// boundSnapshot keeps the resync frame under the outbound cap. The
// doc's byte accounting already covers card payloads, but it is an
// estimate — the marshaled size of the parts is the last honest bound:
// drop the oldest until the snapshot fits, counting each release so the
// client states recovery was partial. durable is how many leading parts
// the record already holds: releasing one of those costs the tab
// nothing, so it is not counted.
func boundSnapshot(p *resyncPayload, durable int) {
	// Envelope, steering snapshot, and terminal headroom — the payload
	// budget stays well under maxFrameBytes.
	const budget = maxFrameBytes - 32<<10
	sizes := make([]int, len(p.Parts))
	total := 0
	for i, part := range p.Parts {
		raw, err := json.Marshal(part)
		if err != nil {
			raw = []byte{'{', '}'}
		}
		sizes[i] = len(raw)
		total += sizes[i]
	}
	for total > budget && len(p.Parts) > 0 {
		total -= sizes[0]
		if durable <= 0 {
			p.Dropped += sizes[0]
		}
		durable--
		p.Parts = p.Parts[1:]
		sizes = sizes[1:]
	}
}

// turnSteer submits one input into the exact turn's mailbox. The
// command's requestId becomes the input's inputId. The hub keeps no mailbox:
// the input goes to the worker that owns the turn — by the turn id, so it
// lands on this turn whether it is queued or already running — and the ack
// journals that acceptance. The turn's own state decides the rest: claimed
// before the next model call folds it, and text still waiting when the turn
// answers becomes the next turn.
func (h *Hub) turnSteer(c *conn, cmd command) {
	if cmd.AfterSeq != nil {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer accepts no afterSeq"))
		return
	}
	if len(cmd.RequestID) > maxControlRequestIDBytes {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer requestId exceeds the control bound"))
		return
	}
	convID, ok := commandConvID(c, cmd)
	if !ok {
		return
	}
	if valueobject.ValidID(cmd.TurnID) != nil {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer requires a valid turnId"))
		return
	}
	var payload messageInputPayload
	if cmd.Payload == nil || !decodeStrict(cmd.Payload, &payload) {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer payload is invalid"))
		return
	}
	// Input resolution may read uploaded files — keep it outside h.mu.
	in, ok := h.resolveMessageInput(c, cmd, convID, payload)
	if !ok {
		return
	}
	if in.Empty() {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer requires text or attachments"))
		return
	}
	fingerprint := steerFingerprint(payload)
	h.mu.Lock()
	t, found := h.turns[cmd.TurnID]
	terminal := !found || t.terminal || t.conversationID != convID
	if !terminal && (!t.kind.takesSteering() || h.jobControlSteer == nil) {
		h.mu.Unlock()
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "that turn does not take steering"))
		return
	}
	if found && t.conversationID != convID {
		// The id names another room's turn — this conversation has no
		// such turn, and its reservations are not this client's to dedupe.
		h.mu.Unlock()
		c.push(errorFrame(cmd.RequestID, "not_found", "no live turn with that id"))
		return
	}
	inputState := h.jobControlInputState
	if terminal {
		h.mu.Unlock()
		h.answerSteerLate(c, cmd, convID, t, fingerprint, inputState)
		return
	}
	if prev, dup := t.live.steerInput(cmd.RequestID); dup {
		h.mu.Unlock()
		h.answerSteerDup(c, cmd, convID, t.id, prev, fingerprint)
		return
	}
	if len(t.live.steers) >= maxSteerInputs {
		h.mu.Unlock()
		c.push(errorFrame(cmd.RequestID, "queue_full", "turn steering submission bound reached"))
		return
	}
	// Reserve the id before the forward so a concurrent retry cannot
	// submit the same input twice; the entry settles with the forward's
	// verdict and is dropped if the worker refuses it.
	entry, _ := t.live.acceptSteer(cmd.RequestID, fingerprint)
	turnID := t.id
	steerJob := h.jobControlSteer
	h.mu.Unlock()

	// The input remembers which request submitted it: the user message the
	// fold writes carries the id, so a reloaded history and the journal's live
	// bubble name the same submission.
	in.InputID = cmd.RequestID
	receipt, accepted, err := steerJob(convID, turnID, in)

	// Every acknowledgement that can name an accepted input consults the
	// durable record outside every hub lock: the mailbox receipt lags the
	// record's recall and persistence, so the record is the word the ack
	// linearizes on. A delivery error consults only when it could have
	// committed — a proven store failure is internal only while no record
	// stands; anything unproven is outcome_unknown, never a refusal.
	fwdOutcome := steerOutcome{}
	if err != nil {
		fwdOutcome = steerErrorOutcome(err)
	}
	var state appconversation.SteerInputState
	if inputState != nil && ((accepted && receipt != nil) || fwdOutcome.code == "internal") {
		state = inputState(convID, turnID, cmd.RequestID)
	}

	// Classify and settle under one hold whenever the verdict needs no
	// I/O: the entry's outcome and done close together, so a duplicate
	// waiting on the reservation never reads a half-written verdict, and
	// the journaled ack emits exactly once, here. A delivery error maps
	// before the turn's liveness is even consulted — a conflict, a
	// recalled input, or a store failure can never read as not_found or
	// the unsteerable fallback.
	h.mu.Lock()
	cur, found := h.turns[turnID]
	alive := found && !cur.terminal && cur.conversationID == convID
	var outcome steerOutcome
	needRecall := false
	switch {
	case err != nil:
		outcome = fwdOutcome
		// A proven absence keeps the write failure's own answer — internal
		// is honest only while the store definitively holds no record.
		// Anything else the record reports decides: a standing record
		// proves the acceptance committed, a recall is gone, and an
		// unanswerable read is outcome_unknown — never a refusal.
		if state != "" && state != appconversation.SteerInputAbsent {
			if durable, ok := durableSteerOutcome(state, !alive); ok {
				outcome = durable
			}
		}
	case !alive:
		if durable, ok := durableSteerOutcome(state, true); ok {
			// The record answered: a still-queued input acks with its
			// disposition, a consumed one reports gone or unknown — all
			// direct replies, never journaled after terminal.
			outcome = durable
		} else {
			outcome = steerOutcome{code: "not_found", message: "no live turn with that id"}
			// An accepted input still stands — its durable record and its
			// mailbox copy — so not_found is only honest once the
			// withdrawal is confirmed below. An unconsulted state (no
			// durable queue wired, or a forward that never accepted) is
			// the only case that still withdraws.
			needRecall = accepted
		}
	case !accepted || receipt == nil:
		outcome = steerOutcome{code: "invalid_argument", message: "that turn does not take steering"}
	case state == appconversation.SteerInputRecalled:
		// The record's recall committed after the mailbox accepted —
		// durable truth beats the receipt that has not caught up.
		outcome = steerOutcome{code: "gone", message: "steering input was recalled"}
	case state == appconversation.SteerInputAbsent || state == appconversation.SteerInputUnknown:
		outcome = steerOutcome{code: "outcome_unknown", message: "Could not confirm whether the steering input was accepted."}
	case (state == "" || state == appconversation.SteerInputNone) && receipt.State() == appjob.SteeringRecalled:
		// A tray recall withdrew the record and the mailbox copy without
		// journaling turn.steer_recalled — the receipt is the live truth.
		// The check is the ephemeral path's alone: a durable submission's
		// snapshot already decided, and a stale read must not be
		// overwritten by the receipt that moved after it.
		outcome = steerOutcome{code: "gone", message: "steering input was recalled"}
	default:
		outcome = steerOutcome{accepted: true}
	}
	if !needRecall {
		h.settleSteerLocked(t, c, entry, receipt, &outcome)
		h.mu.Unlock()
		h.replySteerOutcome(c, cmd, convID, turnID, outcome)
		return
	}
	h.mu.Unlock()

	// The one verdict that needs I/O, kept outside every hub lock: the
	// turn ended between the forward and the ack. A failed withdrawal —
	// or no withdrawal path at all — is a storage answer, never the
	// fallback-safe not_found.
	if recall := h.jobControlRecall; recall == nil {
		outcome = steerOutcome{code: "internal", message: "could not withdraw the steering input"}
	} else if rerr := recall(convID, turnID, cmd.RequestID); rerr != nil {
		outcome = steerOutcome{code: "internal", message: "could not withdraw the steering input"}
	}

	h.mu.Lock()
	h.settleSteerLocked(t, c, entry, receipt, &outcome)
	h.mu.Unlock()
	h.replySteerOutcome(c, cmd, convID, turnID, outcome)
}

// steerOutcome is the settled verdict of one steering forward. Every
// duplicate that waited on the in-flight submission answers the same
// result, each under its own requestId; accepted carries no code — the
// ack is the answer. disposition rides the direct ack only when the
// turn already ended: "queued" while the record still waits on the
// room, "persisted" once its line committed. notifyIssuer marks an
// accepted verdict whose issuer was not subscribed when the journaled
// ack emitted — or whose turn is terminal, where no journaled ack ever
// exists — so it still needs the direct reply.
type steerOutcome struct {
	accepted     bool
	code         string
	message      string
	disposition  string
	notifyIssuer bool
}

// durableSteerOutcome maps the durable record's authoritative status to
// the wire verdict for a submission the input queue may hold. handled is
// false for SteerInputNone — this composition keeps no durable queue, so
// the receipt path alone decides — and for a read the caller never ran.
// The map never produces not_found: an acceptance whose record cannot be
// proven is outcome_unknown, and a proven recall is gone.
func durableSteerOutcome(state appconversation.SteerInputState, terminal bool) (steerOutcome, bool) {
	switch state {
	case appconversation.SteerInputWaiting, appconversation.SteerInputHeld, appconversation.SteerInputClaimed:
		outcome := steerOutcome{accepted: true}
		if terminal {
			outcome.disposition = "queued"
		}
		return outcome, true
	case appconversation.SteerInputPersisted:
		outcome := steerOutcome{accepted: true}
		if terminal {
			outcome.disposition = "persisted"
		}
		return outcome, true
	case appconversation.SteerInputRecalled:
		return steerOutcome{code: "gone", message: "steering input was recalled"}, true
	case appconversation.SteerInputAbsent, appconversation.SteerInputUnknown:
		return steerOutcome{code: "outcome_unknown", message: "Could not confirm whether the steering input was accepted."}, true
	}
	return steerOutcome{}, false
}

// steerErrorOutcome maps a delivery refusal to the wire verdict every
// waiter on the submission answers. The sentinel checks run before the
// status fallbacks so a wrapped sentinel keeps its own answer.
func steerErrorOutcome(err error) steerOutcome {
	switch {
	case errors.Is(err, entity.ErrInputConflict):
		return steerOutcome{code: "invalid_argument", message: "steering requestId reused with different input"}
	case errors.Is(err, entity.ErrInputRecalled):
		return steerOutcome{code: "gone", message: "steering input was recalled"}
	case errors.Is(err, entity.ErrQueueFull) || apperror.As(err).StatusCode() == http.StatusTooManyRequests:
		return steerOutcome{code: "queue_full", message: "the room's input queue is full"}
	case apperror.As(err).StatusCode() == http.StatusNotFound:
		return steerOutcome{code: "not_found", message: "no live turn with that id"}
	case apperror.As(err).StatusCode() < http.StatusInternalServerError:
		return steerOutcome{code: "invalid_argument", message: apperror.As(err).Error()}
	default:
		return steerOutcome{code: "internal", message: "could not accept the steering input"}
	}
}

// settleSteerLocked writes the forward's verdict onto the reservation and
// closes it — outcome first, done second, so a waiter never observes the
// close before the verdict. An accepted input stays as the dedupe record
// later retries answer from, with its receipt; a recalled one stays marked
// recalled; an outcome_unknown stays too — the unproven verdict is the
// dedupe record, so a retry hears the same answer instead of a guess;
// every other refusal drops the reservation so a retry re-attempts fresh.
// A live turn's accepted verdict also journals the ack, once, and marks
// whether the issuing socket still needs its direct reply — both decided
// in this hold so no subscription change can slip between them. A
// terminal turn's journal is sealed: its ack is the direct reply alone,
// so nothing emits and the issuer always needs it. Callers hold h.mu.
func (h *Hub) settleSteerLocked(t *turn, issuer *conn, entry *steerInput, receipt *appjob.SteeringReceipt, outcome *steerOutcome) {
	if entry == nil {
		return
	}
	if t.live != nil {
		for i, s := range t.live.steers {
			if s != entry {
				continue
			}
			s.outcome = outcome
			switch {
			case outcome.accepted:
				s.receipt = receipt
				if t.terminal {
					outcome.notifyIssuer = true
				} else {
					h.emitLocked(t, "turn.steer_ack", steerInputPayload{InputID: entry.InputID}, false)
					if _, subscribed := t.subscribed[issuer]; !subscribed {
						outcome.notifyIssuer = true
					}
				}
			case outcome.code == "gone":
				s.State = string(appjob.SteeringRecalled)
			case outcome.code == "outcome_unknown":
				// The status read failed: keep the reservation — a retry
				// answers the same unproven verdict, and the entry is not
				// dropped into a fresh submit that could double the input.
				// The journaled state says unknown so a resync or terminal
				// snapshot reports the same unproven word the client kept.
				s.State = "unknown"
			default:
				t.live.steers = append(t.live.steers[:i], t.live.steers[i+1:]...)
			}
			close(s.done)
			return
		}
	}
	// The reservation is no longer in the doc — still release its waiters.
	entry.outcome = outcome
	close(entry.done)
}

// replySteerOutcome answers the issuing command from the settled verdict.
// An accepted input's ack reaches an unsubscribed issuer — or a terminal
// turn's issuer, whose ack is never journaled — directly; a subscribed
// live issuer already has the journaled copy.
func (h *Hub) replySteerOutcome(c *conn, cmd command, convID, turnID string, outcome steerOutcome) {
	if !outcome.accepted {
		c.push(errorFrame(cmd.RequestID, outcome.code, outcome.message))
		return
	}
	if outcome.notifyIssuer {
		c.push(steerAckFrame(cmd.RequestID, convID, turnID, cmd.RequestID, outcome.disposition))
	}
}

// steerTargetLocked resolves the turn a steering command names: a live turn of
// this room that the worker can still reach. Callers hold h.mu.
func (h *Hub) steerTargetLocked(convID, turnID string) (*turn, serverFrame, bool) {
	t, found := h.turns[turnID]
	if !found || t.terminal || t.conversationID != convID {
		return nil, errorFrame("", "not_found", "no live turn with that id"), true
	}
	if !t.kind.takesSteering() || h.jobControlSteer == nil {
		return nil, errorFrame("", "invalid_argument", "that turn does not take steering"), true
	}
	return t, serverFrame{}, false
}

// answerSteerDup answers a retried submission: a different input under the
// same id conflicts immediately — even while the original is still being
// accepted — while an identical one waits outside every hub lock for the
// original forward's verdict, then answers the same result under this
// command's own requestId.
func (h *Hub) answerSteerDup(c *conn, cmd command, convID, turnID string, prev *steerInput, fingerprint uint64) {
	if prev.fingerprint != fingerprint {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "steering requestId reused with different input"))
		return
	}
	select {
	case <-prev.done:
	case <-c.done:
		return
	}
	h.answerSteerSettled(c, cmd, convID, turnID, prev)
}

// answerSteerSettled replies to a duplicate from the verdict the original
// forward settled — the same error or accepted result, this command's
// requestId. An accepted verdict is never answered from the mailbox
// receipt alone: the durable record re-decides it on every retry, so a
// recall or persistence that committed after the first ack is the answer
// this retry hears. A settled outcome_unknown is not a permanent verdict
// either — the same re-read resolves it to accepted, recalled, or the
// still-unproven word, and the reservation is never resubmitted. The
// status read is a snapshot — the ack linearizes at it — and the turn's
// liveness is rechecked after the read, immediately before the response
// is built, so a turn that ended meanwhile still gets its disposition.
func (h *Hub) answerSteerSettled(c *conn, cmd command, convID, turnID string, prev *steerInput) {
	out := prev.outcome
	if out == nil {
		c.push(errorFrame(cmd.RequestID, "internal", "could not accept the steering input"))
		return
	}
	if !out.accepted && out.code != "outcome_unknown" {
		c.push(errorFrame(cmd.RequestID, out.code, out.message))
		return
	}
	stateFn := h.inputStateFn()
	var state appconversation.SteerInputState
	if stateFn != nil {
		state = stateFn(convID, turnID, prev.InputID)
	}
	terminal := h.turnTerminal(turnID)
	if durable, ok := durableSteerOutcome(state, terminal); ok {
		if !durable.accepted {
			c.push(errorFrame(cmd.RequestID, durable.code, durable.message))
			return
		}
		c.push(steerAckFrame(cmd.RequestID, convID, turnID, prev.InputID, durable.disposition))
		return
	}
	if !out.accepted {
		c.push(errorFrame(cmd.RequestID, out.code, out.message))
		return
	}
	h.mu.Lock()
	recalled := prev.recalled()
	h.mu.Unlock()
	if recalled {
		c.push(errorFrame(cmd.RequestID, "gone", "steering input was recalled"))
		return
	}
	c.push(steerAckFrame(cmd.RequestID, convID, turnID, prev.InputID, ""))
}

// inputStateFn and turnTerminal read the two hub fields the durable
// acknowledgement path needs — each under its own brief hold, never held
// across the storage read the caller makes next.
func (h *Hub) inputStateFn() func(convID, turnID, inputID string) appconversation.SteerInputState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.jobControlInputState
}

func (h *Hub) turnTerminal(turnID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, found := h.turns[turnID]
	return !found || t.terminal
}

// answerSteerLate answers a turn.steer that names a turn with no live
// reservation path: the turn ended, or its journal is gone entirely.
// A retained terminal turn still knows its submissions, so a retry
// dedupes against the reservation exactly as a live one would —
// fingerprint conflicts and the settled verdict included. When nothing
// remains to prove what the id meant, the durable record is the only
// authority: a proven recall is gone, and everything else is
// outcome_unknown — never a guess from the id, never a fallback-safe
// not_found, never a fresh submit under a new id.
func (h *Hub) answerSteerLate(c *conn, cmd command, convID string, t *turn, fingerprint uint64, stateFn func(convID, turnID, inputID string) appconversation.SteerInputState) {
	if t != nil && t.conversationID == convID {
		h.mu.Lock()
		terminal := t.terminal
		var prev *steerInput
		var known bool
		if terminal && t.live != nil {
			prev, known = t.live.steerInput(cmd.RequestID)
		}
		h.mu.Unlock()
		if terminal {
			if !known {
				// The retained journal proves this turn never accepted the id.
				c.push(errorFrame(cmd.RequestID, "not_found", "no steering input with that id"))
				return
			}
			if prev.fingerprint != fingerprint {
				c.push(errorFrame(cmd.RequestID, "invalid_argument", "steering requestId reused with different input"))
				return
			}
			select {
			case <-prev.done:
			case <-c.done:
				return
			}
			h.answerSteerSettled(c, cmd, convID, t.id, prev)
			return
		}
	}
	if stateFn == nil {
		c.push(errorFrame(cmd.RequestID, "outcome_unknown", "Could not confirm whether the steering input was accepted."))
		return
	}
	switch stateFn(convID, cmd.TurnID, cmd.RequestID) {
	case appconversation.SteerInputRecalled:
		c.push(errorFrame(cmd.RequestID, "gone", "steering input was recalled"))
	default:
		c.push(errorFrame(cmd.RequestID, "outcome_unknown", "Could not confirm whether the steering input was accepted."))
	}
}

// turnSteerRecall withdraws one exact submitted input while it is still
// pending — claimed or persisted input answers not_found and is never
// restored, while a withdrawn input re-emits the journaled
// turn.steer_recalled so a lost ack reconciles idempotently. The worker owns
// the input; the hub only journals the answer.
func (h *Hub) turnSteerRecall(c *conn, cmd command) {
	if cmd.AfterSeq != nil {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer_recall accepts no afterSeq"))
		return
	}
	if len(cmd.RequestID) > maxControlRequestIDBytes {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer_recall requestId exceeds the control bound"))
		return
	}
	convID, ok := commandConvID(c, cmd)
	if !ok {
		return
	}
	if valueobject.ValidID(cmd.TurnID) != nil {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer_recall requires a valid turnId"))
		return
	}
	var payload steerRecallCommandPayload
	if cmd.Payload == nil || !decodeStrict(cmd.Payload, &payload) || strings.TrimSpace(payload.InputID) == "" {
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "turn.steer_recall requires a payload.inputId"))
		return
	}
	h.mu.Lock()
	t, refusal, done := h.steerTargetLocked(convID, cmd.TurnID)
	if done {
		h.mu.Unlock()
		refusal.RequestID = cmd.RequestID
		c.push(refusal)
		return
	}
	recall := h.jobControlRecall
	if recall == nil {
		h.mu.Unlock()
		c.push(errorFrame(cmd.RequestID, "invalid_argument", "that turn does not take steering"))
		return
	}
	prev, known := t.live.steerInput(payload.InputID)
	if !known {
		h.mu.Unlock()
		// This turn never accepted that id: nothing to withdraw, and the
		// worker is not asked about an input the journal never saw.
		c.push(errorFrame(cmd.RequestID, "not_found", "no steering input with that id"))
		return
	}
	if prev.recalled() {
		h.mu.Unlock()
		// Withdrawn already — dedupe the success idempotently: the recall
		// journals once; retries answer the issuer only.
		c.push(steerRecalledFrame(cmd.RequestID, convID, cmd.TurnID, payload.InputID))
		return
	}
	turnID := t.id
	h.mu.Unlock()

	// An in-flight reservation has no verdict yet: wait for the accept's
	// outcome outside every hub lock, then recall only what the turn
	// actually accepted. A failed or conflicting forward owns no input
	// this recall may withdraw — reaching for the id anyway could pull
	// the same id's record out from under the turn that does hold it.
	select {
	case <-prev.done:
	case <-c.done:
		return
	}
	h.mu.Lock()
	recalled := prev.recalled()
	accepted := prev.outcome != nil && prev.outcome.accepted
	unproven := prev.outcome != nil && prev.outcome.code == "outcome_unknown"
	h.mu.Unlock()
	if recalled {
		// The verdict itself was a withdrawal — answer the recall the
		// same idempotent success a second recall would.
		c.push(steerRecalledFrame(cmd.RequestID, convID, cmd.TurnID, payload.InputID))
		return
	}
	if !accepted && !unproven {
		c.push(errorFrame(cmd.RequestID, "not_found", "no steering input with that id"))
		return
	}
	if unproven {
		// The accept's verdict was never proven, so the journal cannot
		// say whether a record stands to withdraw. The durable record —
		// which also proves the input is this room's and this turn's —
		// decides: only a status that permits withdrawal lets the recall
		// proceed, a proven recall answers idempotently, a consumed
		// record is not_found, and an unreadable one refuses without
		// pretending the input was withdrawn. The reservation is never
		// resubmitted to the mailbox.
		stateFn := h.inputStateFn()
		if stateFn == nil {
			c.push(errorFrame(cmd.RequestID, "internal", "could not withdraw the input"))
			return
		}
		switch stateFn(convID, turnID, payload.InputID) {
		case appconversation.SteerInputRecalled:
			c.push(steerRecalledFrame(cmd.RequestID, convID, turnID, payload.InputID))
			return
		case appconversation.SteerInputWaiting, appconversation.SteerInputHeld,
			appconversation.SteerInputAbsent, appconversation.SteerInputNone:
			// Withdrawal is permitted — the record still waits, none
			// stands for the mailbox half to decide, or this
			// composition keeps no durable queue at all.
		case appconversation.SteerInputClaimed, appconversation.SteerInputPersisted:
			c.push(errorFrame(cmd.RequestID, "not_found", "steering input already consumed"))
			return
		default:
			c.push(errorFrame(cmd.RequestID, "internal", "could not withdraw the input"))
			return
		}
	}

	if err := recall(convID, turnID, payload.InputID); err != nil {
		// Only a committed withdrawal may answer turn.steer_recalled
		// (ADR-0006 §1): a record already consumed, or one this turn never
		// held, is not_found, and a store that could not withdraw it is an
		// internal failure the caller must not read as a withdrawn input.
		if apperror.As(err).StatusCode() < http.StatusInternalServerError {
			c.push(errorFrame(cmd.RequestID, "not_found", "steering input already consumed"))
			return
		}
		c.push(errorFrame(cmd.RequestID, "internal", "could not withdraw the input"))
		return
	}

	h.mu.Lock()
	t, found := h.turns[turnID]
	if !found || t.conversationID != convID {
		h.mu.Unlock()
		// The withdrawal already committed — the turn's journal sealed
		// while the recall was in flight, so the answer is the direct
		// frame alone and nothing appends after terminal. Answering
		// not_found here would deny a recall that provably happened.
		c.push(steerRecalledFrame(cmd.RequestID, convID, turnID, payload.InputID))
		return
	}
	// The live doc still learns the withdrawal — snapshots and resyncs
	// report the same recalled word the journaled path would have — but
	// a terminal turn's journal is sealed: no frame appends, and the
	// issuer's answer is the direct reply alone.
	t.live.steerState(payload.InputID, string(appjob.SteeringRecalled))
	if t.terminal {
		h.mu.Unlock()
		c.push(steerRecalledFrame(cmd.RequestID, convID, turnID, payload.InputID))
		return
	}
	h.emitLocked(t, "turn.steer_recalled", steerInputPayload{InputID: payload.InputID}, false)
	if _, subscribed := t.subscribed[c]; !subscribed {
		c.push(steerRecalledFrame(cmd.RequestID, convID, turnID, payload.InputID))
	}
	h.mu.Unlock()
}

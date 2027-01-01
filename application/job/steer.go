package job

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ErrMailboxFull answers a submission the mailbox has no room for. Nothing was
// buffered: the caller reports the refusal instead of losing the input.
var (
	ErrMailboxFull = errors.New("steering mailbox full")
	// ErrMailboxClosed answers a submission after the owning turn stopped
	// reading the mailbox. Nothing was buffered: the caller falls back to the
	// room queue instead of losing the input inside a dead turn.
	ErrMailboxClosed = errors.New("steering mailbox closed")
	// ErrRelayRecordMissing refuses a relayed input whose accepting room did not
	// write its provenance line first.
	ErrRelayRecordMissing = errors.New("relayed input has no acceptance record")
	// ErrSteerNotAdmitted refuses a channel input the running turn may not fold
	// (ADR-0015 §7); the caller queues it instead.
	ErrSteerNotAdmitted = errors.New("steering input not admitted to this turn")
)

// SteeringState is the outcome slot one submitted input occupies.
// Pending input still waits in the mailbox and can be recalled; claimed
// input was drained by the turn loop but its user line has not committed
// yet; persisted input is in history; recalled input was withdrawn
// before claim.
type SteeringState string

const (
	SteeringPending   SteeringState = "pending"
	SteeringClaimed   SteeringState = "claimed"
	SteeringPersisted SteeringState = "persisted"
	SteeringRecalled  SteeringState = "recalled"
)

// SteeringReceipt tracks one submitted input through claim and
// persistence. Transitions are driven by the owning mailbox under its
// lock, or by the turn loop after claim — never the reverse direction —
// so State reads stay lock-free.
type SteeringReceipt struct {
	state atomic.Value // SteeringState
}

func newSteeringReceipt() *SteeringReceipt {
	r := &SteeringReceipt{}
	r.state.Store(SteeringPending)
	return r
}

// State reports the input's last recorded outcome. A receipt the turn
// loop claimed but never committed stays claimed — the caller reads
// that as "unconsumed" rather than guessing. A zero-value receipt
// holds no recorded transition; it reports pending — benign, and
// Recall still rejects it (nothing buffered matches it).
func (r *SteeringReceipt) State() SteeringState {
	if s, ok := r.state.Load().(SteeringState); ok {
		return s
	}
	return SteeringPending
}

// markPersisted flips a claimed receipt once its user line committed —
// AppendMessage's bool decides, even when it also returned an error.
func (r *SteeringReceipt) markPersisted() {
	r.state.Store(SteeringPersisted)
}

// markRecalled flips a pending receipt withdrawn before claim.
func (r *SteeringReceipt) markRecalled() {
	r.state.Store(SteeringRecalled)
}

// markClaimed flips a pending receipt drained by the turn loop.
func (r *SteeringReceipt) markClaimed() {
	r.state.Store(SteeringClaimed)
}

// steeringEntry is one buffered input — text with its optional
// selections, uploads and page marks — plus the optional receipt
// tracking its outcome (receipt-free on the CLI's push path).
//
// record is the line already written for this input when the room's accept path
// persisted it (an agent room's provenance row). A turn that later delivers the
// same input must USE that line: one accepted message is one line, so nothing
// downstream may write a second one for the same words.
type steeringEntry struct {
	input   valueobject.UserInput
	receipt *SteeringReceipt
	record  *entity.Message
	// judged marks an entry whose UserPromptSubmit hooks already ran, so the
	// follow-up claim never judges one message twice (ADR-0023 §8). requeue
	// carries it along.
	judged bool
	// fusion is the arrival record this entry wrote when it was accepted;
	// the mailbox's recall paths mark it so a withdrawn input is never
	// reported to a fusion wait.
	fusion *fusionArrival
}

// fusionArrival is one accepted input's arrival facts plus what a later
// recall can still reach: the receipt a SubmitBefore input carries (nil on
// the receipt-free push path) and the withdrawn mark the mailbox's own
// recall paths set when the input leaves pending undelivered. A fusion
// wait reports the newest arrival that can still be delivered — a recalled
// steer, or one a hook or claim rejection marked recalled, is never
// reported, and an earlier still-valid one can be instead.
type fusionArrival struct {
	arrival   valueobject.InputArrival
	receipt   *SteeringReceipt
	withdrawn bool
}

// SteeringInput is the exact-turn mid-turn input mailbox shared by the
// CLI's out-of-band steer path and transports that bind one mailbox per
// admitted turn (SendOptions.Steering). Entries carry text plus an
// optional receipt; the turn loop claims pending entries atomically at
// inference safe points — after a tool result persisted, before the
// next provider call — then marks each persisted only once its user
// line commits. The owning job seals the mailbox when the turn stops
// reading it: entries still pending at that moment are rescued onward,
// and later submissions are refused instead of disappearing into a turn
// that no longer exists. The lock never covers I/O or callbacks: claim is
// a state flip under the lock, persistence writes and event emission
// happen after it releases.
type SteeringInput struct {
	mu      sync.Mutex
	pending []steeringEntry
	// detached holds the entries seal moved out for the rescue. The mailbox
	// is closed to new work, but each entry's receipt stays reachable until
	// the box dies: a recall landing in the seal-to-rescue window still
	// marks the submission withdrawn, so a later retry answers gone — never
	// a stale ack for input the owner pulled back.
	detached []steeringEntry
	closed   bool
	// gate is the running turn's say on whether one channel-sourced input
	// may fold in (ADR-0015 §7); nil means no channel input folds.
	gate func(valueobject.UserInput) bool
	// signal wakes a turn that can deliver input as it arrives (an
	// agent that takes steering mid-turn).
	signal chan struct{}
	// The fusion arrivals: fusionSeq counts the inputs this turn
	// accepted, fusionArrivals keeps each one's arrival facts for the
	// wait's newest-still-valid read, and fusionCursor is the highest
	// sequence a fusion wait already released on. Per mailbox, so a steer
	// accepted into a queued turn belongs to that turn and never releases
	// a sibling's wait. The records die with the mailbox at turn end.
	fusionSeq      uint64
	fusionArrivals []*fusionArrival
	fusionCursor   uint64
}

// bindGate sets the check a channel-sourced input must pass before this
// mailbox buffers it. Without a gate a channel-sourced input is refused:
// a turn that never said who it serves folds no one in.
func (s *SteeringInput) bindGate(gate func(valueobject.UserInput) bool) {
	s.mu.Lock()
	s.gate = gate
	s.mu.Unlock()
}

// NewSteeringInput creates an empty mailbox.
func NewSteeringInput() *SteeringInput { return &SteeringInput{} }

// Available reports whether the mailbox still takes input and whether one more
// input fits right now. It is a preflight for accept paths that must not write
// before a refusal; SubmitBefore still enforces the same decision atomically.
func (s *SteeringInput) Available(limit int) (open, room bool) { return s.available(limit) }

// waiting reports whether an input still waits in the mailbox — the steered
// message a Stop hook steps behind (ADR-0023 §8).
func (s *SteeringInput) waiting() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending) > 0
}

// available is Available's lock-covered body, for jobs that already know their
// capacity.
func (s *SteeringInput) available(limit int) (open, room bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, false
	}
	return true, limit <= 0 || len(s.pending) < limit
}

// Submit buffers input — text and its optional selected references,
// uploads and annotations — and returns the receipt that tracks its
// outcome.
func (s *SteeringInput) Submit(input valueobject.UserInput) *SteeringReceipt {
	r, _ := s.SubmitBefore(input, 0, nil)
	return r
}

// SubmitBefore is Submit with two bounds the relay path needs. A limit above
// zero refuses the submission once that many inputs already wait, without
// buffering anything. record is the acceptance line the room already wrote for
// this input: it travels with the entry from the start, so no fold can meet a
// relayed input before its provenance. A relayed input without that line is a
// broken acceptance and is refused rather than delivered unrecorded.
func (s *SteeringInput) SubmitBefore(input valueobject.UserInput, limit int, record *entity.Message) (*SteeringReceipt, error) {
	if input.Recorded() && record == nil {
		return nil, ErrRelayRecordMissing
	}
	// A channel-sourced input passes the running turn's own fold gate before
	// it is buffered (ADR-0015 §7). The gate is read under the lock and run
	// outside it — it may judge (a guard model call) — and nothing is
	// buffered unless it answers true. Owner web input, events, and relays
	// carry no chat source and are unaffected.
	if input.Chat != nil && input.Chat.Actor != nil {
		s.mu.Lock()
		gate := s.gate
		s.mu.Unlock()
		if gate == nil || !gate(input) {
			return nil, ErrSteerNotAdmitted
		}
	}
	r := newSteeringReceipt()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrMailboxClosed
	}
	if limit > 0 && len(s.pending) >= limit {
		s.mu.Unlock()
		return nil, ErrMailboxFull
	}
	// The accepted input is this turn's arrival: the fusion wait reads it
	// back through FusionArrival, so the record is written in the same
	// critical section that buffers the input — a refused submission
	// above never produces one.
	s.fusionSeq++
	arrival := valueobject.NewInputArrival(input, "steer")
	arrival.Seq = s.fusionSeq
	if arrival.InputID == "" && record != nil {
		arrival.InputID = record.ID()
	}
	rec := &fusionArrival{arrival: arrival, receipt: r}
	s.fusionArrivals = append(s.fusionArrivals, rec)
	s.pending = append(s.pending, steeringEntry{input: input, receipt: r, record: record, fusion: rec})
	s.mu.Unlock()
	s.notify()
	return r, nil
}

// seal closes the mailbox and takes the inputs no turn consumed out of it
// without recalling them: they are not a caller's draft any more, they are the
// next turn's to fold. Closing is part of the same critical section, so an
// input is either detached here for rescue or refused to every later submitter.
func (s *SteeringInput) seal() []steeringEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	out := s.pending
	s.pending = nil
	s.detached = out
	return out
}

// push buffers receipt-free input — the worker's out-of-band Steer path,
// which carries text only. False means the mailbox is already sealed and
// nothing was buffered.
func (s *SteeringInput) push(text string) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	input := valueobject.UserInput{Text: text}
	// A pushed steer is an arrival too — receipt-free like its entry, but
	// the fusion wait still learns the turn took owner input.
	s.fusionSeq++
	arrival := valueobject.NewInputArrival(input, "steer")
	arrival.Seq = s.fusionSeq
	rec := &fusionArrival{arrival: arrival}
	s.fusionArrivals = append(s.fusionArrivals, rec)
	s.pending = append(s.pending, steeringEntry{input: input, fusion: rec})
	s.mu.Unlock()
	s.notify()
	return true
}

// FusionCursor is the highest arrival sequence an earlier fusion wait
// released on — zero until one does. A wait captures it before it parks
// so every wait alive when an input lands can release on it, while a
// wait started later begins past what was already reported.
func (s *SteeringInput) FusionCursor() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fusionCursor
}

// FusionArrival is the newest steer this turn accepted that can still be
// delivered, only when its sequence is newer than after — the zero
// arrival otherwise. A recalled input, or one a hook or claim rejection
// marked recalled, is skipped: an earlier still-valid steer is reported
// in its place, and when none is left the wait stays parked. Reading it
// changes nothing: a wait acknowledges the sequence only after its
// release is built, so a failed or abandoned report leaves the input
// for the next wait to find.
func (s *SteeringInput) FusionArrival(after uint64) valueobject.InputArrival {
	if s == nil {
		return valueobject.InputArrival{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range slices.Backward(s.fusionArrivals) {

		if rec.arrival.Seq <= after {
			break
		}
		if rec.withdrawn || (rec.receipt != nil && rec.receipt.State() == SteeringRecalled) {
			continue
		}
		return rec.arrival
	}
	return valueobject.InputArrival{}
}

// AcknowledgeFusionArrival records seq as released by a wait. It only
// moves forward: a wait whose report failed or whose caller left before
// acknowledging leaves the input for the next wait to find.
func (s *SteeringInput) AcknowledgeFusionArrival(seq uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq > s.fusionCursor {
		s.fusionCursor = seq
	}
}

// arrived fires when input is buffered; one signal may cover several.
func (s *SteeringInput) arrived() <-chan struct{} { return s.channel() }

func (s *SteeringInput) notify() {
	select {
	case s.channel() <- struct{}{}:
	default:
	}
}

func (s *SteeringInput) channel() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signal == nil {
		s.signal = make(chan struct{}, 1)
	}
	return s.signal
}

// requeue returns claimed entries the turn could not deliver, ahead of
// anything newer, with their receipts pending again.
func (s *SteeringInput) requeue(entries []steeringEntry) {
	if len(entries) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range entries {
		if e.receipt != nil {
			e.receipt.state.Store(SteeringPending)
		}
	}
	s.pending = append(append([]steeringEntry(nil), entries...), s.pending...)
}

// RecallID withdraws the pending input submitted under inputID. Empty
// ids never match: a text-only push has none, and recalling "the newest"
// is a different operation. ok=false — unknown, claimed, persisted, or
// already recalled. Atomic against claim, same as Recall.
func (s *SteeringInput) RecallID(inputID string) bool {
	if inputID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.pending {
		if e.input.InputID != inputID || e.receipt == nil || e.receipt.State() != SteeringPending {
			continue
		}
		s.pending = append(s.pending[:i], s.pending[i+1:]...)
		e.receipt.markRecalled()
		if e.fusion != nil {
			e.fusion.withdrawn = true
		}
		return true
	}
	// A sealed mailbox's detached entries still own their receipts: the
	// rescue has not consumed them yet, so withdrawing one here keeps the
	// submission recalled for every later reader — and the rescue's own
	// recalled check keeps it from being handed onward.
	for _, e := range s.detached {
		if e.input.InputID == inputID && e.receipt != nil && e.receipt.State() == SteeringPending {
			e.receipt.markRecalled()
			if e.fusion != nil {
				e.fusion.withdrawn = true
			}
			return true
		}
	}
	return false
}

// Recall withdraws one exact pending input — atomic against claim, so a
// receipt already drained or persisted can never be taken back.
// ok=false — unknown, claimed, persisted, or already recalled.
func (s *SteeringInput) Recall(r *SteeringReceipt) bool {
	if r == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.State() != SteeringPending {
		return false
	}
	for i, e := range s.pending {
		if e.receipt == r {
			s.pending = append(s.pending[:i], s.pending[i+1:]...)
			e.receipt.markRecalled()
			if e.fusion != nil {
				e.fusion.withdrawn = true
			}
			return true
		}
	}
	return false
}

// popLast withdraws the newest pending input — a recall returns the text
// so the caller can restore it instead of losing the line. An entry
// carrying a receipt is marked recalled, so the exact receipt the web
// submitted reflects the CLI withdrawal too.
func (s *SteeringInput) popLast() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return "", false
	}
	last := s.pending[len(s.pending)-1]
	s.pending = s.pending[:len(s.pending)-1]
	if last.receipt != nil {
		last.receipt.markRecalled()
	}
	if last.fusion != nil {
		last.fusion.withdrawn = true
	}
	return last.input.Text, true
}

// rescueFailed says out loud that a line the room accepted will not be delivered
// by this turn. The room, not the words: a log is not a transcript.
func (d Deps) rescueFailed(convID, step, msgID string, err error) {
	if d.Log == nil {
		return
	}
	d.Log.Warn("relay rescue failed", "conversation", convID, "message", msgID, "step", step, "error", err)
}

// inputWithdrawn reports whether a claim refusal means the acceptance left
// this turn's hands for good — the owner recalled it, another path consumed
// it, or it is gone. A storage failure is not a withdrawal: the record is
// still waiting and the words are still the owner's, so nothing about the
// receipt changes.
func inputWithdrawn(err error) bool {
	return errors.Is(err, entity.ErrInputTransition) || apperror.As(err).StatusCode() == apperror.StatusNotFound
}

// rescueSteers closes the turn's mailbox and delivers what acceptance already
// recorded but this turn did not consume. It never writes provenance:
// acceptance owns the one relay line. An owner's steer is not the caller's to
// decide either — the same rule covers both, and the text the turn never
// reached becomes the next turn. followUp is the runtime's ability to prompt
// again with a line that is already in history; harness turns read history
// themselves, so only agent turns pass true.
func (d Deps) rescueSteers(convID string, box *SteeringInput, origin valueobject.TurnOrigin, followUp bool) {
	if box == nil {
		return
	}
	for _, e := range box.seal() {
		if e.receipt != nil && e.receipt.State() == SteeringRecalled {
			// Withdrawn while the mailbox sat detached — the recall already
			// settled it; rescue must not resurrect the words as a next turn
			// or a follow-up.
			continue
		}
		if !e.input.Recorded() {
			if e.input.InputID != "" && d.Inputs != nil {
				// The acceptance already sits in the durable queue as this
				// turn's steer: it keeps its record — id, payload, and FIFO
				// place — and the same idle and startup drain every accepted
				// input uses delivers it. The handoff spends no second write,
				// so a failed re-accept can never lose the words, and a
				// record the owner held stays held for their resume. A
				// recalled or consumed record is terminal: the drain reads
				// only waiting and held, so it never resurrects.
				continue
			}
			// Waiting text with no durable record is the next turn — never a
			// draft, never a silent drop. A composition without the hook
			// (the CLI's) has no queue to hand it to.
			if d.NextTurn == nil {
				continue
			}
			if err := d.NextTurn(convID, e.input, origin); err != nil {
				d.rescueFailed(convID, "next turn", e.input.InputID, err)
			}
			continue
		}
		if e.record != nil {
			// The line exists. A provider turn reads it from history on its next
			// model call; an agent session never reads that history, so the text
			// is delivered to a following turn — carrying this very line, never a
			// second one. One attempt: the follow-up job carries the record, so
			// its own rescue stays out of the loop.
			if followUp && d.FollowUp != nil {
				if err := d.FollowUp(convID, *e.record); err != nil {
					d.rescueFailed(convID, "follow-up", e.record.ID(), err)
				}
			}
			continue
		}
		// A relay without its acceptance record cannot be rescued honestly:
		// writing a fresh row here would be a second provenance writer and
		// would hide the acceptance failure. The mailbox rejects this shape,
		// so reaching it is a loud invariant breach.
		if d.Log != nil {
			d.Log.Error("recorded steer has no acceptance record", "conversation", convID)
		}
	}
}

// claim detaches every pending entry oldest-first, flipping each receipt
// to claimed in the same critical section — a recall that loses the
// race finds a non-pending state, never a second delivery.
func (s *SteeringInput) claim() []steeringEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	out := s.pending
	s.pending = nil
	for _, e := range out {
		if e.receipt != nil {
			e.receipt.markClaimed()
		}
	}
	return out
}

// claimRun detaches only the leading run of pending entries one sender
// wrote, oldest-first, flipping each receipt to claimed in the same
// critical section. Entries behind the run stay pending — a different
// sender's words are never folded into this sender's line — and nothing
// is signalled: the caller's next loop iteration claims the next run.
func (s *SteeringInput) claimRun() []steeringEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	n := 1
	for n < len(s.pending) && sameSender(s.pending[0].input, s.pending[n].input) {
		n++
	}
	out := s.pending[:n:n]
	s.pending = s.pending[n:]
	for _, e := range out {
		if e.receipt != nil {
			e.receipt.markClaimed()
		}
	}
	return out
}

// sameSender reports whether a later mailbox entry continues the run the
// first entry opened: both carry no chat (the owner's own input), or both
// carry a chat naming the same channel, owner flag, display sender, and
// actor identity. A quote or a lost-file note belongs to its own message,
// so a later entry carrying either never joins the run.
func sameSender(first, later valueobject.UserInput) bool {
	if first.Recorded() != later.Recorded() {
		return false
	}
	if first.Recorded() && later.Recorded() && first.Chat == nil && later.Chat == nil {
		return true
	}
	fc, lc := first.Chat, later.Chat
	if fc == nil || lc == nil {
		return fc == nil && lc == nil
	}
	if fc.Channel != lc.Channel || fc.Owner != lc.Owner || fc.Sender != lc.Sender {
		return false
	}
	if !sameActor(fc.Actor, lc.Actor) {
		return false
	}
	return lc.Quote == "" && lc.Lost == 0
}

// sameActor compares the verified sender identities a channel asserted —
// chat, thread, group flag, and contact identities. Two absent actors are
// the same sender; one absent is not.
func sameActor(a, b *valueobject.ChannelActor) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.ChatID == b.ChatID && a.Thread == b.Thread && a.Group == b.Group &&
		slices.Equal(a.Identities, b.Identities)
}

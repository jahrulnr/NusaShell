package wsconversation

import (
	"encoding/json"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// liveDocMaxBytes bounds the text a turn's snapshot document holds. A
// gapped turn.watch gets the document inside one resync_required frame,
// so the bound also keeps that frame under maxFrameBytes with envelope
// headroom; content beyond it drops from the oldest edge and is counted
// so the tab can say recovery was partial.
const liveDocMaxBytes = 384 << 10

// livePart mirrors one client transcript segment — the same shape
// turn.delta, turn.tool_*, turn.steer, and the card frames project —
// so a reattached tab rebuilds its live view without the journal. A
// part is pointer-shared between `parts` order and its index maps;
// updates land through the doc's helpers so the byte accounting holds.
type livePart struct {
	Kind   string `json:"kind"`
	Text   string `json:"text,omitempty"`
	CallID string `json:"callId,omitempty"`
	Name   string `json:"name,omitempty"`
	// Description is what a tool part's call does, projected by the domain as
	// the call read when its frame went out. A repeated tool_call for the same
	// call (the subagent keys re-announcement) replaces it; a later agent
	// title/input change reaches history, not this document.
	Description string `json:"description,omitempty"`
	Input       string `json:"input,omitempty"`
	Output      string `json:"output,omitempty"`
	Status      string `json:"status,omitempty"`
	// Stoppable is set while a call runs that the owner can stop by itself.
	Stoppable bool   `json:"stoppable,omitempty"`
	InputID   string `json:"inputId,omitempty"`
	RecordID  string `json:"recordId,omitempty"`
	Final     bool   `json:"final,omitempty"`
	// steerOrigin is a steer part's provenance; empty on every other kind.
	steerOrigin
	Entries  json.RawMessage `json:"entries,omitempty"`
	Request  any             `json:"request,omitempty"`
	OptionID string          `json:"optionId,omitempty"`
	Action   string          `json:"action,omitempty"`
	// By names who resolved an elicitation part, as on
	// turn.elicitation_resolved.
	By string `json:"by,omitempty"`
	// Content is the accepted elicitation answer's raw JSON, as on
	// turn.elicitation_resolved.
	Content     json.RawMessage     `json:"content,omitempty"`
	Attachments []attachmentPayload `json:"attachments,omitempty"`
	// Keys is the acp.subagent family. A later tool_call replaces it
	// on this same part. Ordinary tools omit it.
	Keys map[string]string `json:"keys,omitempty"`
	// BindingFallback is a switched part's record, as on turn.switched.
	BindingFallback *valueobject.BindingFallbackNotice `json:"bindingFallback,omitempty"`
}

// steerInput is one steering submission this turn accepted: the id the client
// knows, the last state the server reported for it, and a fingerprint of the
// input so a retried requestId can be told from a reused one. The text never
// lives here — the browser owns its own words.
type steerInput struct {
	InputID     string
	State       string
	fingerprint uint64
	// receipt is the mailbox's live outcome for the submission, kept once
	// the forward answers it. The journaled State can lag it — a recall
	// through the queue tray marks the receipt without journaling
	// turn.steer_recalled — so dup answers ask the receipt too.
	receipt *appjob.SteeringReceipt
	// done closes when the original forward settles its verdict into
	// outcome — a duplicate that arrives while the accept is still in
	// flight waits on it outside every hub lock, so it answers the same
	// result the original got, never an ack on the reservation alone.
	// outcome is written under h.mu before done closes.
	done    chan struct{}
	outcome *steerOutcome
}

// recalled reports whether the submission's outcome is withdrawn — by the
// journaled state or the live receipt, whichever saw it first.
func (s *steerInput) recalled() bool {
	return s.State == string(appjob.SteeringRecalled) ||
		(s.receipt != nil && s.receipt.State() == appjob.SteeringRecalled)
}

// acceptSteer records a submission as pending — false when the id is already
// known (the caller answers the retry from that entry) or the bound is spent.
func (d *liveDoc) acceptSteer(inputID string, fingerprint uint64) (*steerInput, bool) {
	if prev, ok := d.steerInput(inputID); ok {
		return prev, false
	}
	if len(d.steers) >= maxSteerInputs {
		return nil, false
	}
	s := &steerInput{InputID: inputID, State: string(appjob.SteeringPending), fingerprint: fingerprint, done: make(chan struct{})}
	d.steers = append(d.steers, s)
	return s, true
}

// steerInput finds the submission under an id.
func (d *liveDoc) steerInput(inputID string) (*steerInput, bool) {
	if inputID == "" {
		return nil, false
	}
	for _, s := range d.steers {
		if s.InputID == inputID {
			return s, true
		}
	}
	return nil, false
}

// steerState moves a known submission to a later state; an id this turn never
// accepted is ignored — the server does not invent a submission it did not take.
func (d *liveDoc) steerState(inputID, state string) {
	if s, ok := d.steerInput(inputID); ok {
		s.State = state
	}
}

// steerSnapshot is the bounded receipt state list the terminal and resync
// frames carry, in submission order. A reservation whose forward has not
// settled has no verdict — exposing it as pending would let a snapshot
// claim an acceptance the store may still refuse, and a client that trusts
// the snapshot drops the tray row it needed to restore the draft from.
func (d *liveDoc) steerSnapshot() []steerStatePayload {
	if len(d.steers) == 0 {
		return nil
	}
	out := make([]steerStatePayload, 0, len(d.steers))
	for _, s := range d.steers {
		select {
		case <-s.done:
		default:
			continue
		}
		out = append(out, steerStatePayload{InputID: s.InputID, State: s.State})
	}
	return out
}

// liveDoc is a turn's compact live record: ordered parts plus the
// indexes that fan-in events need (tool chunks by callId, card
// resolutions by request id). It accumulates under h.mu beside the
// journal; where the journal drops whole frames, the doc merges their
// content, so the same bound covers far more history.
type liveDoc struct {
	// steers is every submission this turn accepted, in submission order,
	// bounded by maxSteerInputs: the receipt snapshot without the text.
	steers       []*steerInput
	parts        []*livePart
	tools        map[string]*livePart
	approvals    map[string]*livePart
	elicitations map[string]*livePart
	// plan is the turn's single plan part — each update replaces it.
	plan *livePart
	// phase is the running turn's last reported phase — a status wait or
	// a reasoning stretch — so a snapshot names what the turn is doing.
	phase *phasePayload
	// committed is where the current attempt's speculative output begins:
	// everything before it is durable — a finished step or a steer line the
	// job already persisted — and survives a retry's truncation.
	committed int
	// sealed is the part the last commit closed. Streamed text would
	// otherwise fold into it — text() joins chunks into the tail part of
	// the same kind — and a retry could not withdraw an attempt that
	// shares a part with durable output. Sealing opens a new part instead,
	// so the boundary stays part-aligned.
	sealed *livePart
	bytes  int
	// dropped counts the bytes the bound released that the record does not
	// hold. Content before the durable boundary is already persisted, so a
	// tab reads it from history and releasing it is not partial recovery —
	// only the unpersisted tail counts, and only that makes the snapshot
	// say earlier output is unavailable.
	dropped int
}

func newLiveDoc() *liveDoc {
	return &liveDoc{
		tools:        map[string]*livePart{},
		approvals:    map[string]*livePart{},
		elicitations: map[string]*livePart{},
	}
}

// clearPhase applies the client's generic rule: any content frame
// clears a phase that is not "reasoning" — reasoning stretches end only
// on text, a tool call, or a steer, which assign nil directly.
func (d *liveDoc) clearPhase() {
	if d.phase != nil && d.phase.Phase != "reasoning" {
		d.phase = nil
	}
}

// steer records one user input as a sealed part. The event carries the
// whole text, so the document never merges pieces of one input itself.
func (d *liveDoc) steer(inputID, recordID, text string, atts []attachmentPayload, origin steerOrigin) {
	d.push(&livePart{Kind: "steer", InputID: inputID, RecordID: recordID, Text: text, Attachments: atts, Final: true, steerOrigin: origin})
	d.trim()
}

// last returns the current tail part.
func (d *liveDoc) last() *livePart {
	if len(d.parts) == 0 {
		return nil
	}
	return d.parts[len(d.parts)-1]
}

// markCommitted moves the durable boundary to the end of the document: the
// step that just finished, or the steer line the job has persisted, is
// history the turn will not replace. The tail part is sealed so the next
// attempt's stream opens its own part rather than extending durable output.
func (d *liveDoc) markCommitted() {
	d.committed = len(d.parts)
	d.sealed = d.last()
}

// truncateTail drops everything the current provider attempt streamed and
// the turn is about to replace. A retry pauses before its next call, and a
// tab that reconnects during or after that pause receives this document
// instead of the journal it missed — it must not carry the failed attempt's
// segment, since the client discards that segment on retry_wait and the
// document has to agree with what history will say.
//
// Replaced output is withdrawn, not trimmed for space: it is counted out of
// the byte total but not into dropped, which tells the client its recovery
// was partial.
func (d *liveDoc) truncateTail() {
	for len(d.parts) > d.committed {
		p := d.parts[len(d.parts)-1]
		d.parts = d.parts[:len(d.parts)-1]
		d.bytes -= partBytes(p)
		// A later attempt can reuse a call id, so an index slot is cleared
		// only while it still points at the part being withdrawn.
		if d.tools[p.CallID] == p {
			delete(d.tools, p.CallID)
		}
		if r, ok := p.Request.(approvalPayload); ok && d.approvals[r.ID] == p {
			delete(d.approvals, r.ID)
		}
		if r, ok := p.Request.(elicitationPayload); ok && d.elicitations[r.ID] == p {
			delete(d.elicitations, r.ID)
		}
		if d.plan == p {
			d.plan = nil
		}
	}
}

// partBytes estimates a part's serialized size — every field the
// snapshot marshals, not only the trimmable text — so card payloads and
// plan entries hold memory inside the same bound as text does.
func partBytes(p *livePart) int {
	n := len(p.Text) + len(p.Input) + len(p.Output) + len(p.Entries) + len(p.Content) +
		len(p.CallID) + len(p.Name) + len(p.Description) + len(p.InputID) + len(p.RecordID) + len(p.OptionID) + len(p.Action) + len(p.UserType)
	if p.Relay != nil {
		n += len(p.Relay.ID) + len(p.Relay.Label) + len(p.Relay.Title)
	}
	if p.Handoff != nil {
		n += len(p.Handoff.Kind)
	}
	if p.Chat != nil {
		n += len(p.Chat.Channel) + len(p.Chat.Sender) + len(p.Chat.Quote)
	}
	switch r := p.Request.(type) {
	case approvalPayload:
		n += len(r.ID) + len(r.CallID) + len(r.Title) + len(r.Input) + len(r.Action)
		for _, o := range r.Options {
			n += len(o.ID) + len(o.Name) + len(o.Choice)
		}
	case elicitationPayload:
		n += len(r.ID) + len(r.Mode) + len(r.Message) + len(r.Schema) + len(r.URL) + len(r.AnswerType)
		for _, o := range r.Options {
			n += len(o.ID) + len(o.Label) + len(o.Description)
		}
	}
	if f := p.BindingFallback; f != nil && f.Combo != nil {
		n += len(f.Combo.ID) + len(f.Combo.Name)
		for _, m := range f.Combo.Passed {
			n += len(m.AgentID) + len(m.ProviderID) + len(m.ModelID) + len(m.Reason)
		}
	}
	for _, a := range p.Attachments {
		n += len(a.MediaType) + len(a.Modality) + len(a.URI) + len(a.Name)
	}
	for k, v := range p.Keys {
		n += len(k) + len(v)
	}
	return n
}

// replaceMeta rewrites the tool row's call metadata — name, activity
// description, and the subagent family — keeping the document's byte
// accounting in step with the change.
func (d *liveDoc) replaceMeta(callID, name, description string, keys map[string]string) {
	p := d.tools[callID]
	if p == nil {
		return
	}
	before := partBytes(p)
	p.Name = name
	p.Description = description
	p.Keys = keys
	d.bytes += partBytes(p) - before
	if d.bytes < 0 {
		d.bytes = 0
	}
}

// push appends one part and accounts its full serialized content.
func (d *liveDoc) push(p *livePart) {
	d.parts = append(d.parts, p)
	d.bytes += partBytes(p)
	d.trim()
}

// text appends provider text to the tail part of the same kind, or
// opens one — the same fold the client applies to streamed chunks. A
// sealed part (see markCommitted) is never extended.
func (d *liveDoc) text(kind, delta string) {
	if delta == "" {
		return
	}
	if p := d.last(); p != nil && p.Kind == kind && p != d.sealed {
		p.Text += delta
	} else {
		d.parts = append(d.parts, &livePart{Kind: kind, Text: delta})
	}
	d.bytes += len(delta)
	d.trim()
}

// toolOutput appends one tool's output chunk and flips the row to
// streaming — a settled row stays settled, as the client keeps it.
func (d *liveDoc) toolOutput(callID, delta string) {
	p := d.tools[callID]
	if p == nil || delta == "" {
		return
	}
	p.Output += delta
	if p.Status != "success" && p.Status != "failed" {
		p.Status = "streaming"
	}
	d.bytes += len(delta)
	d.trim()
}

// toolInput extends a call's recorded input — the argument string is
// streamed in chunks, so it accumulates like output does.
func (d *liveDoc) toolInput(callID, delta string) {
	p := d.tools[callID]
	if p == nil || delta == "" {
		return
	}
	p.Input += delta
	d.bytes += len(delta)
	d.trim()
}

// trim drops content from the oldest edge until the doc is under its
// bound — the newest live content is what a reattach needs most. Text
// fields shave first so a part keeps its structure; a part that holds
// only card payload goes whole. Only content the record does not hold
// counts as dropped: a part before the durable boundary is in history,
// so releasing it costs the tab nothing.
func (d *liveDoc) trim() {
	for d.bytes > liveDocMaxBytes && len(d.parts) > 0 {
		p := d.parts[0]
		durable := d.committed > 0
		for _, f := range []*string{&p.Text, &p.Input, &p.Output} {
			if *f == "" {
				continue
			}
			n := len(*f)
			if over := d.bytes - liveDocMaxBytes; over < n {
				n = over
			}
			// Drop whole runes — a mid-sequence cut shows mojibake.
			for n < len(*f) && !isRuneStart((*f)[n]) {
				n++
			}
			*f = (*f)[n:]
			d.bytes -= n
			if !durable {
				d.dropped += n
			}
			if d.bytes <= liveDocMaxBytes {
				return
			}
		}
		if p.Text == "" && p.Input == "" && p.Output == "" {
			d.drop(p)
		}
	}
}

// drop removes the oldest part entirely — the fallthrough once its
// trimmable fields are gone — clearing the index slots that fan-in
// events look up, so a late resolution lands nowhere. The durable
// boundary shifts with the slice it indexes.
func (d *liveDoc) drop(p *livePart) {
	n := partBytes(p)
	d.bytes -= n
	if d.committed == 0 {
		d.dropped += n
	}
	delete(d.tools, p.CallID)
	if r, ok := p.Request.(approvalPayload); ok {
		delete(d.approvals, r.ID)
	}
	if r, ok := p.Request.(elicitationPayload); ok {
		delete(d.elicitations, r.ID)
	}
	if d.plan == p {
		d.plan = nil
	}
	if d.sealed == p {
		d.sealed = nil
	}
	if d.committed > 0 {
		d.committed--
	}
	d.parts = d.parts[1:]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

package agent

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

// maxTurnMedia bounds the files one reply carries, so an agent cannot fill
// the room's storage by streaming pictures.
const maxTurnMedia = 8

// turnSink collects one prompt's session updates into an assistant message
// and forwards them as turn events. Updates arrive on the process's
// notification goroutine and permission requests on request goroutines,
// so every method takes mu; onEvent is only called under it.
type turnSink struct {
	ctx     context.Context
	onEvent event.TurnEventHandler
	approve dservice.Approver
	elicit  dservice.Elicitor
	log     *slog.Logger

	mu    sync.Mutex
	parts []entity.MessagePart
	calls map[string]*callRecord
	order []string          // call ids in first-seen order
	terms map[string]string // terminal id → the tool call showing it
	done  bool
	// gated holds the agent's updates in held while a steer is in
	// flight, so the owner's input lands before the agent's answer to it.
	gated bool
	held  []acp.SessionUpdate
	// asking counts the permission questions waiting for the owner;
	// yielding marks a turn asked to stop at its next safe point.
	asking   int
	yielding bool
	// folders are the session's folders: a file the agent links is shown
	// only from inside them. save keeps the bytes of a picture or sound the
	// agent sent inline; nil refuses them. media counts the files so far.
	folders []string
	// workspace is the turn's working directory — steered attachments
	// resolve against it the same way prompt attachments do.
	workspace string
	save      func(ctx context.Context, name, mediaType string, data []byte) (valueobject.Attachment, error)
	media     int
	// droppedUnknown logs one contentless or unbound update per id, not once per pulse.
	droppedUnknown map[string]bool
	// compactionSeen holds the (compactionId, status) notice pairs this
	// turn already emitted, so a repeated frame says nothing twice.
	compactionSeen map[string]bool
	// streams holds each named ACP message's place in the reply, keyed by
	// part kind and message id: a chunk appends to it and a v2 whole-message
	// update replaces it, so one message keeps one part.
	streams map[string]*streamPart
	// clock is preparing until markPrompted, waiting until the first agent
	// update, and working from then on while the turn is open (D-27).
	// promptedAt and lastUpdateAt are unix milliseconds; zero means that
	// stamp has not been written.
	promptedAt   int64
	lastUpdateAt int64
	measure      turnMeasure
	// cost is the session's cumulative-cost watermark the turn closes into
	// its finished event; nil for a sink no session owns.
	cost *agentCost
	// askedModel is the model the prompt asked for; servedModel reads the
	// agent's own report against it. Empty for a sink no prompt owns.
	askedModel string
}

// turnMeasure is what one prompt's update stream measured. Every stamp is unix
// milliseconds taken when the update arrived — in update(), before a steer gate
// can hold it — and stays 0 until written.
type turnMeasure struct {
	firstActivityAt int64
	streamed        int               // bytes of reasoning, tool arguments, and answer text
	upserts         map[string]string // text per part kind and ACP message id: chunks appended, whole messages replaced
	inputs          map[string]int    // bytes of each tool call's latest input
	running         map[string]toolRun
	local           []localSpan
}

// toolRun is one open tool call: since when it runs locally, and whether the
// agent said so. Until it does, more input means the model is still writing it.
type toolRun struct {
	since   int64
	started bool
}

// localSpan is a stretch the turn spent away from the model: a tool run or a
// question to the owner. Spans of parallel calls overlap.
type localSpan struct{ from, to int64 }

// callRecord is the latest known state of one agent tool call.
type callRecord struct {
	id        string
	title     string
	name      string
	kind      string
	input     string
	output    string
	status    string
	keys      map[string]string
	inference string
	// mcpTool is the MCP tool name the call's structured fields agreed
	// on — mcp__<server>__<tool> — or "mcp__" once they conflicted. It
	// feeds only the permission answer; records and output never see it.
	mcpTool    string
	at         time.Time
	emitted    bool   // the tool-call event went out
	resultSent bool   // the terminal tool_result event went out
	sent       string // output already streamed
	cut        bool   // this side canceled the turn while the call ran
}

func newTurnSink(ctx context.Context, onEvent event.TurnEventHandler, approve dservice.Approver) *turnSink {
	return &turnSink{ctx: ctx, onEvent: onEvent, approve: approve, calls: map[string]*callRecord{}, terms: map[string]string{}, droppedUnknown: map[string]bool{}, streams: map[string]*streamPart{}}
}

func (t *turnSink) emit(ev event.TurnEvent) {
	if t.onEvent != nil {
		t.onEvent(ev)
	}
}

// streamPart is one named ACP message's place in the reply, how many of the
// pictures, sounds, or files it carried have been shown, and whether a whole
// message can still replace its text.
type streamPart struct {
	part   int    // index in parts
	media  int    // media blocks already shown for this message
	whole  bool   // a whole-message update already replaced this part's text
	prefix string // separator before a distinct adjacent message
}

// appendText adds streamed text or reasoning, merging into the previous
// part of the same kind so the stored order matches what streamed. A part a
// whole-message update can replace is never merged into: that message owns it.
func (t *turnSink) appendText(kind, text string) {
	if text == "" {
		return
	}
	if n := len(t.parts); n > 0 && t.parts[n-1].Kind == kind && !t.replaceablePart(n-1) {
		t.parts[n-1].Text += text
	} else {
		t.parts = append(t.parts, entity.MessagePart{Kind: kind, Text: text})
	}
	t.emitText(kind, text)
}

// replaceablePart reports whether a part holds a named ACP message a
// whole-message update can replace. An unnamed chunk never merges into one:
// the replacement would drop the text it merged.
func (t *turnSink) replaceablePart(i int) bool {
	for _, m := range t.streams {
		if m.part == i {
			return m.whole
		}
	}
	return false
}

// emitText sends one stretch of text to the live stream.
func (t *turnSink) emitText(kind, text string) {
	if text == "" {
		return
	}
	if kind == entity.MessagePartReasoning {
		t.emit(event.NewReasoningEvent(text))
	} else {
		t.emit(event.NewDeltaEvent(text))
	}
}

func (t *turnSink) update(u acp.SessionUpdate) {
	at := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	t.noteArrivalLocked(u, at)
	if t.gated {
		t.held = append(t.held, u)
		return
	}
	t.apply(u)
}

// gate starts holding updates for a steer; false when the turn is over
// or another steer is in flight.
func (t *turnSink) gate() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.gated {
		return false
	}
	t.gated = true
	return true
}

// release ends a steer's gate. An accepted steer is recorded where it was
// sent and announced, after delivered settles the caller's receipt; then
// the held updates apply. A turn that ended meanwhile records nothing, and
// release reports the steer as not taken.
func (t *turnSink) release(input valueobject.UserInput, record *entity.Message, accepted bool, delivered func()) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gated = false
	taken := accepted && !t.done
	if taken {
		if delivered != nil {
			delivered()
		}
		// The event carries the part finish assembly stores — for an
		// accepted record that is the record's own input and message id —
		// so the live journal and the final transcript cannot diverge.
		var ev event.TurnEvent
		if record != nil {
			ev = event.NewSteerRecordEvent(*record)
		} else {
			ev = event.NewInputSteerEvent(input)
		}
		part, _ := ev.TranscriptPart()
		t.parts = append(t.parts, part)
		t.emit(ev)
	}
	held := t.held
	t.held = nil
	for _, u := range held {
		t.apply(u)
	}
	return taken
}

// markPrompted stamps the prompt write and moves the clock to waiting.
// An update before this stays preparing and does not count as work; the
// prompt is the last moment waiting is honest, before the agent has said
// anything.
func (t *turnSink) markPrompted(at int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	t.promptedAt = at
	t.emit(event.NewClockEvent("waiting", t.promptedAt, 0))
}

// agentUpdateKind reports whether a session update is agent activity the
// clock shows. The first five are the v1 names; agent_message, agent_thought,
// and plan_update are what ACP v2 calls the same activity — whole-message
// upserts beside the chunk names, and the tagged plan update that replaces
// plan. v2 drops tool_call: its first tool_call_update creates the call.
func agentUpdateKind(kind string) bool {
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan",
		"agent_message", "agent_thought", "plan_update":
		return true
	default:
		return false
	}
}

// noteArrivalLocked records one update's arrival for telemetry. Arrival is the
// measurement, not apply time: an update held behind a steer gate arrived when
// the agent sent it. Only activity after the prompt write counts, the same
// stretch the clock calls waiting-then-working (D-27). Callers hold t.mu.
func (t *turnSink) noteArrivalLocked(u acp.SessionUpdate, at int64) {
	if t.promptedAt == 0 || !agentUpdateKind(u.SessionUpdate) {
		return
	}
	if t.measure.firstActivityAt == 0 {
		t.measure.firstActivityAt = at
	}
	switch u.SessionUpdate {
	case "tool_call", "tool_call_update":
		t.noteToolLocked(u, at)
		return
	}
	w, ok := messageWriteOf(u)
	if !ok {
		return
	}
	if w.text != "" {
		// The model is writing, so nothing holds the turn: a call still open
		// now went to the background and its remaining time is not a wait.
		for id, run := range t.measure.running {
			t.measure.local = append(t.measure.local, localSpan{run.since, at})
			delete(t.measure.running, id)
		}
	}
	if w.id == "" {
		t.measure.streamed += len(w.text)
		return
	}
	if t.measure.upserts == nil {
		t.measure.upserts = map[string]string{}
	}
	key := w.kind + "\x1f" + w.id
	prev := t.measure.upserts[key]
	if w.whole {
		// A whole message replaces what the id carried, chunks included:
		// re-sending streamed text adds nothing to the estimate.
		t.measure.streamed += len(w.text) - len(prev)
		t.measure.upserts[key] = w.text
		return
	}
	t.measure.streamed += len(w.text)
	t.measure.upserts[key] = prev + w.text
}

// noteToolLocked times one tool call. It runs from its first update, moved
// forward while the agent still streams its input, until a terminal status. A
// subagent's own calls are skipped: the call that launched it is the wait.
func (t *turnSink) noteToolLocked(u acp.SessionUpdate, at int64) {
	meta := parseDevinMeta(u.Meta)
	if u.ToolCallID == "" || meta.parent() != "" || meta.Started != nil || meta.Completed != nil {
		return
	}
	m := &t.measure
	if m.running == nil {
		m.running, m.inputs = map[string]toolRun{}, map[string]int{}
	}
	input := strings.TrimSpace(string(u.RawInput))
	hasInput := input != "" && input != "null" && input != "{}"
	if hasInput {
		m.streamed += len(input) - m.inputs[u.ToolCallID]
		m.inputs[u.ToolCallID] = len(input)
	}
	run, open := m.running[u.ToolCallID]
	started := u.Status == "in_progress"
	switch {
	case u.Status == "completed" || u.Status == "failed":
		if open {
			m.local = append(m.local, localSpan{run.since, at})
			delete(m.running, u.ToolCallID)
		}
	case !open && (u.SessionUpdate == "tool_call" || hasInput || started),
		open && !run.started && (hasInput || started):
		m.running[u.ToolCallID] = toolRun{since: at, started: started}
	}
}

// noteOwnerWaitLocked records a question the owner took from `from` to answer.
// Callers hold t.mu.
func (t *turnSink) noteOwnerWaitLocked(from int64) {
	t.measure.local = append(t.measure.local, localSpan{from, time.Now().UnixMilli()})
}

// modelTimeLocked is the prompt's time up to end less the union of its local
// spans: overlapping tool runs count once. Callers hold t.mu.
func (t *turnSink) modelTimeLocked(end int64) int64 {
	if t.promptedAt == 0 {
		return 0
	}
	spans := slices.Clone(t.measure.local)
	for _, run := range t.measure.running {
		spans = append(spans, localSpan{run.since, end})
	}
	slices.SortFunc(spans, func(a, b localSpan) int { return cmp.Compare(a.from, b.from) })
	away, reached := int64(0), t.promptedAt
	for _, s := range spans {
		if from := max(s.from, reached); s.to > from {
			away += s.to - from
			reached = s.to
		}
	}
	return max(end-t.promptedAt-away, 0)
}

// noteWorkingLocked stamps the update. Callers hold t.mu. A clock of
// working before the prompt write is not emitted. Once an update has
// stamped working, the open turn stays there: silence afterwards is not
// waiting (D-27).
func (t *turnSink) noteWorkingLocked() {
	if t.promptedAt == 0 {
		return
	}
	t.lastUpdateAt = time.Now().UnixMilli()
	t.emit(event.NewClockEvent("working", t.promptedAt, t.lastUpdateAt))
}

// apply folds one session update into the turn. Callers hold t.mu.
func (t *turnSink) apply(u acp.SessionUpdate) {
	if agentUpdateKind(u.SessionUpdate) {
		t.noteWorkingLocked()
	}
	switch u.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk", "agent_message", "agent_thought":
		t.applyMessage(u)
	case "session_info_update":
		// The agent's own name for the session; the room adopts it when
		// nobody else has named the room.
		if title := strings.TrimSpace(u.Title); title != "" {
			t.emit(event.NewTitleEvent(title))
		}
	case "notice":
		if text := strings.TrimSpace(u.Description); text != "" {
			t.emit(event.NewNoticeEvent(enum.ParseNoticeSeverity(u.Severity), strings.TrimSpace(u.Title), text))
		}
	case "compaction_update":
		var sev enum.NoticeSeverity
		var title, desc string
		switch u.Status {
		case "", "in_progress":
			// A frame that names no status is the pre-capability shape; it
			// still announces a compaction starting.
			sev, title, desc = enum.NoticeInfo, "Compacting context", "The agent is compacting its context window."
		case "completed":
			sev, title, desc = enum.NoticeInfo, "Context compacted", "The owner profile and standing instructions will be sent again with the next message."
		case "failed":
			sev, title, desc = enum.NoticeWarning, "Context compaction failed", "The agent could not compact its context."
		case "cancelled":
			sev, title, desc = enum.NoticeInfo, "Context compaction was cancelled.", ""
		}
		if sev != "" {
			// One notice per (compactionId, status): the agent may repeat a
			// status, and each status says something different.
			if t.compactionSeen == nil {
				t.compactionSeen = map[string]bool{}
			}
			key := u.CompactionID + "\x1f" + u.Status
			if !t.compactionSeen[key] {
				t.compactionSeen[key] = true
				t.emit(event.NewNoticeEvent(sev, title, desc))
			}
		}
	case "compaction_summary_chunk", "user_message_chunk":
		// The summary the agent writes of its own context is its working
		// material, and the owner's message is already in the room.

	case "plan", "plan_update":
		// ACP v2 tags the plan and names it; the item variant is what carries
		// entries, and entries are what the reply stores either way.
		raw := u.Entries
		if u.SessionUpdate == "plan_update" {
			var plan struct {
				Type    string          `json:"type"`
				Entries json.RawMessage `json:"entries"`
			}
			if json.Unmarshal(u.Plan, &plan) != nil || (plan.Type != "" && plan.Type != "items") {
				return
			}
			raw = plan.Entries
		}
		entries := strings.TrimSpace(string(raw))
		if entries == "" || entries == "null" || !json.Valid(raw) {
			return
		}
		// A plan update replaces the plan: one plan part per turn, kept
		// where it first appeared.
		if i := slices.IndexFunc(t.parts, func(p entity.MessagePart) bool { return p.Kind == entity.MessagePartPlan }); i >= 0 {
			t.parts[i] = entity.NewPlanPart(entries)
		} else {
			t.parts = append(t.parts, entity.NewPlanPart(entries))
		}
		t.emit(event.NewPlanEvent(entries))
	case "usage_update":
		// The agent's own account of its context window: tokens held, the
		// window's size, and the session's cost so far. A report the domain
		// finds unusable (no window size) says nothing and is dropped.
		var amount float64
		var currency string
		if u.Cost != nil {
			amount, currency = u.Cost.Amount, u.Cost.Currency
		}
		if report, err := valueobject.NewAgentContext(int(u.Used), int(u.Size), amount, currency); err == nil {
			t.emit(event.NewContextEvent(report))
		}
	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		meta := parseDevinMeta(u.Meta)
		if meta.Started != nil || meta.Completed != nil {
			t.applySubagentLifecycle(u, meta)
			return
		}
		c := t.calls[u.ToolCallID]
		if c == nil {
			if u.SessionUpdate == "tool_call_update" && !selfDescribingToolUpdate(u) {
				t.dropUnknown(u.ToolCallID, "an update without title, kind, or input")
				return
			}
			c = t.call(u.ToolCallID)
		}
		if meta.InferenceToolName != "" {
			c.inference = meta.InferenceToolName
		}
		if u.Title != "" {
			c.title = u.Title
		} else if u.Name != "" && c.title == "" {
			c.title = u.Name
		}
		if u.Name != "" {
			c.name = u.Name
		}
		if u.Kind != "" {
			c.kind = u.Kind
		}
		c.mcpTool = mergeMCPTool(c.mcpTool, u.Name, meta.PermissionRule, meta.ToolName)
		if raw := strings.TrimSpace(string(u.RawInput)); raw != "" && raw != "null" && raw != "{}" {
			c.input = raw
		}
		// A call that fails once this side canceled the turn did not fail on
		// its own, and the agent's text for it is a guess at who did it
		// (Claude Code writes that the user rejected the call). The status
		// line says who stopped it instead, after what the call had printed.
		if u.Status == "failed" && t.ctx.Err() != nil && c.status != "completed" && c.status != "failed" {
			if line := dservice.StopLine(context.Cause(t.ctx), time.Since(c.at)); line != "" {
				c.cut = true
				c.output = strings.TrimSpace(c.output + "\n" + line)
			}
		}
		if u.Status != "" {
			c.status = u.Status
		}
		if parent := meta.parent(); parent != "" {
			if c.keys == nil {
				c.keys = map[string]string{}
			}
			c.keys["acp.subagent.parent"] = parent
		}
		if out := toolOutput(u.Content, u.RawOutput); out != "" && !c.cut && c.keys["acp.subagent.parent"] == "" {
			c.output = out
		}
		// A terminal block shows a terminal the agent runs through us:
		// its output streams as the call's output.
		var blocks []struct {
			Type       string `json:"type"`
			TerminalID string `json:"terminalId"`
		}
		if json.Unmarshal(u.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "terminal" && b.TerminalID != "" {
					t.terms[b.TerminalID] = c.id
				}
			}
		}
		t.progress(c)
	}
}

// messageWrite is one ACP update's content for a single message: a chunk
// appends its text to the message, a whole-message update replaces it.
type messageWrite struct {
	kind  string             // entity.MessagePartText or MessagePartReasoning
	id    string             // the ACP messageId; "" when the update names none
	text  string             // the text blocks the update carries
	media []acp.ContentBlock // non-text blocks of a whole message
	whole bool               // replaces the message's content instead of appending
}

// messageWriteOf answers the message write one session update carries, and
// false for one that writes no text — a chunk carrying a picture or a sound,
// or an update that is not a message at all.
func messageWriteOf(u acp.SessionUpdate) (messageWrite, bool) {
	w := messageWrite{id: u.MessageID, kind: entity.MessagePartText}
	switch u.SessionUpdate {
	case "agent_thought_chunk", "agent_thought":
		w.kind = entity.MessagePartReasoning
	}
	switch u.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk":
		var block acp.ContentBlock
		if json.Unmarshal(u.Content, &block) != nil {
			return messageWrite{}, false
		}
		if block.Type != "" && block.Type != "text" {
			return messageWrite{}, false
		}
		w.text = block.Text
		return w, true
	case "agent_message", "agent_thought":
		blocks, ok := messageBlocks(u.Content)
		if !ok {
			return messageWrite{}, false
		}
		var text strings.Builder
		for _, b := range blocks {
			if b.Type == "" || b.Type == "text" {
				text.WriteString(b.Text)
				continue
			}
			w.media = append(w.media, b)
		}
		w.text, w.whole = text.String(), true
		return w, true
	}
	return messageWrite{}, false
}

// messageBlocks reads a whole-message update's content. An absent content is
// a metadata-only patch that leaves the message alone; null and [] clear it;
// any array is the message's new content.
func messageBlocks(raw json.RawMessage) ([]acp.ContentBlock, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var blocks []acp.ContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil, false
	}
	return blocks, true
}

// applyMessage folds one ACP message update into the reply. Callers hold t.mu.
func (t *turnSink) applyMessage(u acp.SessionUpdate) {
	w, ok := messageWriteOf(u)
	if !ok {
		// A chunk that carries no text: a picture, a sound, or a file the
		// agent sent inline becomes a part of its own where it arrived.
		if u.SessionUpdate == "agent_message_chunk" {
			var block acp.ContentBlock
			if json.Unmarshal(u.Content, &block) == nil && block.Type != "" && block.Type != "text" {
				t.addMedia(block)
			}
		}
		return
	}
	t.writeMessage(w)
}

// writeMessage folds one content write into the reply. A chunk appends to the
// message it names and a whole-message update replaces what that message
// carried, so a message streamed as chunks and later re-sent whole keeps one
// part. Deltas already sent cannot be retracted: a replacement that keeps what
// streamed sends only its tail, one that rewrites or shrinks sends nothing,
// and the stored reply is what the room shows when the turn ends. Callers hold
// t.mu.
func (t *turnSink) writeMessage(w messageWrite) {
	if w.id == "" {
		// No id names what a v1 stream appends to: it joins the run of
		// same-kind text before it, as it always has.
		t.appendText(w.kind, w.text)
		return
	}
	key := w.kind + "\x00" + w.id
	m := t.streams[key]
	switch {
	case m == nil:
		if w.text == "" && len(w.media) == 0 {
			return
		}
		m = &streamPart{part: len(t.parts), whole: w.whole}
		if n := len(t.parts); n > 0 && t.parts[n-1].Kind == w.kind && w.text != "" {
			m.prefix = "\n\n"
		}
		t.streams[key] = m
		t.parts = append(t.parts, entity.MessagePart{Kind: w.kind, Text: m.prefix + w.text})
		t.emitText(w.kind, m.prefix+w.text)
	case w.whole:
		prev := t.parts[m.part].Text
		m.whole = true
		text := m.prefix + w.text
		t.parts[m.part].Text = text
		if strings.HasPrefix(text, prev) {
			t.emitText(w.kind, text[len(prev):])
		}
	default:
		t.parts[m.part].Text += w.text
		t.emitText(w.kind, w.text)
	}
	for ; m.media < len(w.media); m.media++ {
		t.addMedia(w.media[m.media])
	}
}

// addMedia puts a picture, sound, or file the agent sent into the reply, at
// the point it arrived. Bytes the agent sent inline are kept through save; a
// link counts only when it names a file inside the session's folders, which
// the owner's files API can then show. Anything else is not shown: the agent
// can still name a file in its text. Callers hold t.mu.
func (t *turnSink) addMedia(b acp.ContentBlock) {
	if t.media >= maxTurnMedia {
		return
	}
	var a valueobject.Attachment
	var err error
	switch b.Type {
	case "image", "audio":
		if b.Data != "" {
			a, err = t.keep(b.Type, b.Name, b.MIMEType, b.Data)
		} else {
			a, err = t.link(b.URI, b.Name, b.MIMEType)
		}
	case "resource_link":
		a, err = t.link(b.URI, b.Name, b.MIMEType)
	case "resource":
		switch {
		case b.Resource == nil:
			return
		case b.Resource.Blob != "":
			a, err = t.keep("file", b.Name, b.Resource.MIMEType, b.Resource.Blob)
		default:
			a, err = t.link(b.Resource.URI, b.Name, b.Resource.MIMEType)
		}
	default:
		return
	}
	if err != nil {
		return
	}
	t.media++
	t.parts = append(t.parts, entity.NewMediaPart(a))
	t.emit(event.NewMediaEvent(a))
}

// keep stores bytes the agent sent as base64 and returns the attachment
// that points at them.
func (t *turnSink) keep(kind, name, mediaType, data string) (valueobject.Attachment, error) {
	if t.save == nil {
		return valueobject.Attachment{}, fmt.Errorf("no place to keep media")
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	probe, err := valueobject.NewAttachment("data:", mediaType)
	if err != nil {
		return valueobject.Attachment{}, err
	}
	if len(data) > base64.StdEncoding.EncodedLen(int(wire.MaxAttachmentBytes(probe.Modality()))) {
		return valueobject.Attachment{}, fmt.Errorf("media too large")
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) == 0 {
		return valueobject.Attachment{}, fmt.Errorf("media does not decode")
	}
	if mediaType == "application/octet-stream" {
		// The agent sent bytes without naming what they are. Read them the way
		// every other caller does — bytes first, the file's own extension as
		// the tie-breaker — so a voice note the raw sniffer calls video (or
		// plain data) is still an audio attachment here.
		mediaType = media.SniffMediaType(raw, name)
	}
	if name = strings.TrimSpace(name); name == "" {
		ext := ""
		if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
			ext = exts[0]
		}
		name = fmt.Sprintf("%s-%d%s", kind, t.media+1, ext)
	}
	return t.save(t.ctx, name, mediaType, raw)
}

// link returns the attachment for a file the agent names, provided it is a
// file inside one of the session's folders.
func (t *turnSink) link(uri, name, mediaType string) (valueobject.Attachment, error) {
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return valueobject.Attachment{}, fmt.Errorf("not a local file")
	}
	path := filepath.Clean(u.Path)
	inside := slices.ContainsFunc(t.folders, func(root string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
	if !inside {
		return valueobject.Attachment{}, fmt.Errorf("outside the session's folders")
	}
	if mediaType == "" {
		// Nobody stated a type. Ask the one sniffer every caller uses — the
		// bytes first, the file's own name as the tie-breaker — instead of
		// trusting an extension that may be missing or wrong. A file that
		// cannot be read keeps the name's answer, then plain bytes.
		if head := headOf(path); len(head) > 0 {
			mediaType = media.SniffMediaType(head, path)
		} else if mediaType = mime.TypeByExtension(filepath.Ext(path)); mediaType == "" {
			mediaType = "application/octet-stream"
		}
	}
	a, err := valueobject.NewAttachment("file://"+path, mediaType)
	if err != nil {
		return valueobject.Attachment{}, err
	}
	if name = strings.TrimSpace(name); name == "" {
		name = filepath.Base(path)
	}
	a.SetName(name)
	return a, nil
}

// headOf reads the first bytes of a local file for the media sniffer, which
// needs no more than that. A file that cannot be read answers nil: its name is
// then the only thing left to go on.
func headOf(path string) []byte {
	if livedb.Holds(path) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return head[:n]
}

// beginYield marks the turn as asked to stop at its next safe point; false
// when it already was, or is over.
func (t *turnSink) beginYield() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.yielding {
		return false
	}
	t.yielding = true
	return true
}

// settled reports whether the turn is at a safe point to stop: no tool call
// the agent reported is still open, and no question waits for the owner.
func (t *turnSink) settled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.asking > 0 {
		return false
	}
	for _, c := range t.calls {
		if c.status != "completed" && c.status != "failed" {
			return false
		}
	}
	return true
}

// notify tells the owner something about the turn while it runs.
func (t *turnSink) notify(severity enum.NoticeSeverity, title, text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.emit(event.NewNoticeEvent(severity, title, text))
	}
}

// call returns the record for id, creating it and its message part on
// first sight so the call keeps its position among the text parts.
func (t *turnSink) call(id string) *callRecord {
	if c := t.calls[id]; c != nil {
		return c
	}
	c := &callRecord{id: id, at: time.Now()}
	t.calls[id] = c
	t.order = append(t.order, id)
	t.parts = append(t.parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: id})
	return c
}

// devinMeta is the adapter-local recognition table for Devin's subagent
// lifecycle. cognition.ai keys never cross into records; what persists is the
// neutral acp.subagent.* family.
type devinMeta struct {
	InferenceToolName string `json:"cognition.ai/inferenceToolName"`
	// PermissionRule and ToolName are the structured MCP tool names a
	// permission request may carry — mcp__<server>__<tool> only; any other
	// value is ignored.
	PermissionRule string `json:"cognition.ai/permissionRule"`
	ToolName       string `json:"cognition.ai/toolName"`
	Started        *struct {
		AgentID      string `json:"agentId"`
		Title        string `json:"title"`
		Task         string `json:"task"`
		Profile      string `json:"profile"`
		Depth        int    `json:"depth"`
		IsBackground *bool  `json:"isBackground"`
		Model        string `json:"model"`
	} `json:"cognition.ai/subagent_started"`
	Completed *struct {
		AgentID string `json:"agentId"`
		Success bool   `json:"success"`
		Summary string `json:"summary"`
		Depth   int    `json:"depth"`
	} `json:"cognition.ai/subagent_completed"`
	Context struct {
		ParentAgentID string `json:"parentAgentId"`
	} `json:"cognition.ai/subagent_context"`
}

func parseDevinMeta(raw json.RawMessage) devinMeta {
	var m devinMeta
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return devinMeta{}
	}
	return m
}

// mergeMCPTool folds the structured fields of one report into the MCP tool
// name a call already holds. Only mcp__<server>__<tool> values count. Names
// that differ become "mcp__", which matches no attached server, so the
// request is refused; that conflict stays for the rest of the call.
func mergeMCPTool(cur string, fields ...string) string {
	for _, f := range fields {
		switch {
		case !strings.HasPrefix(f, "mcp__"):
		case cur == "":
			cur = f
		case cur != f:
			return "mcp__"
		}
	}
	return cur
}

// completeMCPTool reports whether name is a complete mcp__<server>__<tool>:
// the prefix, a non-empty server, and a non-empty tool after it.
func completeMCPTool(name string) bool {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return false
	}
	server, tool, ok := strings.Cut(rest, "__")
	return ok && server != "" && tool != ""
}

func (m devinMeta) parent() string { return m.Context.ParentAgentID }

// claudeMeta is the adapter-local recognition table for Claude Code's ACP
// dialect: the background task a tool response launched, and the origin
// marker an agent-initiated run ends with. claudeCode and _claude keys
// never cross into records.
type claudeMeta struct {
	ClaudeCode struct {
		ToolResponse *struct {
			BackgroundTaskID string `json:"backgroundTaskId"`
		} `json:"toolResponse"`
	} `json:"claudeCode"`
	Origin *struct {
		Kind     string `json:"kind"`
		Producer string `json:"producer"`
		RunID    string `json:"runId"`
	} `json:"_claude/origin"`
}

func parseClaudeMeta(raw json.RawMessage) claudeMeta {
	var m claudeMeta
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return claudeMeta{}
	}
	return m
}

// selfDescribingToolUpdate reports the only case in which an update may
// introduce a record: it carries enough truth to be a record rather than a
// pulse — a title, a kind, or input.
func selfDescribingToolUpdate(u acp.SessionUpdate) bool {
	if strings.TrimSpace(u.Title) != "" || strings.TrimSpace(u.Kind) != "" {
		return true
	}
	raw := strings.TrimSpace(string(u.RawInput))
	return raw != "" && raw != "null" && raw != "{}"
}

// dropUnknown records one diagnostic per id. Bare lifecycle pulses can repeat
// for minutes; one line keeps the evidence without turning the log into the pulse.
func (t *turnSink) dropUnknown(id, why string) {
	if t.droppedUnknown[id] {
		return
	}
	t.droppedUnknown[id] = true
	log := t.log
	if log == nil {
		log = slog.Default()
	}
	log.Warn("agent tool update dropped", "toolCall", id, "why", why)
}

// applySubagentLifecycle consumes Devin's lifecycle updates without minting a
// record for the agentId they use as toolCallId. Started binds the id to the
// matching unbound run call; completed annotates only through that written id.
func (t *turnSink) applySubagentLifecycle(u acp.SessionUpdate, meta devinMeta) {
	if st := meta.Started; st != nil {
		agentID := st.AgentID
		if agentID == "" {
			agentID = u.ToolCallID
		}
		run := t.findUnboundRun(st.Title, st.Task)
		if run == nil {
			t.dropUnknown(u.ToolCallID, "subagent lifecycle has no run call")
			return
		}
		if run.keys == nil {
			run.keys = map[string]string{}
		}
		run.keys["acp.subagent.id"] = agentID
		if st.Profile != "" {
			run.keys["acp.subagent.profile"] = st.Profile
		}
		if st.Model != "" {
			run.keys["acp.subagent.model"] = st.Model
		}
		if st.Depth != 0 {
			run.keys["acp.subagent.depth"] = strconv.Itoa(st.Depth)
		}
		if st.IsBackground != nil {
			run.keys["acp.subagent.background"] = strconv.FormatBool(*st.IsBackground)
		}
		t.announceKeys(run)
		return
	}
	co := meta.Completed
	agentID := co.AgentID
	if agentID == "" {
		agentID = u.ToolCallID
	}
	for _, id := range t.order {
		c := t.calls[id]
		if c.keys["acp.subagent.id"] != agentID {
			continue
		}
		// success false is not a specified state. Writing it, or a
		// summary beside it, would be a failed card. Leave the run
		// without success true: that is the incomplete path.
		if !co.Success {
			return
		}
		c.keys["acp.subagent.success"] = "true"
		if co.Summary != "" {
			c.keys["acp.subagent.summary"] = co.Summary
		}
		if co.Depth != 0 {
			c.keys["acp.subagent.depth"] = strconv.Itoa(co.Depth)
		}
		t.announceKeys(c)
		return
	}
	t.dropUnknown(u.ToolCallID, "subagent completion has no bound run call")
}

// announceKeys sends the run's keys again once the opening frame has
// already gone out. The call id stays the parent tool-call id. A call
// that has not been announced yet carries the keys on its first frame.
func (t *turnSink) announceKeys(c *callRecord) {
	if c != nil && c.emitted {
		t.emitCall(c)
	}
}

// findUnboundRun correlates a started lifecycle with a run call of this turn:
// exact title+task first, then the most recent unbound run call. Correlation
// never uses progress or timing — identity alone.
func (t *turnSink) findUnboundRun(title, task string) *callRecord {
	var fallback *callRecord
	for _, v := range slices.Backward(t.order) {
		c := t.calls[v]
		if c.inference != "run_subagent" || c.keys["acp.subagent.id"] != "" {
			continue
		}
		if fallback == nil {
			fallback = c
		}
		var input struct {
			Title string `json:"title"`
			Task  string `json:"task"`
		}
		if json.Unmarshal([]byte(c.input), &input) == nil && input.Title == title && input.Task == task {
			return c
		}
	}
	return fallback
}

// progress emits the tool-call event once the call has started running
// (agents first announce a call, then fill in its input), then streams
// output as it grows.
func (t *turnSink) progress(c *callRecord) {
	if !c.emitted && c.status != "" && c.status != "pending" {
		t.emitCall(c)
	}
	member := c.keys["acp.subagent.parent"] != ""
	if c.emitted && !member && c.output != c.sent {
		chunk := c.output
		if strings.HasPrefix(c.output, c.sent) {
			chunk = c.output[len(c.sent):]
		} else if c.sent != "" {
			chunk = "\n" + c.output
		}
		c.sent = c.output
		if tc, err := c.entity(); err == nil {
			t.emit(event.NewToolOutputEvent(tc, chunk))
		}
	}
	// The agent's terminal update is the explicit success/fail signal —
	// output wording is not a reliable classifier for every tool.
	if !c.resultSent && !member && (c.status == "completed" || c.status == "failed") {
		if tc, err := c.entity(); err == nil {
			c.resultSent = true
			failed := c.status == "failed"
			tc.SetFailed(failed)
			// The event carries the call's output so a PostToolUse hook reads
			// what the tool returned (ADR-0023 §8).
			tc.SetOutput(c.output)
			t.emit(event.NewToolResultEvent(tc, failed))
		}
	}
}

func (t *turnSink) emitCall(c *callRecord) {
	tc, err := c.entity()
	if err != nil {
		return
	}
	c.emitted = true
	t.emit(event.NewToolCallEvent(tc))
}

// entity renders the record as a delegated tool call.
func (c *callRecord) entity() (entity.ToolCall, error) {
	// The machine identity of a delegated call is the agent's tool name when it
	// reports one, else its ACP kind; the human title rides beside it.
	name := c.name
	if name == "" {
		name = c.kind
	}
	if name == "" {
		name = "tool"
	}
	input := c.input
	if input == "" {
		input = "{}"
	}
	tc, err := entity.NewToolCall(c.id, name, input, enum.TooltypeDelegated)
	if err != nil {
		return entity.ToolCall{}, err
	}
	tc.SetTitle(c.title)
	tc.SetKind(c.kind)
	for key, value := range c.keys {
		tc.SetOptionalContent(key, value)
	}
	tc.SetCallAt(c.at)
	return tc, nil
}

// permission asks the approver about one of this turn's tool calls and
// renders the answer for the agent.
func (t *turnSink) permission(ctx context.Context, req acp.PermissionRequest) acp.PermissionResponse {
	tool := acp.ParsePermissionToolCall(req.ToolCall)
	var options []valueobject.ApprovalOption
	for _, o := range req.Options {
		choice, ok := enum.ParseApprovalChoice(o.Kind)
		if !ok {
			continue
		}
		options = append(options, valueobject.ApprovalOption{ID: o.OptionID, Name: o.Name, Choice: choice})
	}

	t.mu.Lock()
	if t.done || t.approve == nil {
		t.mu.Unlock()
		return cancelledPermission()
	}
	title, kind, input := tool.Title, tool.Kind, strings.TrimSpace(string(tool.RawInput))
	meta := parseDevinMeta(tool.Meta)
	mcpName := ""
	// The name the owner's tool hooks judge the request under: the agent's
	// own name for the tool, or its ACP kind when it reports none — the same
	// rule the call record reads — and the MCP tool's own name when the
	// structured fields agreed on a complete mcp__<server>__<tool>.
	hookName := ""
	if tool.ToolCallID != "" {
		c := t.call(tool.ToolCallID)
		if title != "" {
			c.title = title
		}
		if kind != "" {
			c.kind = kind
		}
		if input != "" && input != "null" && input != "{}" {
			c.input = input
		}
		// The request's names and the record's as they stood before this
		// request must all agree; any difference stays "mcp__" and is
		// refused, so a conflicting report never picks a winner.
		mcpName = mergeMCPTool(c.mcpTool, tool.Name, meta.PermissionRule, meta.ToolName)
		c.mcpTool = mcpName
		// The owner sees the call's card before the question about it.
		if !c.emitted {
			t.emitCall(c)
		}
		title, kind, input = c.title, c.kind, c.input
		hookName = c.name
		if hookName == "" {
			hookName = c.kind
		}
	} else {
		mcpName = mergeMCPTool("", tool.Name, meta.PermissionRule, meta.ToolName)
		hookName = tool.Name
		if hookName == "" {
			hookName = tool.Kind
		}
	}
	if hookName == "" {
		hookName = "tool"
	}
	if completeMCPTool(mcpName) {
		hookName = mcpName
	}
	t.mu.Unlock()

	id, err := valueobject.NewID("apr", "")
	if err != nil {
		return cancelledPermission()
	}
	request, err := valueobject.NewApprovalRequest(id.String(), tool.ToolCallID, title, input, enum.ParseToolAction(kind), options)
	if err != nil {
		return cancelledPermission()
	}
	request = request.WithPaths(approvalPaths(tool, input))
	request = request.WithTool(mcpName)
	request = request.WithName(hookName)
	// The request's ctx ends with the process; the turn's ends with the
	// owner's cancel. Either one withdraws the question.
	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	t.mu.Lock()
	t.asking++
	askedAt := time.Now().UnixMilli()
	t.mu.Unlock()
	optionID, err := t.approve(askCtx, request)
	t.mu.Lock()
	t.asking--
	t.noteOwnerWaitLocked(askedAt)
	t.mu.Unlock()
	if askCtx.Err() != nil {
		// A canceled turn never gets an answer selected — the request is
		// withdrawn even when the approver returned one anyway.
		return cancelledPermission()
	}
	if _, ok := request.Option(optionID); err != nil || !ok {
		optionID = ""
	}
	t.recordApproval(request, optionID)
	if optionID == "" {
		return cancelledPermission()
	}
	return acp.PermissionResponse{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optionID}}
}

// elicitation asks the owner for the input the agent requests, while the
// turn lasts. Without an elicitor every request is declined.
func (t *turnSink) elicitation(ctx context.Context, params json.RawMessage) (valueobject.ElicitationAnswer, error) {
	var req struct {
		Mode    string          `json:"mode"`
		Message string          `json:"message"`
		Schema  json.RawMessage `json:"requestedSchema"`
		URL     string          `json:"url"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return valueobject.ElicitationAnswer{}, fmt.Errorf("invalid elicitation request")
	}
	if req.Mode == "" {
		req.Mode = "form"
	}
	id, err := valueobject.NewID("eli", "")
	if err != nil {
		return valueobject.ElicitationAnswer{}, err
	}
	e, err := valueobject.NewElicitation(id.String(), req.Mode, req.Message, req.Schema, req.URL)
	if err != nil {
		return valueobject.ElicitationAnswer{}, err
	}
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if done || t.elicit == nil {
		// No answer surface: the request declines at once, recorded
		// unattended so it never reads as an owner's refusal.
		answer := valueobject.ElicitationAnswer{Action: "decline", ResolvedBy: "unattended"}
		t.recordElicitation(e, answer)
		return answer, nil
	}
	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	askedAt := time.Now().UnixMilli()
	answer, err := t.elicit(askCtx, e)
	t.mu.Lock()
	t.noteOwnerWaitLocked(askedAt)
	t.mu.Unlock()
	if err != nil {
		// The request died with its context — cancelled for the agent,
		// recorded unanswered.
		if answer.ResolvedBy == "" {
			answer.ResolvedBy = "unanswered"
		}
		answer.Action, answer.Content = "cancel", nil
	} else if answer.ResolvedBy == "" {
		answer.ResolvedBy = "owner"
	}
	t.recordElicitation(e, answer)
	return answer, nil
}

// recordElicitation keeps the request and how it resolved — the wire
// action plus its source — as a turn part; a finished turn records none.
func (t *turnSink) recordElicitation(e valueobject.Elicitation, a valueobject.ElicitationAnswer) {
	t.mu.Lock()
	if !t.done {
		t.parts = append(t.parts, entity.NewElicitationPart(e, a))
	}
	t.mu.Unlock()
}

// finish seals the turn into one assistant message. A turn that produced
// nothing and failed yields no message.
func (t *turnSink) finish(res acp.PromptResult, callErr error, cancelled bool) (*entity.Message, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Updates held for a steer still in flight belong to this turn.
	for _, u := range t.held {
		t.apply(u)
	}
	t.held, t.gated = nil, false
	t.done = true

	reason := finishReason(res.StopReason)
	if callErr != nil || cancelled {
		reason = enum.FinishReasonInterrupted
	}
	if len(t.parts) == 0 && callErr != nil {
		return nil, nil
	}
	var text strings.Builder
	for _, p := range t.parts {
		if p.Kind == entity.MessagePartText {
			text.WriteString(p.Text)
		}
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, text.String())
	if err != nil {
		return nil, err
	}
	for _, id := range t.order {
		c := t.calls[id]
		tc, err := c.entity()
		if err != nil {
			continue
		}
		if !c.emitted {
			t.emit(event.NewToolCallEvent(tc))
		}
		if err := msg.AddToolCall(tc); err != nil {
			continue
		}
		member := c.keys["acp.subagent.parent"] != ""
		if member {
			// Member activity never receives a completion. It keeps only what
			// was introduced; inventing output or a failed verdict would lie.
			continue
		}
		out := c.output
		switch {
		case c.status == "failed" && out == "":
			out = "failed"
		case c.status != "completed" && c.status != "failed" && reason == enum.FinishReasonInterrupted:
			line := dservice.StopLine(context.Cause(t.ctx), time.Since(c.at))
			if line == "" {
				line = "interrupted"
			}
			out = strings.TrimSpace(out + "\n" + line)
		}
		failed := c.status != "completed"
		_ = msg.SetToolOutput(id, out)
		_ = msg.SetToolFailed(id, failed)
		// A call still open when the prompt ends never reached a terminal
		// status; it did not succeed, so the live row must say so.
		if !c.resultSent {
			c.resultSent = true
			tc.SetFailed(failed)
			// The event carries the call's output so a PostToolUse hook reads
			// what the tool returned (ADR-0023 §8).
			tc.SetOutput(out)
			t.emit(event.NewToolResultEvent(tc, failed))
		}
	}
	msg.SetParts(t.parts)
	msg.SetFinishReason(reason)
	u, rawUsage := usage(res.Usage)
	telemetry := t.telemetryLocked(res.Meta)
	telemetry.RawUsage = rawUsage
	var costUSD *float64
	if t.cost != nil {
		costUSD = t.cost.close()
	}
	t.emit(event.NewAgentFinishedEvent(reason, u, telemetry, costUSD))
	return &msg, nil
}

// telemetryLocked answers what this prompt measured for the telemetry row and
// the reply's stats.
func (t *turnSink) telemetryLocked(meta json.RawMessage) valueobject.AgentTurnTelemetry {
	out := valueobject.AgentTurnTelemetry{
		Model:          servedModel(meta, t.askedModel),
		ModelMS:        t.modelTimeLocked(time.Now().UnixMilli()),
		StreamedTokens: t.measure.streamed / 4,
	}
	if t.promptedAt > 0 && t.measure.firstActivityAt > t.promptedAt {
		out.TTFTMS = t.measure.firstActivityAt - t.promptedAt
	}
	return out
}

// servedModel reads the model an agent says it served the prompt with:
// _meta.quota.model_usage lists one entry per model the turn spent tokens
// on. asked is the model the prompt asked for — it narrows several entries
// to the ones it names, and both it and each entry lose one trailing
// "[...]" variant suffix ("claude-opus-5-6[1m]" reports as
// "claude-opus-5-6") before they are compared.
func servedModel(meta json.RawMessage, asked string) string {
	if len(meta) == 0 {
		return ""
	}
	var payload struct {
		Quota struct {
			ModelUsage []struct {
				Model      string `json:"model"`
				TokenCount struct {
					TotalTokens float64 `json:"totalTokens"`
				} `json:"token_count"`
			} `json:"model_usage"`
		} `json:"quota"`
	}
	if err := json.Unmarshal(meta, &payload); err != nil {
		return ""
	}
	type entry struct {
		model  string
		tokens float64
	}
	var all []entry
	for _, u := range payload.Quota.ModelUsage {
		name := stripModelVariant(u.Model)
		if name == "" {
			continue
		}
		all = append(all, entry{model: name, tokens: u.TokenCount.TotalTokens})
	}
	if len(all) == 0 {
		return ""
	}
	if len(all) == 1 {
		return all[0].model
	}
	asked = stripModelVariant(asked)
	if asked != "" && asked != "default" {
		var kept []entry
		for _, e := range all {
			if e.model == asked || slices.Contains(strings.Split(e.model, "-"), asked) {
				kept = append(kept, e)
			}
		}
		if len(kept) > 0 {
			all = kept
		}
	}
	best := all[0]
	for _, e := range all[1:] {
		if e.tokens > best.tokens {
			best = e
		}
	}
	return best.model
}

// stripModelVariant removes one trailing "[...]" suffix — the context
// variant an agent appends to a model id, like "[1m]".
func stripModelVariant(model string) string {
	if i := strings.LastIndexByte(model, '['); i >= 0 && strings.HasSuffix(model, "]") {
		return model[:i]
	}
	return model
}

// agentCost is a session's watermark over the cumulative dollar cost its
// agent reports in usage_update. The report is a running total for the
// whole agent session, not a per-turn figure, so a turn's cost is the
// growth since the previous turn closed: charged is the cumulative already
// attributed to finished turns, latest the last USD cumulative observed.
// A session opened fresh starts charged at 0; a resumed one — session/load,
// or a runtime restart — has no baseline, and its first reporting turn only
// establishes it, because the agent's total already carries the earlier
// turns.
type agentCost struct {
	mu       sync.Mutex
	charged  float64 // cumulative already attributed to finished turns
	latest   float64 // last USD cumulative observed
	observed bool    // latest is meaningful — a USD cost was reported
	baseline bool    // charged is established; false only for a resumed session before its first close
}

// observe records one USD cumulative the agent reported. An unusable amount
// — negative, NaN, or infinite — is not a cumulative and is ignored.
func (c *agentCost) observe(amount float64) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.latest, c.observed = amount, true
}

// close answers the cost the turn that just ended may claim and moves the
// watermark forward. The answer is nil when there is no USD baseline to
// difference against: the session never reported a cost, or a resumed
// session's first reporting turn is still establishing it — that turn's
// spend stays uncharged rather than billing the session's whole history to
// it. A cumulative that fell below charged is a reset (the agent's /clear,
// a fresh agent-side session): the whole new cumulative is this turn's
// cost. Anything else is the growth since the last close, 0 included.
func (c *agentCost) close() *float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.observed {
		return nil
	}
	if !c.baseline {
		c.charged, c.baseline = c.latest, true
		return nil
	}
	var delta float64
	switch {
	case c.latest < c.charged:
		delta = c.latest
	case c.latest > c.charged:
		delta = c.latest - c.charged
	}
	c.charged = c.latest
	return &delta
}

// finishReason maps an ACP stop reason onto the normalized set.
func finishReason(stop string) enum.FinishReason {
	switch stop {
	case "max_tokens", "max_turn_requests":
		return enum.FinishReasonLength
	case "refusal":
		return enum.FinishReasonContentFilter
	case "cancelled":
		return enum.FinishReasonInterrupted
	}
	return enum.FinishReasonStop
}

// usage reads the optional token accounting a prompt result may carry.
// ACP's Usage does not say whether inputTokens includes the cache counters,
// and agents differ: claude-agent-acp and codex-acp report uncached input
// (totalTokens = input + cachedRead + cachedWrite + output), Devin an
// inclusive input with its cached subset (totalTokens = input + output).
// totalTokens — "the sum of all token types" — tells the layouts apart; with
// no total to check, an input smaller than its cache counters can only be the
// uncached part.
func usage(raw json.RawMessage) (valueobject.Usage, valueobject.RawTokenUsage) {
	var u struct {
		TotalTokens       *int `json:"totalTokens"`
		InputTokens       *int `json:"inputTokens"`
		OutputTokens      *int `json:"outputTokens"`
		CachedReadTokens  *int `json:"cachedReadTokens"`
		CachedWriteTokens *int `json:"cachedWriteTokens"`
		ThoughtTokens     *int `json:"thoughtTokens"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return valueobject.Usage{}, valueobject.RawTokenUsage{}
	}
	rawUsage := valueobject.RawTokenUsage{
		Input:      u.InputTokens,
		CacheRead:  u.CachedReadTokens,
		CacheWrite: u.CachedWriteTokens,
		Output:     u.OutputTokens,
		Total:      u.TotalTokens,
	}
	input := coretext.TokenCount(u.InputTokens)
	cacheRead := coretext.TokenCount(u.CachedReadTokens)
	cacheWrite := coretext.TokenCount(u.CachedWriteTokens)
	output := coretext.TokenCount(u.OutputTokens)
	total := coretext.TokenCount(u.TotalTokens)
	cached := cacheRead + cacheWrite
	// ACP does not say whether outputTokens holds the thoughts; the total
	// does. When it only adds up with them counted separately, they are
	// output the count left out.
	if thought := coretext.TokenCount(u.ThoughtTokens); thought > 0 &&
		(total == input+cached+output+thought || total == input+output+thought) {
		output += thought
	}
	build := valueobject.NewUsageFromTotal
	if input < cached || (total > 0 && total == input+cached+output) {
		build = valueobject.NewUsage
	}
	v, err := build(input, cacheRead, cacheWrite, output)
	if err != nil {
		return valueobject.Usage{}, rawUsage
	}
	return v, rawUsage
}

// openingFence is a Markdown code fence that starts a text, with its info word.
var openingFence = regexp.MustCompile("^(`{3,})[^`\n]*\n")

// unfence answers the text inside a block that is one whole code fence, and
// any other text as it is. Agents fence a tool's plain output for clients that
// render it as Markdown (Claude Code does, for every command); a tool card
// shows it as it was printed, so the fence would read as output.
func unfence(text string) string {
	open := openingFence.FindStringSubmatch(text)
	if open == nil {
		return text
	}
	body, closed := strings.CutSuffix("\n"+strings.TrimRight(text[len(open[0]):], "\n"), "\n"+open[1])
	if !closed {
		return text
	}
	// A line inside that closes the fence means the text holds several.
	for line := range strings.Lines(body) {
		if rest := strings.TrimLeft(line, " "); strings.HasPrefix(rest, open[1]) && strings.Trim(rest, "` \t\r\n") == "" {
			return text
		}
	}
	return strings.TrimPrefix(body, "\n")
}

// toolOutput renders a tool call's content blocks as display text: text
// blocks without the fence around them, diffs as a header plus the new text. rawOutput is the
// fallback when the agent sent no content.
func toolOutput(content, rawOutput json.RawMessage) string {
	var blocks []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
		Path    string          `json:"path"`
		OldText *string         `json:"oldText"`
		NewText string          `json:"newText"`
	}
	var out []string
	if len(content) > 0 && json.Unmarshal(content, &blocks) == nil {
		for _, b := range blocks {
			switch b.Type {
			case "content":
				if text := acp.DecodeTextContent(b.Content); text != "" {
					out = append(out, unfence(text))
				}
			case "diff":
				verb := "edit"
				if b.OldText == nil {
					verb = "create"
				}
				out = append(out, verb+" "+b.Path+" ("+strconv.Itoa(strings.Count(b.NewText, "\n")+1)+" lines)")
			}
		}
	}
	if len(out) > 0 {
		return strings.Join(out, "\n")
	}
	raw := strings.TrimSpace(string(rawOutput))
	if raw == "" || raw == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(rawOutput, &s) == nil {
		return s
	}
	return raw
}

// terminal streams a terminal's output into the tool call showing it.
func (t *turnSink) terminal(u TerminalUpdate) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	id, ok := t.terms[u.ID]
	if !ok {
		return
	}
	c := t.calls[id]
	if c == nil {
		return
	}
	c.output = u.Output
	t.progress(c)
}

// recordApproval keeps the question and its answer ("" withdrawn) in the
// message, so the transcript shows the decision after a reload.
func (t *turnSink) recordApproval(r valueobject.ApprovalRequest, optionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.parts = append(t.parts, entity.NewApprovalPart(r, optionID))
	}
}

// approvalPathKeys are the input fields a permission request may name its
// actionable files under, across the agents' dialects.
var approvalPathKeys = []string{"path", "file_path", "filePath", "from", "to", "source", "destination"}

// approvalPaths normalizes the locations a permission request acts on:
// the ACP locations array's {path} entries, the recognized string keys of
// the call's effective raw input, and a string-list "paths". Distinct
// non-blank spellings only — the policy answer decides what they mean.
func approvalPaths(tool acp.ToolCall, input string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p = strings.TrimSpace(p); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	var locs []struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(tool.Locations, &locs) == nil {
		for _, l := range locs {
			add(l.Path)
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &fields) == nil {
		for _, key := range approvalPathKeys {
			var p string
			if json.Unmarshal(fields[key], &p) == nil {
				add(p)
			}
		}
		var list []string
		if json.Unmarshal(fields["paths"], &list) == nil {
			for _, p := range list {
				add(p)
			}
		}
	}
	return out
}

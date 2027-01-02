package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A reply is written into the room's history while it streams (ADR-0031):
// reply_stream lines carry its pieces, and the message line that commits it
// holds only what they do not. tool_stream lines do the same for the live
// output of a call, closed by its tool_output patch.

// minStreamed is the shortest text worth taking from the stream: below it the
// marker costs more than the text.
const minStreamed = 32

// BeginReplyStream writes a stream's first pieces; the first line also names
// the reply's author and start.
func (r *ConversationRepository) BeginReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	return r.appendStream(convID, head, pieces, true)
}

// AppendReplyStream adds pieces to a stream that began.
func (r *ConversationRepository) AppendReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	return r.appendStream(convID, head, pieces, false)
}

func (r *ConversationRepository) appendStream(convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece, begin bool) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := validID(head.MessageID); err != nil {
		return fmt.Errorf("stream head messageId: %w", err)
	}
	if head.CreatedAt.IsZero() {
		return errors.New("stream head: createdAt is required")
	}
	if len(pieces) == 0 {
		return errors.New("stream: no pieces to write")
	}
	lines := make([]any, 0, len(pieces))
	for i, p := range pieces {
		if err := validStreamPiece(p); err != nil {
			return err
		}
		line := lineRecord{Type: lineReplyStream, MessageID: head.MessageID, CallID: p.CallID, Output: p.Output, Result: p.Result}
		if head.ToolCallID != "" {
			if p.CallID != head.ToolCallID || p.Output == "" {
				return errors.New("tool stream: a piece must be output of its call")
			}
			line.Type = lineToolStream
		} else if begin && i == 0 {
			line.Stream = &streamHeadRecord{
				Author:    authorRecord{AgentID: head.Author.AgentID, ProviderID: head.Author.ProviderID, ModelID: head.Author.ModelID},
				CreatedAt: head.CreatedAt,
			}
		}
		if p.Part != nil {
			part := encodeMessagePart(*p.Part)
			line.Part = &part
		}
		if p.Call != nil {
			call := encodeToolCall(*p.Call)
			line.Call = &call
		}
		lines = append(lines, line)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	if begin {
		if _, err := r.readMeta(convID); err != nil {
			return err
		}
	}
	return appendLines(filepath.Join(r.convDir(convID), activeFile), lines)
}

// OpenReplyStreams returns the streams whose message, or whose call's output,
// the history does not hold. A room with none answers from its tail without
// reading the history.
func (r *ConversationRepository) OpenReplyStreams(ctx context.Context, convID string) ([]drepo.ReplyStream, error) {
	var out []drepo.ReplyStream
	err := r.withTail(ctx, convID, func(t *roomTail) error {
		if len(t.openReplies) == 0 && len(t.openTools) == 0 {
			return nil
		}
		lines, err := readLines(filepath.Join(r.convDir(convID), activeFile))
		if err != nil {
			return err
		}
		streams := map[string]int{}
		owners := map[string]messageRecord{}
		for _, raw := range lines {
			var lr lineRecord
			if err := json.Unmarshal(raw, &lr); err != nil {
				return fmt.Errorf("conversation %s: corrupt line: %w", convID, err)
			}
			key := ""
			switch lr.Type {
			case lineMessage:
				if lr.Data != nil {
					owners[lr.Data.ID] = *lr.Data
				}
				continue
			case lineReplyStream:
				if !t.openReplies[lr.MessageID] {
					continue
				}
				key = lr.MessageID
			case lineToolStream:
				key = previewKey(lr.MessageID, lr.CallID)
				if _, stored := owners[lr.MessageID]; !t.openTools[key] || !stored {
					continue // a preview of a message that is gone is inert
				}
			default:
				continue
			}
			i, known := streams[key]
			if !known {
				head := drepo.ReplyStreamHead{MessageID: lr.MessageID}
				if lr.Type == lineToolStream {
					head.ToolCallID = lr.CallID
					head.CreatedAt = owners[lr.MessageID].CreatedAt
				} else {
					if lr.Stream == nil {
						return fmt.Errorf("conversation %s: reply stream %s has no opening line", convID, lr.MessageID)
					}
					a := lr.Stream.Author
					head.Author = valueobject.Author{AgentID: a.AgentID, ProviderID: a.ProviderID, ModelID: a.ModelID}
					head.CreatedAt = lr.Stream.CreatedAt
				}
				i = len(out)
				streams[key] = i
				out = append(out, drepo.ReplyStream{Head: head})
			}
			p, err := decodeStreamPiece(lr)
			if err != nil {
				return fmt.Errorf("conversation %s: %w", convID, err)
			}
			out[i].Pieces = append(out[i].Pieces, p)
		}
		return nil
	})
	return out, err
}

// PersistStreamMessage appends the reply's message line, leaving to the
// reply_stream lines what they already hold.
func (r *ConversationRepository) PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (inserted bool, err error) {
	if err := validID(convID); err != nil {
		return false, err
	}
	if msg.Role() != enum.RoleAssistant {
		return false, fmt.Errorf("stream message %s: role %q is not assistant", msg.ID(), msg.Role())
	}
	if err := validID(msg.ID()); err != nil {
		return false, fmt.Errorf("stream message id: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return false, err
	}
	defer unlock()
	meta, err := r.readMeta(convID)
	if err != nil {
		return false, err
	}
	dir := r.convDir(convID)
	lines, err := readLines(filepath.Join(dir, activeFile))
	if err != nil {
		return false, err
	}
	active := 0
	found, foundAssistant := false, false
	var stream []lineRecord
	for _, l := range lines {
		var probe struct {
			Type      string `json:"type"`
			MessageID string `json:"messageId"`
			Data      *struct {
				ID   string `json:"id"`
				Role string `json:"role"`
			} `json:"data"`
		}
		if err := json.Unmarshal(l, &probe); err != nil {
			return false, fmt.Errorf("conversation %s: corrupt active line: %w", convID, err)
		}
		if probe.Type == lineReplyStream && probe.MessageID == msg.ID() {
			var lr lineRecord
			if err := json.Unmarshal(l, &lr); err != nil {
				return false, fmt.Errorf("conversation %s: corrupt active line: %w", convID, err)
			}
			stream = append(stream, lr)
		}
		if probe.Type != lineMessage {
			continue
		}
		active++
		if probe.Data != nil && probe.Data.ID == msg.ID() {
			found = true
			role, ok := enum.ParseRole(probe.Data.Role)
			foundAssistant = ok && role == enum.RoleAssistant
		}
	}
	sealed, err := sealedMessages(convID, meta, active)
	if err != nil {
		return false, err
	}
	if found {
		if !foundAssistant {
			return false, fmt.Errorf("conversation %s: message %s exists but is not an assistant reply", convID, msg.ID())
		}
	} else {
		data, err := closeStream(encodeMessage(msg), stream)
		if err != nil {
			return false, fmt.Errorf("conversation %s: %w", convID, err)
		}
		if err := appendLine(filepath.Join(dir, activeFile), lineRecord{Type: lineMessage, Data: &data}); err != nil {
			return false, err
		}
		inserted = true
		active++
	}
	return inserted, r.writeCounts(convID, meta, active, sealed)
}

// RecountMessages repairs the counters of a room that died between a message
// line and the metadata that counts it.
func (r *ConversationRepository) RecountMessages(ctx context.Context, convID string) error {
	if err := validID(convID); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	meta, err := r.readMeta(convID)
	if err != nil {
		return err
	}
	lines, err := readLines(filepath.Join(r.convDir(convID), activeFile))
	if err != nil {
		return err
	}
	active := 0
	for _, l := range lines {
		var probe struct{ Type string }
		if err := json.Unmarshal(l, &probe); err != nil {
			return fmt.Errorf("conversation %s: corrupt active line: %w", convID, err)
		}
		if probe.Type == lineMessage {
			active++
		}
	}
	sealed, err := sealedMessages(convID, meta, active)
	if err != nil {
		return err
	}
	return r.writeCounts(convID, meta, active, sealed)
}

// sealedMessages derives how many messages the archive holds. A negative
// answer means the metadata is inconsistent, and an active tail smaller than
// the metadata claims means history went missing — neither may be written over
// silently.
func sealedMessages(convID string, meta metaRecord, active int) (int, error) {
	sealed := meta.MessageCount - meta.ActiveCount
	if sealed < 0 {
		return 0, fmt.Errorf("conversation %s: metadata inconsistent: messageCount %d below activeCount %d", convID, meta.MessageCount, meta.ActiveCount)
	}
	if active < meta.ActiveCount {
		return 0, fmt.Errorf("conversation %s: active history holds %d messages, metadata claims %d — refusing to hide missing history", convID, active, meta.ActiveCount)
	}
	return sealed, nil
}

func (r *ConversationRepository) writeCounts(convID string, meta metaRecord, active, sealed int) error {
	if meta.ActiveCount == active && meta.MessageCount == sealed+active {
		return nil
	}
	meta.ActiveCount = active
	meta.MessageCount = sealed + active
	return r.writeMeta(convID, meta)
}

// closeStream renders a reply's message line against the stream before it.
// What a reader would resolve is compared with the reply itself, so the line
// either reproduces the message exactly or carries it whole.
func closeStream(full messageRecord, stream []lineRecord) (messageRecord, error) {
	if len(stream) == 0 {
		return full, nil
	}
	folded, err := foldStreamLines(stream)
	if err != nil {
		return messageRecord{}, err
	}
	out := full
	var s streamedRecord
	if n := commonText(folded.Content, full.Content); n >= minStreamed {
		s.Content, out.Content = n, full.Content[n:]
	}
	for s.Parts < len(folded.Parts) && s.Parts < len(full.Parts) {
		have, want := encodeMessagePart(folded.Parts[s.Parts]), full.Parts[s.Parts]
		if reflect.DeepEqual(have, want) {
			s.Parts++
			continue
		}
		text := have.Text
		have.Text = want.Text
		if rest, ok := strings.CutPrefix(want.Text, text); ok && reflect.DeepEqual(have, want) {
			s.Parts++
			s.Tail = rest
		}
		break
	}
	out.Parts = full.Parts[s.Parts:]
	out.ToolCalls = append([]toolCallRecord(nil), full.ToolCalls...)
	for i := range out.ToolCalls {
		call, ok := folded.Call(out.ToolCalls[i].ID)
		if !ok {
			continue
		}
		if in := out.ToolCalls[i].Input; len(in) >= minStreamed && in == call.Call.Input() {
			out.ToolCalls[i].StreamedInput, out.ToolCalls[i].Input = true, ""
		}
		if o := out.ToolCalls[i].Output; o != "" {
			if n := commonText(call.Output, o); n >= minStreamed {
				out.ToolCalls[i].StreamedOutput, out.ToolCalls[i].Output = n, o[n:]
			}
		}
	}
	out.Streamed = &s
	raw, err := json.Marshal(out)
	if err != nil {
		return messageRecord{}, err
	}
	want, err := json.Marshal(full)
	if err != nil {
		return messageRecord{}, err
	}
	var read messageRecord
	if err := json.Unmarshal(raw, &read); err != nil {
		return messageRecord{}, err
	}
	if err := resolveStreamed(&read, stream); err != nil {
		return full, nil
	}
	if got, err := json.Marshal(read); err != nil || string(got) != string(want) || len(raw) >= len(want) {
		return full, nil
	}
	return out, nil
}

// resolveStreamed fills a message line from the reply_stream lines it leaves
// its text to.
func resolveStreamed(rec *messageRecord, stream []lineRecord) error {
	folded, err := foldStreamLines(stream)
	if err != nil {
		return err
	}
	s := *rec.Streamed
	missing := fmt.Errorf("reply %s: its reply_stream lines are missing or damaged", rec.ID)
	if s.Content > len(folded.Content) || s.Parts > len(folded.Parts) {
		return missing
	}
	rec.Content = folded.Content[:s.Content] + rec.Content
	parts := make([]messagePartRecord, 0, s.Parts+len(rec.Parts))
	for _, p := range folded.Parts[:s.Parts] {
		parts = append(parts, encodeMessagePart(p))
	}
	if s.Parts > 0 {
		parts[s.Parts-1].Text += s.Tail
	}
	if rec.Parts = append(parts, rec.Parts...); len(rec.Parts) == 0 {
		rec.Parts = nil
	}
	for i := range rec.ToolCalls {
		c := &rec.ToolCalls[i]
		if !c.StreamedInput && c.StreamedOutput == 0 {
			continue
		}
		call, ok := folded.Call(c.ID)
		if !ok || c.StreamedOutput > len(call.Output) {
			return missing
		}
		if c.StreamedInput {
			c.Input = call.Call.Input()
		}
		c.Output = call.Output[:c.StreamedOutput] + c.Output
		c.StreamedInput, c.StreamedOutput = false, 0
	}
	rec.Streamed = nil
	return nil
}

func foldStreamLines(stream []lineRecord) (drepo.FoldedReply, error) {
	pieces := make([]drepo.ReplyStreamPiece, 0, len(stream))
	for _, lr := range stream {
		p, err := decodeStreamPiece(lr)
		if err != nil {
			return drepo.FoldedReply{}, err
		}
		pieces = append(pieces, p)
	}
	return drepo.FoldReply(pieces)
}

// commonText is the length of what two texts share from their start, never
// inside a character: half of one would not survive JSON.
func commonText(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(b) && !utf8.RuneStart(b[i]) {
		i--
	}
	return i
}

func decodeStreamPiece(rec lineRecord) (drepo.ReplyStreamPiece, error) {
	p := drepo.ReplyStreamPiece{CallID: rec.CallID, Output: rec.Output, Result: rec.Result}
	if rec.Part != nil {
		part, err := decodeMessagePart(*rec.Part)
		if err != nil {
			return drepo.ReplyStreamPiece{}, err
		}
		p.Part = &part
	}
	if rec.Call != nil {
		call, err := decodeToolCall(*rec.Call)
		if err != nil {
			return drepo.ReplyStreamPiece{}, err
		}
		p.Call = &call
	}
	if err := validStreamPiece(p); err != nil {
		return drepo.ReplyStreamPiece{}, err
	}
	return p, nil
}

// validStreamPiece is the piece contract both directions enforce: exactly
// one of a part, a call, or call activity addressed by CallID — and call
// activity carries output XOR result.
func validStreamPiece(p drepo.ReplyStreamPiece) error {
	part, call, id := p.Part != nil, p.Call != nil, p.CallID != ""
	switch {
	case part && !call && !id && p.Output == "" && p.Result == nil:
		return nil
	case call && !part && !id && p.Output == "" && p.Result == nil:
		return nil
	case id && !part && !call && (p.Output != "") != (p.Result != nil):
		return nil
	}
	return errors.New("stream piece: exactly one of part, call, or callId with output/result is required")
}

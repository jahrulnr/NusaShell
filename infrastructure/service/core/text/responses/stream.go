package textresponses

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// sse is one decoded event block — named events, and the payload's own
// type field is the dispatch token.
type sse struct {
	event string
	data  []byte
}

// streamResponse consumes the named-SSE body per the wire rules: text and
// reasoning deltas stream live, output_item.done items accumulate as a
// fallback, and response.completed — which carries the full response
// object — is the commit point. response.incomplete commits with its
// truncation mapping; response.failed/error events are terminal errors.
// An idle past s.idle (reset per event) is a dead connection — reasoning
// phases run minutes with no text output.
func (s *Service) streamResponse(ctx context.Context, resp *http.Response, conv *aggregate.Conversation, onEvent event.TurnEventHandler, att *coretext.Attempt) (entity.TextReply, error) {
	events := make(chan sse)
	errs := make(chan error, 1)
	done := make(chan struct{})
	defer close(done) // unblocks a pending send in the pump on early return
	go readSSE(resp.Body, done, events, errs)

	var (
		fallback []json.RawMessage
		logged   []json.RawMessage
		text     strings.Builder
		reason   strings.Builder
		fns      []*fnAcc
		// summaryPart is the last summary part streamed: output item, part.
		summaryPart [2]int
	)
	timer := time.NewTimer(s.idle)
	defer timer.Stop()

	commitCanceled := func() (entity.TextReply, error) {
		s.logAppend(ctx, "provider.stream", logged)
		committed, err := s.commitCanceled(ctx, conv, onEvent, text.String(), reason.String(), fns, nil, logged)
		if err != nil {
			return committed, err
		}
		return committed, wire.ContextError(ctx)
	}

	for {
		select {
		case <-ctx.Done():
			return commitCanceled()
		case <-timer.C:
			if ctx.Err() != nil {
				return commitCanceled()
			}
			s.logAppend(ctx, "provider.stream", logged)
			return entity.TextReply{}, wire.StreamIdleError()
		case err := <-errs:
			if ctx.Err() != nil {
				return commitCanceled()
			}
			s.logAppend(ctx, "provider.stream", logged)
			if err != nil {
				emit(onEvent, event.NewErrorEvent(err))
				return entity.TextReply{}, err
			}
			// stream closed — terminal events commit from the event
			// branch above, so EOF first means a truncated upstream
			// stream.
			err = apperror.New(502, "upstream stream truncated", nil)
			emit(onEvent, event.NewErrorEvent(err))
			return entity.TextReply{}, err
		case ev := <-events:
			timer.Reset(s.idle)
			if len(ev.data) == 0 {
				continue
			}
			att.MarkFirst() // first real payload — keepalives are dropped above
			var se StreamEvent
			if err := json.Unmarshal(ev.data, &se); err != nil {
				continue // partial/garbage lines are dropped, not fatal
			}
			logged = append(logged, ev.data)
			if se.Response != nil {
				att.CaptureRawUsage(se.Response.Usage.rawUsage())
			}
			// The event name is the dispatch token when the payload omits
			// type — proxies emit `event: response.completed` with a data
			// object that has no type field. A present type still wins.
			kind := se.Type
			if kind == "" {
				kind = ev.event
			}
			switch kind {
			case "response.output_text.delta":
				text.WriteString(se.Delta)
				emit(onEvent, event.NewDeltaEvent(se.Delta))
			case "response.refusal.delta":
				// A refusal is the answer when the provider declines —
				// the terminal item lands it in content, and the live
				// parts need the same display text as it streams.
				text.WriteString(se.Delta)
				emit(onEvent, event.NewDeltaEvent(se.Delta))
			case "response.reasoning_summary_text.delta":
				// Official summary text — published for display, it may
				// cross to the owner. Each part is its own titled section,
				// so a new part starts a new paragraph.
				delta, part := se.Delta, [2]int{se.OutputIndex, se.SummaryIndex}
				if reason.Len() > 0 && part != summaryPart {
					delta = "\n\n" + delta
				}
				summaryPart = part
				reason.WriteString(delta)
				emit(onEvent, event.NewReasoningSummaryEvent(delta))
			case "response.reasoning_text.delta":
				// Raw reasoning remains a distinct ordered content event.
				reason.WriteString(se.Delta)
				emit(onEvent, event.NewReasoningEvent(se.Delta))
			case "response.output_item.added":
				noteFunctionCall(&fns, se.OutputIndex, se.Item, false)
			case "response.function_call_arguments.delta":
				if slot := fnSlot(&fns, se.OutputIndex); slot != nil {
					slot.args.WriteString(se.Delta)
				}
			case "response.function_call_arguments.done":
				if slot := fnSlot(&fns, se.OutputIndex); slot != nil {
					if se.Arguments != "" {
						slot.args.Reset()
						slot.args.WriteString(se.Arguments)
					}
					slot.done = true
				}
			case "response.output_item.done":
				if len(se.Item) > 0 {
					fallback = append(fallback, se.Item)
					noteFunctionCall(&fns, se.OutputIndex, se.Item, true)
				}
			case "response.completed", "response.incomplete":
				// The terminal event is the commit point — close now per
				// the wire rules instead of waiting for server EOF.
				return s.commitStream(ctx, conv, onEvent, se.Response, fallback, logged)
			case "response.failed":
				err := wire.WithRetryAfter(streamFailure(se.Response, ev.data), wire.RetryAfter(resp.Header.Get("Retry-After")))
				s.logAppend(ctx, "provider.stream", logged)
				emit(onEvent, event.NewErrorEvent(err))
				return entity.TextReply{}, err
			case "error":
				err := statusError(streamStatusHint(&ErrorBody{
					Message: se.Message, Code: se.Code, Param: se.Param,
				}), ev.data)
				s.logAppend(ctx, "provider.stream", logged)
				emit(onEvent, event.NewErrorEvent(err))
				return entity.TextReply{}, err
			}
			// response.created, content_part.* — nothing else to fold in; a
			// completed turn still rebuilds from the terminal output.
		}
	}
}

// fnAcc is one function call assembled from argument deltas. done means
// the provider closed the call; a still-open call is kept only when its
// argument JSON has already closed.
type fnAcc struct {
	id, name string
	args     strings.Builder
	done     bool
}

func fnSlot(fns *[]*fnAcc, i int) *fnAcc {
	if i < 0 || i > 64 {
		return nil
	}
	for len(*fns) <= i {
		*fns = append(*fns, &fnAcc{})
	}
	return (*fns)[i]
}

func noteFunctionCall(fns *[]*fnAcc, index int, raw json.RawMessage, done bool) {
	var it ItemShape
	if json.Unmarshal(raw, &it) != nil || it.Type != "function_call" {
		return
	}
	slot := fnSlot(fns, index)
	if slot == nil {
		return
	}
	if it.CallID != "" {
		slot.id = it.CallID
	}
	if it.Name != "" {
		slot.name = it.Name
	}
	if it.Arguments != "" {
		slot.args.Reset()
		slot.args.WriteString(it.Arguments)
	}
	if done {
		slot.done = true
	}
}

func fnComplete(c *fnAcc) bool {
	if c.id == "" || c.name == "" {
		return false
	}
	args := c.args.String()
	if args == "" {
		return c.done
	}
	return json.Valid([]byte(args))
}

// commitCanceled writes the text, reasoning, and finished tool calls that
// arrived before the caller stopped the stream. An open tool-argument
// delta is left out. A stream with nothing to keep is a no-op. The
// synthesized status stays empty: a caller cancel is not truncation, so
// the partial must reach the turn with no verdict and be stamped
// interrupted there — not read as a settled "length" reply.
func (s *Service) commitCanceled(ctx context.Context, conv *aggregate.Conversation, onEvent event.TurnEventHandler, text, reasoning string, calls []*fnAcc, usage *UsageBody, logged []json.RawMessage) (entity.TextReply, error) {
	var output []json.RawMessage
	if text != "" {
		raw, err := json.Marshal(map[string]any{
			"type": "message", "role": "assistant",
			"content": []map[string]string{{"type": "output_text", "text": text}},
		})
		if err != nil {
			return entity.TextReply{}, err
		}
		output = append(output, raw)
	}
	if reasoning != "" {
		raw, err := json.Marshal(map[string]any{
			"type":    "reasoning",
			"summary": []map[string]string{{"type": "summary_text", "text": reasoning}},
		})
		if err != nil {
			return entity.TextReply{}, err
		}
		output = append(output, raw)
	}
	for _, c := range calls {
		if !fnComplete(c) {
			continue
		}
		args := c.args.String()
		if args == "" {
			args = "{}"
		}
		raw, err := json.Marshal(ItemBody{Type: "function_call", CallID: c.id, Name: c.name, Arguments: args})
		if err != nil {
			return entity.TextReply{}, err
		}
		output = append(output, raw)
	}
	if len(output) == 0 {
		return entity.TextReply{}, nil
	}
	return s.commitStream(ctx, conv, onEvent, &ResponseBody{Output: output, Usage: usage}, nil, logged)
}

// commitStream turns the terminal response into the assistant message
// exactly once. response.completed carries the full output array; when it
// is missing (partial implementations), the accumulated output_item.done
// items stand in — better a faithful commit than none.
func (s *Service) commitStream(ctx context.Context, conv *aggregate.Conversation, onEvent event.TurnEventHandler, terminal *ResponseBody, fallback []json.RawMessage, logged []json.RawMessage) (entity.TextReply, error) {
	var reply entity.TextReply
	rb := terminal
	if rb == nil {
		rb = &ResponseBody{Status: "completed", Output: fallback}
	}
	// Usage first: a reply the checks below refuse was billed all the same.
	u, err := decodeUsage(rb.Usage)
	if err != nil {
		return reply, err
	}
	reply.Usage = u
	msg, meta, err := decodeResponse(rb) // reasoning already streamed live
	if err != nil {
		return reply, err
	}
	// A partial proxy may repeat only item shells in the terminal
	// payload — present but carrying nothing deliverable — while the
	// real parts streamed in output_item.done. An output that decodes
	// to no text, calls, or artifacts is an empty output for commit
	// purposes: the accumulated items stand in the same way they do
	// when the terminal array is missing entirely.
	if len(fallback) > 0 && msg.Content() == "" && len(msg.ToolCalls()) == 0 && !meta.artifacts {
		cp := *rb
		cp.Output = fallback
		if alt, altMeta, altErr := decodeResponse(&cp); altErr == nil &&
			(alt.Content() != "" || len(alt.ToolCalls()) > 0 || altMeta.artifacts) {
			rb, msg, meta = &cp, alt, altMeta
		}
	}
	if err := coretext.EmptyAnswerError(ctx, msg, meta.artifacts, "", logged); err != nil {
		return reply, err
	}
	reply.Message = &msg
	coretext.Finish(onEvent, msg, u, nil)
	return reply, nil
}

// streamFailure builds the error for a response.failed terminal event —
// the response object's error field carries the cause when populated.
// Routing checks read the untruncated provider text; FailureMessage owns
// the surfaced wording.
func streamFailure(rb *ResponseBody, raw []byte) error {
	msg, code := "", ""
	if rb != nil && rb.Error != nil {
		msg = rb.Error.Message
		code = errorCode(*rb.Error)
	}
	if code == "rate_limit_exceeded" {
		return apperror.FromStatus(429, wire.FailureMessage(429, msg, code), wire.UpstreamError(raw))
	}
	if contextOverflow(msg, code) {
		return apperror.FromStatus(413, "context length exceeded", wire.UpstreamError(raw))
	}
	return apperror.FromStatus(502, wire.FailureMessage(502, msg, code), wire.UpstreamError(raw))
}

// readSSE pumps named SSE event payloads until EOF — this wire ends on
// response.completed inside the payload grammar, not a [DONE] sentinel.
// Sends select on done so a canceled consumer can't leak the pump.
func readSSE(body io.Reader, done <-chan struct{}, out chan<- sse, errs chan<- error) {
	defer close(errs) // nil receive = clean close
	sc := wire.ScanSSE(body)
	for sc.Scan() {
		name, payload := wire.SSENamed(sc.Bytes())
		if bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		if len(payload) == 0 {
			// Comments/keepalives are traffic too — heartbeat the idle
			// timer; the consumer drops the empty event.
			select {
			case out <- sse{}:
			case <-done:
				return
			}
			continue
		}
		select {
		case out <- sse{event: name, data: payload}:
		case <-done:
			return
		}
	}
	if err := sc.Err(); err != nil {
		errs <- apperror.New(502, "upstream stream broken", err)
	}
}

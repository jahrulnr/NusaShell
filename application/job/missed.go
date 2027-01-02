package job

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// catchUpSource names the event line above work the agent did unseen.
const catchUpSource = "catch-up"

// missedWork is what an agent's history holds beyond a thread: results for
// calls the thread saw cut, and the messages that follow its last one.
type missedWork struct {
	results  []entity.ToolCall
	messages []entity.Message
}

func (m missedWork) empty() bool { return len(m.results) == 0 && len(m.messages) == 0 }

// findMissed compares a thread whose last turn was cut with the agent's own
// history of the session. It only ever finds things to add. ok is false when
// the two cannot be lined up, and then nothing may be added: a wrong guess
// would repeat old work as new. marker is what a cut call's output ends with.
//
// The meeting point is the last call both sides know, by its id. Without one
// it is the last prompt, found by its text, because the agent's record of a
// prompt also holds what NusaShell put around it.
func findMissed(thread, history []entity.Message, marker string) (missed missedWork, ok bool) {
	prompt := lastPrompt(thread)
	if prompt < 0 {
		return missedWork{}, false
	}
	said, reply := stepsOf(thread[:prompt+1]), stepsOf(thread[prompt+1:])
	kept := stepsOf(history)
	steered := steeredTexts(thread[prompt+1:])

	at, rest := -1, reply
	for i := len(reply) - 1; i >= 0 && at < 0; i-- {
		if reply[i].kind == stepCall {
			if at = lastCall(kept, reply[i].call); at >= 0 {
				rest = reply[i+1:]
			}
		}
	}
	if at < 0 {
		var received bool
		if at, received = promptIn(kept, said, squash(thread[prompt].Content())); at < 0 {
			// The agent's record ends before this prompt: it never got it.
			return missedWork{}, !received
		}
	}

	known := map[string]bool{}
	for _, s := range reply {
		if s.kind == stepCall {
			known[s.call.ID()] = true
		}
	}
	older := map[string]bool{}
	for _, s := range said {
		if s.kind == stepCall {
			older[s.call.ID()] = true
		}
	}
	var after []step
	for _, s := range kept[at+1:] {
		switch {
		case s.kind == stepCall && known[s.call.ID()]:
		case s.kind == stepCall && older[s.call.ID()]:
			return missedWork{}, false
		case s.kind == stepUser && steered[squash(s.text)]:
		default:
			after = append(after, s)
		}
	}
	// What an earlier look added is the agent's own text, taken up somewhere
	// in the middle of it, and stands for what the thread said before.
	added := -1
	for i, m := range thread[prompt+1:] {
		if m.Event().Source == catchUpSource {
			added = i
		}
	}
	again := added >= 0 && slices.ContainsFunc(rest, func(s step) bool { return s.msg < added })
	if again {
		rest = slices.DeleteFunc(slices.Clone(rest), func(s step) bool { return s.msg < added })
	}
	after, ok = cutKnown(after, rest, again)
	if !ok {
		return missedWork{}, false
	}
	return missedWork{results: missedResults(reply, kept, marker), messages: assemble(history, after)}, true
}

type stepKind int

const (
	stepUser stepKind = iota
	stepText
	stepCall
	// stepOther is work that neither side can be matched by: reasoning, a
	// plan, a file.
	stepOther
)

// step is one thing that happened, in the order it did.
type step struct {
	kind      stepKind
	msg, part int // part is -1 for a message without parts
	text      string
	call      entity.ToolCall
}

func stepsOf(messages []entity.Message) []step {
	var out []step
	for i, m := range messages {
		if m.Role() == enum.RoleUser {
			out = append(out, step{kind: stepUser, msg: i, part: -1, text: m.Content()})
			continue
		}
		if m.Role() != enum.RoleAssistant {
			continue
		}
		calls := map[string]entity.ToolCall{}
		for _, c := range m.ToolCalls() {
			calls[c.ID()] = c
		}
		drawn := map[string]bool{}
		text := false
		for j, p := range m.Parts() {
			switch p.Kind {
			case entity.MessagePartText:
				text = true
				out = append(out, step{kind: stepText, msg: i, part: j, text: p.Text})
			case entity.MessagePartToolCall:
				if c, ok := calls[p.ToolCallID]; ok && !drawn[c.ID()] {
					drawn[c.ID()] = true
					out = append(out, step{kind: stepCall, msg: i, part: j, call: c})
				}
			default:
				out = append(out, step{kind: stepOther, msg: i, part: j})
			}
		}
		for _, c := range m.ToolCalls() {
			if !drawn[c.ID()] {
				out = append(out, step{kind: stepCall, msg: i, part: -1, call: c})
			}
		}
		if !text && m.Content() != "" {
			out = append(out, step{kind: stepText, msg: i, part: -1, text: m.Content()})
		}
	}
	return out
}

// lastPrompt is the index of the line the cut turn answered, -1 when there is
// none. A steered line was folded into the reply, and an earlier catch-up's
// own line was never sent.
func lastPrompt(messages []entity.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role() == enum.RoleUser && m.UserType().AnswersPrompt() && !m.Reminder() && !m.Steer() && m.Event().Source != catchUpSource {
			return i
		}
	}
	return -1
}

// steeredTexts are the lines the thread already holds as part of the reply.
func steeredTexts(messages []entity.Message) map[string]bool {
	out := map[string]bool{}
	for _, m := range messages {
		if m.Role() == enum.RoleUser {
			out[squash(m.Content())] = true
		}
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartSteer {
				out[squash(p.Text)] = true
			}
		}
	}
	return out
}

func lastCall(steps []step, call entity.ToolCall) int {
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].kind == stepCall && steps[i].call.ID() == call.ID() {
			return i
		}
	}
	return -1
}

// promptIn finds the agent's record of the thread's last prompt. Short words
// ("ok") turn up in older prompts too, so what stands before it must be what
// stands before it in the thread. received is false when the agent's record
// ends right where the thread stood before the prompt.
func promptIn(kept, said []step, prompt string) (at int, received bool) {
	before := func(s step) bool { return false }
	known := false
	for i := len(said) - 1; i >= 0 && !known; i-- {
		switch s := said[i]; {
		case s.kind == stepCall:
			known, before = true, func(k step) bool { return k.kind == stepCall && k.call.ID() == s.call.ID() }
		case s.kind == stepText && squash(s.text) != "":
			words := squash(s.text)
			known, before = true, func(k step) bool { return k.kind == stepText && strings.Contains(squash(k.text), words) }
		}
	}
	// A history's text may be split where the thread's is not.
	kept = slices.Clone(kept)
	for i := len(kept) - 1; i > 0; i-- {
		if kept[i].kind == stepText && kept[i-1].kind == stepText {
			kept[i-1].text += kept[i].text
			kept[i].text = ""
		}
	}
	worked := func(s step) bool { return s.kind == stepText || s.kind == stepCall }
	end := len(kept)
	for i := len(kept) - 1; i >= 0; i-- {
		if kept[i].kind != stepUser {
			continue
		}
		if slices.ContainsFunc(kept[i+1:end], before) {
			return -1, end != len(kept)
		}
		if prompt != "" && strings.Contains(squash(kept[i].text), prompt) {
			from := i
			for from > 0 && kept[from-1].kind != stepUser {
				from--
			}
			if slices.ContainsFunc(kept[from:i], before) || !slices.ContainsFunc(kept[:i], worked) {
				return i, true
			}
		}
		end = i
	}
	return -1, true
}

// cutKnown takes off the front of after what the thread's last steps already
// say. ok is false when the two say different things. Those steps begin where
// after does, or, when inside is set, anywhere in its first text.
func cutKnown(after, rest []step, inside bool) (left []step, ok bool) {
	var said strings.Builder
	calls, other := false, false
	for _, s := range rest {
		switch s.kind {
		case stepText:
			said.WriteString(squash(s.text))
		case stepCall:
			calls = true
		case stepOther:
			other = true
		}
	}
	// The text that follows the meeting point, up to the next call or line.
	end := 0
	var run strings.Builder
	for end < len(after) && (after[end].kind == stepText || after[end].kind == stepOther) {
		if after[end].kind == stepText {
			run.WriteString(squash(after[end].text))
		}
		end++
	}
	have, theirs := said.String(), run.String()
	if calls || len(theirs) < len(have) {
		// The thread holds more than the agent wrote down.
		return nil, end == len(after) && strings.HasPrefix(have, theirs)
	}
	skip := len(have)
	if inside {
		skip += max(0, strings.LastIndex(theirs, have))
		inside = strings.Contains(theirs, have)
	}
	if !inside && !strings.HasPrefix(theirs, have) {
		return nil, false
	}
	if skip == 0 {
		// Nothing was said yet; what else the thread shows is not repeated.
		for other && len(after) > 0 && after[0].kind == stepOther {
			after = after[1:]
		}
		return after, true
	}
	for i := range after[:end] {
		s := after[i]
		if s.kind != stepText {
			continue
		}
		n := len(squash(s.text))
		if skip > n {
			skip -= n
			continue
		}
		s.text = s.text[resumeAt(s.text, squashedOffset(s.text, skip)):]
		left = after[i+1:]
		if strings.TrimSpace(s.text) != "" {
			left = append([]step{s}, left...)
		}
		return left, true
	}
	return after[end:], true
}

// resumeAt is where a text cut at off is taken up again: at the start of its
// paragraph, so that a list, a table, or a code block still reads as one.
func resumeAt(text string, off int) int {
	if strings.TrimSpace(text[off:]) == "" {
		return len(text)
	}
	start, fence, pos := 0, false, 0
	for line := range strings.Lines(text) {
		if pos >= off {
			break
		}
		switch trimmed := strings.TrimSpace(line); {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = !fence
		case trimmed == "" && !fence && pos+len(line) <= off:
			start = pos + len(line)
		}
		pos += len(line)
	}
	return start
}

// squash drops all white space: agents lay the same words out differently in
// a stream and in a replay.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// squashedOffset is the place in s after the first n bytes of squash(s).
func squashedOffset(s string, n int) int {
	for i, r := range s {
		if n <= 0 {
			return i
		}
		if !unicode.IsSpace(r) {
			n -= utf8.RuneLen(r)
		}
	}
	return len(s)
}

// missedResults are the thread's cut calls with the results the agent kept.
func missedResults(reply, kept []step, marker string) []entity.ToolCall {
	var out []entity.ToolCall
	for _, s := range reply {
		if s.kind != stepCall || !s.call.Failed() || !strings.HasSuffix(s.call.Output(), marker) {
			continue
		}
		i := lastCall(kept, s.call)
		if i < 0 {
			continue
		}
		result := kept[i].call.Output()
		if result == "" || result == dservice.MissingToolResult {
			continue
		}
		// What the owner saw the call print stays, unless the result has it.
		seen := strings.TrimSpace(strings.TrimSuffix(s.call.Output(), marker))
		if seen != "" && !strings.Contains(squash(result), squash(seen)) {
			result = seen + "\n\n" + result
		}
		call := s.call
		call.SetFailed(kept[i].call.Failed())
		call.SetStoredOutput(result, "")
		out = append(out, call)
	}
	return out
}

// assemble makes messages of the steps that are left, each step in the message
// it came from.
func assemble(history []entity.Message, steps []step) []entity.Message {
	var out []entity.Message
	for len(steps) > 0 {
		n := 1
		for n < len(steps) && steps[n].msg == steps[0].msg {
			n++
		}
		own, src := steps[:n], history[steps[0].msg]
		steps = steps[n:]
		if own[0].kind == stepUser {
			out = append(out, src)
			continue
		}
		var text strings.Builder
		var parts []entity.MessagePart
		var calls []entity.ToolCall
		shown := false
		for _, s := range own {
			switch s.kind {
			case stepText:
				text.WriteString(s.text)
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartText, Text: s.text})
			case stepCall:
				calls = append(calls, s.call)
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: s.call.ID()})
			default:
				parts = append(parts, src.Parts()[s.part])
			}
			shown = shown || s.kind != stepOther || src.Parts()[s.part].Kind == entity.MessagePartMedia
		}
		if !shown {
			continue
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, text.String())
		if err != nil {
			continue
		}
		msg.SetParts(parts)
		for _, c := range calls {
			_ = msg.AddToolCall(c)
		}
		msg.SetFinishReason(src.FinishReason())
		out = append(out, msg)
	}
	return out
}

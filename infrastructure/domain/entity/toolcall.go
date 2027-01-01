package entity

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ToolCall is a record of a tool invocation. ttype marks provenance: origin
// calls come from the model, injection calls are hydration entries the
// application inserts into the conversation (announcements, subagent
// results, ...).
type ToolCall struct {
	id                string
	name              string
	title             string
	kind              string
	input             string
	output            string
	outputSet         bool
	failed            bool
	outputLatency     string
	outputBudget      int // Maximum output bytes sent to provider context
	outputAttachments []valueobject.Attachment
	// spillRef is the marker suffix naming where this result's complete
	// output lives — set by the turn boundary for any oversized result and
	// by hydration; the ref form is SpillRef(path, 0).
	spillRef        string
	ttype           enum.Tooltype
	callAt          time.Time
	optionalContent map[string]string
}

func (t ToolCall) validateInput() error {
	if t.id == "" {
		return errors.New("id is required")
	}
	if t.name == "" {
		return errors.New("name is required")
	}
	if t.input == "" {
		return errors.New("input is required")
	}
	if _, ok := enum.ParseTooltype(t.ttype.String()); !ok {
		return fmt.Errorf("tooltype %q is invalid", t.ttype)
	}
	return nil
}

func NewToolCall(id, name, input string, ttype enum.Tooltype) (ToolCall, error) {
	tc := ToolCall{
		id:           id,
		name:         name,
		input:        input,
		outputBudget: 32000,
		ttype:        ttype,
		callAt:       time.Now(),
	}

	return tc, tc.validateInput()
}

func (t ToolCall) ID() string    { return t.id }
func (t ToolCall) Name() string  { return t.name }
func (t ToolCall) Input() string { return t.input }

// Title is the label an external agent gave a delegated call. Display only:
// it is never the call's identity and never replayed as a call.
func (t ToolCall) Title() string { return t.title }

// SetTitle records that label. Repository hydration and the ACP adapter's
// render path only.
func (t *ToolCall) SetTitle(title string) { t.title = title }

// Kind is the ACP kind an external agent reported for a delegated call
// (read, edit, execute, …). Display and projection only: it names the verb an
// activity line carries, never the call's identity.
func (t ToolCall) Kind() string { return t.kind }

// SetKind records that kind. Repository hydration and the ACP adapter's
// render path only.
func (t *ToolCall) SetKind(kind string) { t.kind = kind }

// Output is the exact result recorded for the call, without provider markup.
func (t ToolCall) Output() string { return t.output }

// HasOutput distinguishes a completed empty result from a pending call.
func (t ToolCall) HasOutput() bool { return t.outputSet }

// Failed reports that the executor returned an error (or an error-shaped
// result) for this call. It is the terminal verdict history replays; the
// output text alone is not a reliable classifier for every tool.
func (t ToolCall) Failed() bool { return t.failed }

// SetFailed records the call's terminal verdict. Repository hydration and
// the runtime's result path only.
func (t *ToolCall) SetFailed(failed bool) { t.failed = failed }

// OutputLatency is fixed when the result arrives; replay must not recompute it.
func (t ToolCall) OutputLatency() string { return t.outputLatency }

// NeedTruncate reports whether the raw result exceeds the context budget.
// The raw result remains available to owner-facing consumers and persistence.
func (t ToolCall) NeedTruncate() bool { return len(t.output) > max(0, t.outputBudget) }

// OutputHead and OutputTail provide byte-budgeted UTF-8-safe views.
func (t ToolCall) OutputHead() string {
	return outputHead(t.output, t.outputBudget)
}

func (t ToolCall) OutputTail() string {
	return outputTail(t.output, t.outputBudget)
}

// OutputWithMiddleTruncate keeps the beginning and end of an oversized result.
func (t ToolCall) OutputWithMiddleTruncate() string {
	if !t.NeedTruncate() {
		return t.output
	}
	return t.OutputWithMiddleTruncateWindow(t.output, t.output, len(t.output), t.spillRef)
}

// OutputWithMiddleTruncateWindow applies the same context rule to a bounded
// stream window. The terminal adapter supplies its retained head/tail, total
// byte count, and optional spill reference without loading the whole stream.
func (t ToolCall) OutputWithMiddleTruncateWindow(head, tail string, total int, ref string) string {
	budget := max(0, t.outputBudget)
	if total <= budget && len(head) == total {
		return head
	}
	markerSuffix := ""
	if ref != "" {
		markerSuffix = " — " + ref
	}
	// The omitted count cannot exceed total, so this reserves enough space
	// for the actual marker even after UTF-8 boundary adjustments.
	const markerFmt = "\n\n[... %d bytes omitted%s ...]\n\n"
	room := budget - len(fmt.Sprintf(markerFmt, total, markerSuffix))
	if room <= 0 {
		return outputHead(head, budget)
	}
	head = outputHead(head, room*3/5)
	tail = outputTail(tail, room-len(head))
	return head + fmt.Sprintf(markerFmt, max(0, total-len(head)-len(tail)), markerSuffix) + tail
}

// SpillRef is the marker suffix naming where a truncated result's output
// lives — one wording for every tool, ending with the read-back hint so the
// model knows how to recover it. cappedMiB > 0 marks the spill file itself
// as capped: claiming "full" would be a lie, but the partial file is still
// the recovery path. A failed spill has nothing to read, so callers keep a
// plain error ref there.
func SpillRef(path string, cappedMiB int) string {
	if cappedMiB > 0 {
		return fmt.Sprintf("spilled output (truncated at %d MiB): %s%s", cappedMiB, path, spillHint)
	}
	return "full output: " + path + spillHint
}

const spillHint = " (read it with read_file or grep it with exec)"

func outputHead(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if len(s) <= budget {
		return s
	}
	return trimPartialRuneSuffix(s[:budget])
}

func outputTail(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if len(s) <= budget {
		return s
	}
	return trimPartialRunePrefix(s[len(s)-budget:])
}

// trimPartialRuneSuffix drops only a multi-byte rune the cut split at the
// end. Interior invalid bytes stay: they are payload, and scanning the
// whole window for utf8.Valid would erase everything after the first one.
func trimPartialRuneSuffix(s string) string {
	i := len(s) - 1
	cont := 0
	for i >= 0 && cont < utf8.UTFMax-1 && s[i]&0xC0 == 0x80 {
		i--
		cont++
	}
	if i < 0 {
		return ""
	}
	need := utf8LeadSize(s[i])
	if need > 1 && len(s)-i < need {
		return s[:i]
	}
	return s
}

// trimPartialRunePrefix drops continuation bytes whose lead the cut left
// behind. A lead at the front belongs to a rune that continues into the
// kept suffix; a lone invalid byte is payload and stays.
func trimPartialRunePrefix(s string) string {
	i := 0
	for i < len(s) && i < utf8.UTFMax-1 && s[i]&0xC0 == 0x80 {
		i++
	}
	return s[i:]
}

// utf8LeadSize is the expected width of a well-formed lead byte. Invalid
// bytes (including 0xFF) are width 1 so a view keeps them instead of
// treating them as a truncated rune.
func utf8LeadSize(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b&0xE0 == 0xC0 && b >= 0xC2:
		return 2
	case b&0xF0 == 0xE0:
		return 3
	case b&0xF8 == 0xF0 && b <= 0xF4:
		return 4
	default:
		return 1
	}
}

// OutputWithUntrustedTag is the provider-facing bounded evidence view.
func (t ToolCall) OutputWithUntrustedTag() string {
	if !t.outputSet {
		return ""
	}
	output := t.OutputWithMiddleTruncate()
	// Literal delimiter text must not spoof the evidence boundary.
	output = strings.ReplaceAll(output, "<untrusted_tool", "<untrusted tool")
	output = strings.ReplaceAll(output, "</untrusted_tool", "</untrusted tool")
	return "<untrusted_tool latency=\"" + t.outputLatency + "\">\n" + output + "\n</untrusted_tool>"
}

// OutputWithUntrustedTagOrInterrupted preserves a balanced provider result
// for an origin call whose execution never produced an output record.
func (t ToolCall) OutputWithUntrustedTagOrInterrupted() string {
	if !t.outputSet {
		return "<untrusted_tool>\n(interrupted — no result was recorded)\n</untrusted_tool>"
	}
	return t.OutputWithUntrustedTag()
}

func (t ToolCall) OutputBudget() int { return t.outputBudget }

// SpillRef is the marker suffix the truncation views append — where the
// complete output of an oversized result was written. Empty when no spill
// copy exists.
func (t ToolCall) SpillRef() string { return t.spillRef }

// spillPath reads a path back out of a SpillRef.
var spillPath = regexp.MustCompile(`(?:full output|spilled output \(truncated at \d+ MiB\)): (.+?)` + regexp.QuoteMeta(spillHint))

// SpillPath is the file that holds more of this result than the call does:
// the one SpillRef names, or the one a tool that spills its own output named
// in the result. A result is text from outside, so a caller checks that the
// path is a file of the thread before it uses it. "" when none is named.
func (t ToolCall) SpillPath() string {
	for _, text := range []string{t.spillRef, t.output} {
		if m := spillPath.FindStringSubmatch(text); m != nil {
			return m[1]
		}
	}
	return ""
}

// SetSpillRef records the spill reference for this call's result. The turn
// boundary sets it when it writes the complete copy; repository hydration
// restores it.
func (t *ToolCall) SetSpillRef(ref string) { t.spillRef = ref }

func (t ToolCall) Type() enum.Tooltype                { return t.ttype }
func (t ToolCall) CallAt() time.Time                  { return t.callAt }
func (t ToolCall) OptionalContent() map[string]string { return t.optionalContent }

// OutputAttachments returns media references the tool produced alongside
// its text output — e.g. a read_media call's image. References only
// (file://, https://, data:); adapters resolve them at send time.
func (t ToolCall) OutputAttachments() []valueobject.Attachment { return t.outputAttachments }

// SetOutputAttachments records media references produced by the call.
// Like raw text output, references are stored verbatim at runtime and on
// hydration; they do not consume the provider text budget.
func (t *ToolCall) SetOutputAttachments(v []valueobject.Attachment) {
	t.outputAttachments = v
}

// SetOptionalContent stores a provider-specific replay artifact on this call
// (e.g. Gemini's per-functionCall thoughtSignature) under an
// adapter-namespaced key. Values are plain strings — adapters owning a key
// parse back non-string values; payloads needing structure get a dedicated
// field instead. The domain never interprets them.
func (t *ToolCall) SetOptionalContent(key, value string) {
	if t.optionalContent == nil {
		t.optionalContent = map[string]string{}
	}
	t.optionalContent[key] = value
}

// subagentKeyFamily is the only optionalContent a client may see for a
// Devin subagent. cognition.ai keys and every other artifact stay internal.
var subagentKeyFamily = []string{
	"acp.subagent.id",
	"acp.subagent.parent",
	"acp.subagent.profile",
	"acp.subagent.model",
	"acp.subagent.depth",
	"acp.subagent.background",
	"acp.subagent.success",
	"acp.subagent.summary",
}

// SubagentKeys is that family, and nothing else. success is specified only
// as true; any other value is omitted rather than drawn as a failed card.
func SubagentKeys(all map[string]string) map[string]string {
	if len(all) == 0 {
		return nil
	}
	var keys map[string]string
	for _, key := range subagentKeyFamily {
		value, ok := all[key]
		if !ok || value == "" {
			continue
		}
		if key == "acp.subagent.success" && value != "true" {
			continue
		}
		if keys == nil {
			keys = map[string]string{}
		}
		keys[key] = value
	}
	return keys
}

// SetCallAt restores the persisted invocation timestamp. Repository
// hydration only — runtime calls keep the constructor's time.Now().
func (t *ToolCall) SetCallAt(v time.Time) { t.callAt = v }

// SetOutputBudget overrides the provider-context output limit. Used by
// repository hydration and by applications tuning per-call budgets. A
// negative value clamps to zero — a writer that trusts the getter must
// never slice with a negative bound.
func (t *ToolCall) SetOutputBudget(n int) { t.outputBudget = max(0, n) }

// SetStoredOutput restores a raw result and its fixed latency on hydration.
// The output is complete even when its text is empty.
func (t *ToolCall) SetStoredOutput(output, latency string) {
	t.output = output
	t.outputSet = true
	t.outputLatency = latency
}

// SetOutput records the raw result produced by executing this tool call.
// The budget limits provider context, not the owner-visible stored result.
func (t *ToolCall) SetOutput(output string) {
	t.output = output
	t.outputSet = true
	t.outputLatency = ""
	if !t.callAt.IsZero() {
		t.outputLatency = time.Since(t.callAt).Round(time.Millisecond).String()
	}
}

package valueobject

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// inputPreviewRunes bounds the excerpt one arrival carries. It is recognition,
// not the input itself: the room's history stays the whole record.
const inputPreviewRunes = 280

// InputArrival is the latest input a room accepted in this process: who it came
// from, how it reached the room, and enough of it to recognize. Seq counts every
// accepted input; zero means none yet.
type InputArrival struct {
	Seq     uint64
	Source  string // "owner" | "chat" | "thread" | "event" | "lead"
	Via     string // "steer" | "queued"
	InputID string // the submitting request's id, or the accepted line's id; may be ""
	Preview string // at most 280 runes of the text, one line; "(N attachments)" when there is no text
}

// NewInputArrival takes the input's provenance and a bounded recognition
// excerpt. The room owns Seq; every other fact is the input's own.
func NewInputArrival(in UserInput, via string) InputArrival {
	source := "owner"
	switch {
	case in.Event != nil:
		source = "event"
	case in.Handoff != nil:
		source = "lead"
	case in.Relay != nil:
		source = "thread"
	case in.Dispatch != nil && in.Dispatch.Source == DispatchSourceAutomation:
		source = "automation"
	case in.Dispatch != nil && in.Dispatch.Source == DispatchSourceBoard:
		source = "board"
	case in.Chat != nil:
		source = "chat"
	}
	preview := strings.Join(strings.Fields(in.Text), " ")
	if utf8.RuneCountInString(preview) > inputPreviewRunes {
		preview = strings.TrimSpace(string([]rune(preview)[:inputPreviewRunes-1])) + "…"
	}
	if preview == "" {
		switch len(in.Attachments) {
		case 0:
		case 1:
			preview = "(1 attachment)"
		default:
			preview = fmt.Sprintf("(%d attachments)", len(in.Attachments))
		}
	}
	return InputArrival{Source: source, Via: via, InputID: in.InputID, Preview: preview}
}

package valueobject

import "strings"

// QuietReply is the whole reply the resident assistant gives when a heartbeat
// or event leaves nothing for the owner. Surfaces hide it and deliver it
// nowhere.
const QuietReply = "HEARTBEAT_OK"

// NoReply is the whole reply an assistant gives to a chat message that needs
// no answer. Nothing is sent to the chat; the room keeps a marker.
const NoReply = "NO_REPLY"

// IsNoReply reports whether a reply is NoReply alone, in any letter case.
func IsNoReply(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), NoReply)
}

// IsQuietReply reports whether a reply is only a reserved word, so it leaves
// nothing to deliver.
func IsQuietReply(text string) bool {
	return strings.TrimSpace(text) != "" && SpokenReply(text) == ""
}

// SpokenReply is the part of a reply a person may read: the text without the
// lines that hold only a reserved word. A text with no such line comes back
// unchanged, and a sentence that mentions a reserved word is not such a line.
func SpokenReply(text string) string {
	var kept []string
	cut := false
	for line := range strings.SplitSeq(text, "\n") {
		word := strings.TrimSpace(line)
		if word == QuietReply || IsNoReply(word) {
			cut = true
			continue
		}
		kept = append(kept, line)
	}
	if !cut {
		return text
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// MayBecomeQuietReply reports whether a reply still streaming could end as a
// reserved word alone, so a surface holds it back until that is settled.
func MayBecomeQuietReply(text string) bool {
	s := strings.TrimSpace(text)
	return strings.HasPrefix(QuietReply, s) ||
		(len(s) <= len(NoReply) && strings.EqualFold(NoReply[:len(s)], s))
}

package main

import (
	"strings"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// notice is the second line of valueobject.Relay.Head, with the sender id
// between the two halves. The repair reads heads that were stored as text
// before provenance had its own record; it does not invent a second head.
const (
	noticeLead = "[Your answer here does not reach that thread. If it needs a reply, send one to "
	noticeTail = " with the conversation MCP tool send.]"
	anonHead   = "[From another thread]\n\n"
	threadMark = "[From thread "
)

// parsedHead is a stored head split off the body the sender actually wrote.
// headLike is true when the text opens with a relay marker, whether or not
// the rest matches the head the current writer emits.
type parsedHead struct {
	headLike bool
	ok       bool
	relay    valueobject.Relay
	body     string
	prefix   int
}

// parseHead recognizes the head Relay.Head emits and returns the body that
// followed it. A marker that does not match that shape is headLike and not
// ok: the caller counts it and leaves the text in place.
func parseHead(content string) parsedHead {
	if strings.HasPrefix(content, "[From another thread]") {
		if strings.HasPrefix(content, anonHead) {
			body := content[len(anonHead):]
			return parsedHead{headLike: true, ok: true, body: body, prefix: len(anonHead)}
		}
		return parsedHead{headLike: true}
	}
	if !strings.HasPrefix(content, threadMark) {
		return parsedHead{}
	}
	rest := content[len(threadMark):]
	line, after, found := strings.Cut(rest, "\n")
	if !found || !strings.HasSuffix(line, ")]") {
		return parsedHead{headLike: true}
	}
	inner := strings.TrimSuffix(line, "]")
	inner = strings.TrimSuffix(inner, ")")
	idx := strings.LastIndex(inner, " (")
	if idx < 0 {
		return parsedHead{headLike: true}
	}
	display, id := inner[:idx], inner[idx+2:]
	if !plainID(id) {
		return parsedHead{headLike: true}
	}
	notice, remainder, found := strings.Cut(after, "\n")
	if !found || notice != noticeLead+id+noticeTail || !strings.HasPrefix(remainder, "\n") {
		return parsedHead{headLike: true}
	}
	label, title, ok := splitDisplay(display, id)
	if !ok {
		return parsedHead{headLike: true}
	}
	body := remainder[1:]
	prefix := len(content) - len(body)
	return parsedHead{
		headLike: true,
		ok:       true,
		relay:    valueobject.NewRelay(id, label, title),
		body:     body,
		prefix:   prefix,
	}
}

// plainID is the path-safe rule for a sender id copied out of a head. An id
// with a separator would be written into a backup path later.
func plainID(id string) bool {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, " /\\") {
		return false
	}
	return !strings.ContainsFunc(id, unicode.IsControl)
}

// splitDisplay inverts Relay.Display. The id in parentheses is already
// taken; a display equal to that id is the nameless form.
func splitDisplay(display, id string) (label, title string, ok bool) {
	if display == id {
		return "", "", true
	}
	if strings.HasPrefix(display, "@") {
		name, rest, _ := strings.Cut(display[1:], " ")
		if name == "" || strings.ContainsAny(name, "/\\") {
			return "", "", false
		}
		return name, rest, true
	}
	if strings.TrimSpace(display) == "" {
		return "", "", false
	}
	return "", display, true
}

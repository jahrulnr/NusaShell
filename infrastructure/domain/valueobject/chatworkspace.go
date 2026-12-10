package valueobject

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// encodeChatSegment makes one chat identifier safe as a single path
// segment. The mapping is injective and its output never contains a path
// separator, a "~", or an "_" that is not part of an escape:
//
//   - a byte in [a-z0-9@.-] stays literal;
//   - every other byte — uppercase, "_", "~", "/", "\", "%", ":", space,
//     NUL, and every byte of a non-ASCII rune — becomes "_" followed by
//     two lowercase hex digits;
//   - a "." that is the FIRST or LAST byte of a segment is encoded too, so
//     "." and ".." can never name a directory of their own.
//
// Because "_" only ever starts an escape and "~" is always escaped, the
// thread separator is unambiguous: enc(chatID) + "~" + enc(thread) splits
// at its one literal "~".
func encodeChatSegment(segment string) string {
	const hex = "0123456789abcdef"
	var b strings.Builder
	b.Grow(len(segment))
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '@' || c == '-' {
			b.WriteByte(c)
			continue
		}
		if c == '.' && i > 0 && i < len(segment)-1 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('_')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}

// ChatWorkspaceDir is the folder a channel room for chat works in:
// <root>/<channel>/<chatID>[~<thread>], each segment encoded by
// encodeChatSegment so no id can escape root or collide with another.
func ChatWorkspaceDir(root string, chat ChatRef) (string, error) {
	if chat.Channel() == "" || chat.ChatID() == "" {
		return "", errors.New("a chat workspace needs a channel and a chat id")
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("chat workspace root %q is not an absolute path", root)
	}
	name := encodeChatSegment(chat.ChatID())
	if thread := chat.Thread(); thread != "" {
		name += "~" + encodeChatSegment(thread)
	}
	return filepath.Join(filepath.Clean(root), encodeChatSegment(chat.Channel()), name), nil
}

// IsChatWorkspace reports whether dir is a chat's own folder under root —
// exactly two levels: <root>/<channel>/<chat>. The answer is lexical: both
// sides are cleaned first and nothing is stat'ed. The channel level alone is
// not a chat's folder, so a room bound there is never covered by @room; and
// neither is anything deeper.
func IsChatWorkspace(root, dir string) bool {
	if root == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

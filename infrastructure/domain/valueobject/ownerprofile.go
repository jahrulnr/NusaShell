package valueobject

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// OwnerProfileMaxBytes bounds each profile file: both ride every thread's
// context, so a long one costs tokens on every fold.
const OwnerProfileMaxBytes = 8 << 10

// Profile file names, as the owner sees them.
const (
	OwnerUserFile = "user.md"
	OwnerSoulFile = "soul.md"
)

// OwnerProfile is what the owner wrote: about themselves (user.md) and about
// the assistant they want (soul.md). Both are free Markdown; empty means not
// written. Only the owner writes it — no assistant turn changes it.
type OwnerProfile struct {
	User string
	Soul string
	// Clipped names the files a load cut to OwnerProfileMaxBytes.
	Clipped []string
}

// NewOwnerProfileFile is the owner's edit of one file: its text trimmed, a
// name other than user.md or soul.md refused, and a text over the limit
// refused — so an edit never stores what every thread would read clipped.
func NewOwnerProfileFile(name, text string) (string, error) {
	if name != OwnerUserFile && name != OwnerSoulFile {
		return "", fmt.Errorf("%q is not a profile file; it is %s or %s", name, OwnerUserFile, OwnerSoulFile)
	}
	text = strings.TrimSpace(text)
	if len(text) > OwnerProfileMaxBytes {
		return "", fmt.Errorf("%s is %d bytes; it may hold at most %d", name, len(text), OwnerProfileMaxBytes)
	}
	return text, nil
}

// ClipOwnerProfile is the profile as every thread reads it, from the files as
// written: one edited by hand past the limit is cut at a character boundary
// and named in Clipped, so it still reaches the assistant rather than failing
// every turn. It is a reading only; the files keep all of their text.
func ClipOwnerProfile(user, soul string) OwnerProfile {
	p := OwnerProfile{}
	clip := func(name, text string) string {
		text = strings.TrimSpace(text)
		if len(text) <= OwnerProfileMaxBytes {
			return text
		}
		cut := OwnerProfileMaxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		p.Clipped = append(p.Clipped, name)
		return text[:cut]
	}
	p.User = clip(OwnerUserFile, user)
	p.Soul = clip(OwnerSoulFile, soul)
	return p
}

// Empty reports whether the owner wrote neither file.
func (p OwnerProfile) Empty() bool { return p.User == "" && p.Soul == "" }

// Record is the text every thread's assistant reads: the machine's time
// zone, then soul.md and user.md as written. Both delivery paths send this
// text, so a harness thread and an agent session read the same thing.
func (p OwnerProfile) Record(timezone string) string {
	var b strings.Builder
	if timezone != "" {
		b.WriteString("Owner's time zone: " + timezone + "\n")
	}
	if p.Empty() {
		b.WriteString("The owner has not written soul.md or user.md yet.")
		return strings.TrimSpace(b.String())
	}
	for _, f := range []struct{ name, text, empty string }{
		{OwnerSoulFile, p.Soul, "(not written)"},
		{OwnerUserFile, p.User, "(not written)"},
	} {
		text := f.text
		if text == "" {
			text = f.empty
		}
		fmt.Fprintf(&b, "\n=== %s ===\n%s\n", f.name, text)
	}
	if len(p.Clipped) > 0 {
		fmt.Fprintf(&b, "\n(%s cut at %d bytes; the rest is not shown.)\n", strings.Join(p.Clipped, " and "), OwnerProfileMaxBytes)
	}
	return strings.TrimSpace(b.String())
}

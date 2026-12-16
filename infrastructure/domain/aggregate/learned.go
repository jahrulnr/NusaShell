package aggregate

import (
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// LearnedProfileMaxPerKind caps each kind separately: 12 about plus
	// 12 style lines.
	LearnedProfileMaxPerKind = 12
	// LearnedOpsMax bounds the ops one nightly pass applies.
	LearnedOpsMax = 12
)

var (
	// ErrLearnedFull refuses an add past the kind's cap.
	ErrLearnedFull = errors.New("the learned profile holds the most lines of this kind")
	// ErrLearnedDuplicate refuses a line whose normalized text is already
	// kept in the same kind.
	ErrLearnedDuplicate = errors.New("the learned profile already holds this line")
	// ErrLearnedNotFound marks an update or drop naming no stored line.
	ErrLearnedNotFound = errors.New("no such learned line")
)

// LearnedProfile is what the nightly memory pass has learned about the
// owner: about lines every thread receives, style lines only rooms whose
// persona opts in. Lines never decay; they stay until the owner deletes
// one or a pass updates or drops it.
type LearnedProfile struct {
	lines []valueobject.LearnedLine
}

// NewLearnedProfile is an owner nothing has been learned about yet.
func NewLearnedProfile() *LearnedProfile { return &LearnedProfile{} }

// Lines answers the stored set in storage order.
func (p *LearnedProfile) Lines() []valueobject.LearnedLine {
	return append([]valueobject.LearnedLine(nil), p.lines...)
}

// Hydrate appends a stored line; repository load only.
func (p *LearnedProfile) Hydrate(l valueobject.LearnedLine) { p.lines = append(p.lines, l) }

// Add keeps a new line of the given kind. The kind's cap and the
// within-kind dedupe on normalized text (trimmed, spaces collapsed,
// lowercased) are enforced before anything changes.
func (p *LearnedProfile) Add(kind enum.LearnedKind, text, evidence, evidenceMessageID string, now time.Time) error {
	line, err := valueobject.NewLearnedLine("", kind, text, evidence, evidenceMessageID, now)
	if err != nil {
		return err
	}
	if p.count(kind) >= LearnedProfileMaxPerKind {
		return ErrLearnedFull
	}
	if p.duplicate(line) {
		return ErrLearnedDuplicate
	}
	p.lines = append(p.lines, line)
	return nil
}

// Update replaces a kept line's text and evidence; the kind and id stay.
// It answers ErrLearnedNotFound for an unknown id.
func (p *LearnedProfile) Update(id, text, evidence, evidenceMessageID string, now time.Time) error {
	for i, l := range p.lines {
		if l.ID() != id {
			continue
		}
		updated, err := l.Updated(text, evidence, evidenceMessageID, now)
		if err != nil {
			return err
		}
		for j, other := range p.lines {
			if j != i && other.Kind() == l.Kind() && normalizeLearnedText(other.Text()) == normalizeLearnedText(updated.Text()) {
				return ErrLearnedDuplicate
			}
		}
		p.lines[i] = updated
		return nil
	}
	return ErrLearnedNotFound
}

// Drop removes one line and reports whether it existed.
func (p *LearnedProfile) Drop(id string) bool {
	for i, l := range p.lines {
		if l.ID() == id {
			p.lines = append(p.lines[:i], p.lines[i+1:]...)
			return true
		}
	}
	return false
}

func (p *LearnedProfile) count(kind enum.LearnedKind) int {
	n := 0
	for _, l := range p.lines {
		if l.Kind() == kind {
			n++
		}
	}
	return n
}

func (p *LearnedProfile) duplicate(line valueobject.LearnedLine) bool {
	for _, l := range p.lines {
		if l.Kind() == line.Kind() && normalizeLearnedText(l.Text()) == normalizeLearnedText(line.Text()) {
			return true
		}
	}
	return false
}

// normalizeLearnedText is the dedupe key: trimmed, inner whitespace
// collapsed, lowercased.
func normalizeLearnedText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// The delivery blocks both room paths render: the about block follows the
// owner record in every unconfined thread; the style block rides only a
// persona that opted in. Their wording is the contract — the precedence
// line is what keeps learned notes below the owner's own files.
const (
	learnedAboutHeader = "## Learned about the owner"
	learnedAboutNote   = "Taken from the owner's own messages. The owner's user.md and soul.md above win where they say something different. Check a note before you rely on it."
	learnedStyleHeader = "## Learned style"
	learnedStyleNote   = "How the owner likes to be answered, taken from the owner's own messages. This persona's own instructions win where they speak to the same thing."
)

// LearnedAboutBlock renders the about lines for delivery, or "" when the
// owner has none.
func LearnedAboutBlock(lines []valueobject.LearnedLine) string {
	return learnedBlock(lines, enum.LearnedKindAbout, learnedAboutHeader, learnedAboutNote)
}

// LearnedStyleBlock renders the style lines for delivery, or "" when the
// owner has none.
func LearnedStyleBlock(lines []valueobject.LearnedLine) string {
	return learnedBlock(lines, enum.LearnedKindStyle, learnedStyleHeader, learnedStyleNote)
}

func learnedBlock(lines []valueobject.LearnedLine, kind enum.LearnedKind, header, note string) string {
	var b strings.Builder
	wrote := false
	for _, l := range lines {
		if l.Kind() != kind {
			continue
		}
		if !wrote {
			b.WriteString(header + "\n" + note + "\n")
			wrote = true
		}
		b.WriteString("- " + l.Text() + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

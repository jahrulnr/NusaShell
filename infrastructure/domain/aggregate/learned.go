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
	// ErrLearnedMergeKind refuses a merge whose two lines are of different
	// kinds — a merge rewrites one line, it never moves text across kinds.
	ErrLearnedMergeKind = errors.New("the learned lines are of different kinds")
	// ErrLearnedMergeSame refuses a merge that names one line twice.
	ErrLearnedMergeSame = errors.New("a merge needs two different learned lines")
	// ErrLearnedOpUnknown refuses an op the profile has no rule for.
	ErrLearnedOpUnknown = errors.New("unknown learned op")
	// ErrLearnedPutBack answers a drop whose line stayed: the add it made
	// room for was refused.
	ErrLearnedPutBack = errors.New("the learned line was put back: the add it made room for was refused")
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

// Used answers how many lines of the kind the profile holds — the usage
// figure the learn step reports.
func (p *LearnedProfile) Used(kind enum.LearnedKind) int { return p.count(kind) }

// LearnedOp is one operation the learn step asks the profile to apply.
// Refused carries the caller's own refusal — evidence that is not the
// owner's words, a credential in the text: such an op is never applied,
// but a refused add still counts for the put-back rule.
type LearnedOp struct {
	Op                enum.LearnedOpKind
	Kind              enum.LearnedKind
	ID                string
	From              string
	Text              string
	Evidence          string
	EvidenceMessageID string
	Refused           error
}

// Apply works the ops in phases — drops, merges, updates, adds — and
// answers one result per op in input order, nil for an applied op. A drop
// may have been meant to make room: for each kind already at its cap when
// Apply began, every refused add of that kind puts one line dropped from
// it back, first dropped first, while there is room and the line is no
// duplicate. The put-back drop answers ErrLearnedPutBack.
func (p *LearnedProfile) Apply(ops []LearnedOp, now time.Time) []error {
	full := map[enum.LearnedKind]bool{
		enum.LearnedKindAbout: p.count(enum.LearnedKindAbout) >= LearnedProfileMaxPerKind,
		enum.LearnedKindStyle: p.count(enum.LearnedKindStyle) >= LearnedProfileMaxPerKind,
	}
	results := make([]error, len(ops))
	for i, op := range ops {
		if op.Refused != nil {
			results[i] = op.Refused
		} else if _, ok := enum.ParseLearnedOpKind(op.Op.String()); !ok {
			results[i] = ErrLearnedOpUnknown
		}
	}
	phase := func(kind enum.LearnedOpKind, apply func(i int, op LearnedOp) error) {
		for i, op := range ops {
			if op.Op == kind && results[i] == nil {
				results[i] = apply(i, op)
			}
		}
	}
	dropped := map[int]valueobject.LearnedLine{} // op index → the line it removed
	phase(enum.LearnedOpDrop, func(i int, op LearnedOp) error {
		line, ok := p.take(op.ID)
		if !ok {
			return ErrLearnedNotFound
		}
		dropped[i] = line
		return nil
	})
	phase(enum.LearnedOpMerge, func(_ int, op LearnedOp) error {
		return p.Merge(op.ID, op.From, op.Text, now)
	})
	phase(enum.LearnedOpUpdate, func(_ int, op LearnedOp) error {
		return p.Update(op.ID, op.Text, op.Evidence, op.EvidenceMessageID, now)
	})
	phase(enum.LearnedOpAdd, func(_ int, op LearnedOp) error {
		return p.Add(op.Kind, op.Text, op.Evidence, op.EvidenceMessageID, now)
	})
	owed := map[enum.LearnedKind]int{}
	for i, op := range ops {
		if op.Op == enum.LearnedOpAdd && results[i] != nil && full[op.Kind] {
			owed[op.Kind]++
		}
	}
	for i := range ops {
		line, ok := dropped[i]
		if !ok || owed[line.Kind()] == 0 || p.count(line.Kind()) >= LearnedProfileMaxPerKind || p.duplicate(line) {
			continue
		}
		p.lines = append(p.lines, line)
		owed[line.Kind()]--
		results[i] = ErrLearnedPutBack
	}
	return results
}

// take removes the named line and answers it — Apply's drop phase.
func (p *LearnedProfile) take(id string) (valueobject.LearnedLine, bool) {
	for i, l := range p.lines {
		if l.ID() == id {
			p.lines = append(p.lines[:i], p.lines[i+1:]...)
			return l, true
		}
	}
	return valueobject.LearnedLine{}, false
}

// Merge rewrites the id line's text with the from line's content folded
// in, then removes the from line: id keeps its evidence, evidence message
// id, and createdAt; only the text and updatedAt move. Both lines must
// exist, differ, and share a kind; the new text obeys the line rules and
// duplicates nothing but the two lines themselves. Any refusal changes
// nothing.
func (p *LearnedProfile) Merge(id, from, text string, now time.Time) error {
	if id == from {
		return ErrLearnedMergeSame
	}
	var keep, drop *valueobject.LearnedLine
	for i := range p.lines {
		switch p.lines[i].ID() {
		case id:
			keep = &p.lines[i]
		case from:
			drop = &p.lines[i]
		}
	}
	if keep == nil || drop == nil {
		return ErrLearnedNotFound
	}
	if keep.Kind() != drop.Kind() {
		return ErrLearnedMergeKind
	}
	merged, err := keep.Updated(text, keep.Evidence(), keep.EvidenceMessageID(), now)
	if err != nil {
		return err
	}
	for _, other := range p.lines {
		if other.ID() != id && other.ID() != from && other.Kind() == keep.Kind() &&
			normalizeLearnedText(other.Text()) == normalizeLearnedText(merged.Text()) {
			return ErrLearnedDuplicate
		}
	}
	for i := range p.lines {
		if p.lines[i].ID() == id {
			p.lines[i] = merged
		}
	}
	p.take(from)
	return nil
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

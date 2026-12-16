package valueobject

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// LearnedLineTextMax bounds one learned line: the whole learned block
// stays small enough to ride every opted-in turn.
const LearnedLineTextMax = 200

// LearnedLine is one thing the nightly memory pass learned about the
// owner, with the owner words it was drawn from. about lines describe
// the owner; style lines describe how the assistant should talk with
// them.
type LearnedLine struct {
	id                string
	kind              enum.LearnedKind
	text              string
	evidence          string
	evidenceMessageID string
	createdAt         time.Time
	updatedAt         time.Time
}

// NewLearnedLine builds a learned line. An empty id mints one. The text
// is trimmed and must be 1–LearnedLineTextMax runes; the kind must be a
// known LearnedKind.
func NewLearnedLine(id string, kind enum.LearnedKind, text, evidence, evidenceMessageID string, now time.Time) (LearnedLine, error) {
	vo, err := NewID("ll", id)
	if err != nil {
		return LearnedLine{}, err
	}
	if _, ok := enum.ParseLearnedKind(kind.String()); !ok {
		return LearnedLine{}, errors.New("unknown learned kind " + kind.String())
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return LearnedLine{}, errors.New("a learned line needs text")
	}
	if utf8.RuneCountInString(text) > LearnedLineTextMax {
		return LearnedLine{}, errors.New("a learned line is at most 200 characters")
	}
	return LearnedLine{
		id:                vo.String(),
		kind:              kind,
		text:              text,
		evidence:          strings.TrimSpace(evidence),
		evidenceMessageID: evidenceMessageID,
		createdAt:         now,
		updatedAt:         now,
	}, nil
}

// Updated answers the line with new text and evidence at now; id, kind,
// and createdAt carry over.
func (l LearnedLine) Updated(text, evidence, evidenceMessageID string, now time.Time) (LearnedLine, error) {
	updated, err := NewLearnedLine(l.id, l.kind, text, evidence, evidenceMessageID, now)
	if err != nil {
		return LearnedLine{}, err
	}
	updated.createdAt = l.createdAt
	return updated, nil
}

func (l LearnedLine) ID() string                { return l.id }
func (l LearnedLine) Kind() enum.LearnedKind    { return l.kind }
func (l LearnedLine) Text() string              { return l.text }
func (l LearnedLine) Evidence() string          { return l.evidence }
func (l LearnedLine) EvidenceMessageID() string { return l.evidenceMessageID }
func (l LearnedLine) CreatedAt() time.Time      { return l.createdAt }
func (l LearnedLine) UpdatedAt() time.Time      { return l.updatedAt }

package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ShortTopicLabelMax and ShortTopicSummaryMax bound the two texts a topic
// carries into the index every thread reads.
const (
	ShortTopicLabelMax   = 60
	ShortTopicSummaryMax = 200
)

// ShortTopic is one subject the owner has been working on, weighted by use.
type ShortTopic struct {
	id        string
	label     string // a noun phrase, at most 60 runes
	summary   string // one line, at most 200 runes
	weight    float64
	daysSeen  int
	lastSeen  string // local date YYYY-MM-DD, "" = never seen in a pass
	createdAt time.Time
	updatedAt time.Time
}

// NewShortTopic builds a topic the pass just learned: weight 1, seen on
// seenOn (the pass's local date), created and updated now. The repository
// hydrates a stored row through the same constructor and the setters
// below, which overwrite the starting weight and count.
func NewShortTopic(id, label, summary string, seenOn string, now time.Time) (*ShortTopic, error) {
	vo, err := valueobject.NewID("stt", id)
	if err != nil {
		return nil, err
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, errors.New("a short-memory topic needs a label")
	}
	if utf8.RuneCountInString(label) > ShortTopicLabelMax {
		return nil, fmt.Errorf("a short-memory topic's label is at most %d characters", ShortTopicLabelMax)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil, errors.New("a short-memory topic needs a summary")
	}
	if utf8.RuneCountInString(summary) > ShortTopicSummaryMax {
		return nil, fmt.Errorf("a short-memory topic's summary is at most %d characters", ShortTopicSummaryMax)
	}
	return &ShortTopic{id: vo.String(), label: label, summary: summary, weight: 1, daysSeen: 1, lastSeen: seenOn, createdAt: now, updatedAt: now}, nil
}

func (t *ShortTopic) ID() string           { return t.id }
func (t *ShortTopic) Label() string        { return t.label }
func (t *ShortTopic) Summary() string      { return t.summary }
func (t *ShortTopic) Weight() float64      { return t.weight }
func (t *ShortTopic) DaysSeen() int        { return t.daysSeen }
func (t *ShortTopic) LastSeen() string     { return t.lastSeen }
func (t *ShortTopic) CreatedAt() time.Time { return t.createdAt }
func (t *ShortTopic) UpdatedAt() time.Time { return t.updatedAt }

// SetWeight restores the persisted weight. Repository hydration only.
func (t *ShortTopic) SetWeight(w float64) { t.weight = w }

// SetDaysSeen restores the persisted seen-day count. Repository hydration only.
func (t *ShortTopic) SetDaysSeen(n int) { t.daysSeen = n }

// SetLastSeen restores the persisted last-seen date. Repository hydration only.
func (t *ShortTopic) SetLastSeen(d string) { t.lastSeen = d }

// SetTimes restores the persisted creation and update stamps. Repository
// hydration only.
func (t *ShortTopic) SetTimes(created, updated time.Time) {
	t.createdAt, t.updatedAt = created, updated
}

package aggregate

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// The short memory's bounds and decay: a topic's weight halves every
// ShortMemoryHalfLifeDays without a sighting, fades under
// ShortMemoryPruneBelow, and the set never grows past
// ShortMemoryMaxTopics. The index shows the top ShortMemoryIndexTop.
const (
	ShortMemoryHalfLifeDays = 7.0                // weight halves per elapsed day / 7
	ShortMemoryElapsedMax   = 14                 // whole days of decay in one pass, at most
	ShortMemoryPruneBelow   = 0.25               // a topic under this weight is removed
	ShortMemoryMaxTopics    = 50                 // stored topics; past this, the lowest weight goes
	ShortMemoryIndexTop     = 8                  // topics the index shows
	ShortMemoryWindowMax    = 7 * 24 * time.Hour // owner lines read per pass, looking back at most this far
	ShortMemoryFirstWindow  = 24 * time.Hour     // the first pass ever looks back this far
	ShortMemoryOpsMax       = 12                 // ops a pass accepts
)

// ShortTopicAdd is one new topic a pass proposes: the label and the one
// line it summarizes. The id is minted when the topic is created.
type ShortTopicAdd struct {
	Label   string
	Summary string
}

// ShortMemory is the owner's short memory: the topics they have been
// working on lately. One per owner. Its rules are here, not in the use
// case.
type ShortMemory struct {
	topics []*entity.ShortTopic
}

// NewShortMemory is an owner with no topics yet.
func NewShortMemory() *ShortMemory { return &ShortMemory{} }

// Topics answers the stored set in storage order.
func (s *ShortMemory) Topics() []*entity.ShortTopic {
	return slices.Clone(s.topics)
}

// Top answers the topics the index shows: by weight desc, then last seen
// desc, then label asc.
func (s *ShortMemory) Top(n int) []*entity.ShortTopic {
	out := s.Topics()
	slices.SortStableFunc(out, func(x, y *entity.ShortTopic) int {
		return cmp.Or(
			cmp.Compare(y.Weight(), x.Weight()),
			cmp.Compare(y.LastSeen(), x.LastSeen()),
			cmp.Compare(x.Label(), y.Label()),
		)
	})
	if n < 0 {
		n = 0
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Forget removes one topic and reports whether it existed.
func (s *ShortMemory) Forget(id string) bool {
	for i, t := range s.topics {
		if t.ID() == id {
			s.topics = slices.Delete(s.topics, i, i+1)
			return true
		}
	}
	return false
}

// Hydrate appends a stored topic; repository load only.
func (s *ShortMemory) Hydrate(t *entity.ShortTopic) { s.topics = append(s.topics, t) }

// Maintain applies one nightly pass. Order is exact: every weight decays
// by the elapsed days (capped), each seen id bumps its topic once, each
// add either bumps the topic of the same label or creates one, topics
// under the prune weight go, and the set is capped at the maximum. An add
// that fails validation fails the whole call before anything changes.
// today is the local date of now, YYYY-MM-DD.
func (s *ShortMemory) Maintain(now time.Time, elapsedDays int, seen []string, adds []ShortTopicAdd) error {
	today := now.Local().Format("2006-01-02")
	// Validate every add before the pass touches anything: a bad add
	// fails the call with the set unchanged.
	fresh := make([]*entity.ShortTopic, len(adds))
	for i, add := range adds {
		t, err := entity.NewShortTopic("", add.Label, add.Summary, today, now)
		if err != nil {
			return err
		}
		fresh[i] = t
	}
	// 1. Decay: the weight halves every ShortMemoryHalfLifeDays, counting
	// at most ShortMemoryElapsedMax days.
	factor := math.Pow(0.5, float64(min(max(elapsedDays, 0), ShortMemoryElapsedMax))/ShortMemoryHalfLifeDays)
	for _, t := range s.topics {
		t.SetWeight(t.Weight() * factor)
	}
	bump := func(t *entity.ShortTopic) {
		t.SetWeight(t.Weight() + 1)
		t.SetDaysSeen(t.DaysSeen() + 1)
		t.SetLastSeen(today)
		t.SetTimes(t.CreatedAt(), now)
	}
	// 2. Seen ids bump their topic once per pass, even when listed twice.
	done := map[string]bool{}
	for _, id := range seen {
		if done[id] {
			continue
		}
		done[id] = true
		for _, t := range s.topics {
			if t.ID() == id {
				bump(t)
				break
			}
		}
	}
	// 3. Adds in order: an add naming a live label bumps that topic
	// instead of duplicating it; anything else becomes a new topic.
	for i, add := range adds {
		label := strings.ToLower(strings.TrimSpace(add.Label))
		matched := false
		for _, t := range s.topics {
			if strings.ToLower(strings.TrimSpace(t.Label())) == label {
				bump(t)
				matched = true
				break
			}
		}
		if !matched {
			s.topics = append(s.topics, fresh[i])
		}
	}
	// 4. Prune what faded under the floor.
	s.topics = slices.DeleteFunc(s.topics, func(t *entity.ShortTopic) bool {
		return t.Weight() < ShortMemoryPruneBelow
	})
	// 5. Cap the set: past the maximum the lowest weights go first, ties
	// broken by oldest last seen, then label.
	if len(s.topics) > ShortMemoryMaxTopics {
		slices.SortStableFunc(s.topics, func(x, y *entity.ShortTopic) int {
			return cmp.Or(
				cmp.Compare(x.Weight(), y.Weight()),
				cmp.Compare(x.LastSeen(), y.LastSeen()),
				cmp.Compare(x.Label(), y.Label()),
			)
		})
		s.topics = s.topics[len(s.topics)-ShortMemoryMaxTopics:]
	}
	return nil
}

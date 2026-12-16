package aggregate

import (
	"math"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

var shortNow = time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)

func shortTopic(t *testing.T, label string) *entity.ShortTopic {
	t.Helper()
	topic, err := entity.NewShortTopic("", label, "does "+label, "2026-03-01", shortNow)
	if err != nil {
		t.Fatal(err)
	}
	return topic
}

func shortMemoryOf(t *testing.T, topics ...*entity.ShortTopic) *ShortMemory {
	t.Helper()
	s := NewShortMemory()
	for _, topic := range topics {
		s.Hydrate(topic)
	}
	return s
}

func TestShortMemoryDecay(t *testing.T) {
	for _, tc := range []struct {
		elapsed int
		want    float64
	}{
		{0, 1}, {7, 0.5}, {14, 0.25}, {30, 0.25}, // 30 caps at 14 days of decay
	} {
		topic := shortTopic(t, "deploys")
		s := shortMemoryOf(t, topic)
		if err := s.Maintain(shortNow, tc.elapsed, nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := topic.Weight(); math.Abs(got-tc.want) > 1e-9 {
			t.Fatalf("elapsed %d: weight %v, want %v", tc.elapsed, got, tc.want)
		}
	}
}

func TestShortMemorySeenBumpsOnce(t *testing.T) {
	topic := shortTopic(t, "deploys")
	s := shortMemoryOf(t, topic)
	if err := s.Maintain(shortNow, 0, []string{topic.ID(), topic.ID()}, nil); err != nil {
		t.Fatal(err)
	}
	if topic.Weight() != 2 || topic.DaysSeen() != 2 || topic.LastSeen() != "2026-03-10" {
		t.Fatalf("seen twice counted twice: weight %v days %d lastSeen %q",
			topic.Weight(), topic.DaysSeen(), topic.LastSeen())
	}
	if !topic.UpdatedAt().Equal(shortNow) {
		t.Fatal("updatedAt not stamped")
	}
}

func TestShortMemoryUnknownSeenIgnored(t *testing.T) {
	topic := shortTopic(t, "deploys")
	s := shortMemoryOf(t, topic)
	if err := s.Maintain(shortNow, 0, []string{"stt_missing"}, nil); err != nil {
		t.Fatalf("an unknown id errored: %v", err)
	}
	if topic.Weight() != 1 || topic.DaysSeen() != 1 {
		t.Fatal("an unknown id changed the topic")
	}
}

func TestShortMemoryAddExistingLabelIsSeen(t *testing.T) {
	topic := shortTopic(t, "Friday deploys")
	s := shortMemoryOf(t, topic)
	if err := s.Maintain(shortNow, 0, nil, []ShortTopicAdd{{Label: "  friday DEPLOYS ", Summary: "other words"}}); err != nil {
		t.Fatal(err)
	}
	if len(s.Topics()) != 1 {
		t.Fatalf("the add duplicated the topic: %d topics", len(s.Topics()))
	}
	if topic.Weight() != 2 || topic.Summary() != "does Friday deploys" {
		t.Fatalf("the existing topic was not bumped in place: weight %v summary %q",
			topic.Weight(), topic.Summary())
	}
}

func TestShortMemoryBadAddChangesNothing(t *testing.T) {
	kept := shortTopic(t, "deploys")
	s := shortMemoryOf(t, kept)
	err := s.Maintain(shortNow, 7, []string{kept.ID()}, []ShortTopicAdd{{Label: "", Summary: "x"}})
	if err == nil {
		t.Fatal("an invalid add was accepted")
	}
	if kept.Weight() != 1 || kept.DaysSeen() != 1 || len(s.Topics()) != 1 {
		t.Fatalf("the failed pass changed the set: weight %v days %d topics %d",
			kept.Weight(), kept.DaysSeen(), len(s.Topics()))
	}
}

func TestShortMemoryPrune(t *testing.T) {
	fading := shortTopic(t, "old")
	fading.SetWeight(0.3)
	steady := shortTopic(t, "steady")
	steady.SetWeight(1)
	s := shortMemoryOf(t, fading, steady)
	if err := s.Maintain(shortNow, 7, nil, nil); err != nil {
		t.Fatal(err)
	}
	// 0.3 halves to 0.15 and goes; 1.0 halves to 0.5 and stays.
	if len(s.Topics()) != 1 || s.Topics()[0].ID() != steady.ID() {
		t.Fatalf("prune kept the wrong topics: %+v", s.Topics())
	}
}

func TestShortMemoryCap(t *testing.T) {
	s := NewShortMemory()
	for i := 0; i < ShortMemoryMaxTopics+5; i++ {
		topic := shortTopic(t, "topic")
		topic.SetWeight(float64(ShortMemoryMaxTopics + 5 - i)) // descending weights
		s.Hydrate(topic)
	}
	if err := s.Maintain(shortNow, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(s.Topics()) != ShortMemoryMaxTopics {
		t.Fatalf("%d topics remain, want %d", len(s.Topics()), ShortMemoryMaxTopics)
	}
	// The five lowest weights are gone.
	for _, topic := range s.Topics() {
		if topic.Weight() <= 5 {
			t.Fatalf("a low-weight topic survived the cap: %v", topic.Weight())
		}
	}
}

func TestShortMemoryTopOrder(t *testing.T) {
	heavy := shortTopic(t, "aaa")
	heavy.SetWeight(3)
	heavy.SetLastSeen("2026-03-09")
	mid := shortTopic(t, "bbb")
	mid.SetWeight(2)
	mid.SetLastSeen("2026-03-08")
	// Two topics tied on weight: the more recently seen wins, then label.
	tieRecent := shortTopic(t, "yyy")
	tieRecent.SetWeight(2)
	tieRecent.SetLastSeen("2026-03-09")
	tieOld := shortTopic(t, "xxx")
	tieOld.SetWeight(2)
	tieOld.SetLastSeen("2026-03-01")
	s := shortMemoryOf(t, heavy, mid, tieRecent, tieOld)
	got := s.Top(ShortMemoryIndexTop)
	want := []string{heavy.ID(), tieRecent.ID(), mid.ID(), tieOld.ID()}
	if len(got) != len(want) {
		t.Fatalf("top %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID() != id {
			t.Fatalf("top[%d] = %s, want %s", i, got[i].ID(), id)
		}
	}
	// Label breaks a full tie.
	a := shortTopic(t, "aaa-label")
	b := shortTopic(t, "bbb-label")
	a.SetWeight(1)
	b.SetWeight(1)
	a.SetLastSeen("2026-03-05")
	b.SetLastSeen("2026-03-05")
	s2 := shortMemoryOf(t, b, a)
	if s2.Top(1)[0].ID() != a.ID() {
		t.Fatal("label did not break the tie")
	}
}

func TestShortMemoryForget(t *testing.T) {
	topic := shortTopic(t, "deploys")
	s := shortMemoryOf(t, topic)
	if !s.Forget(topic.ID()) {
		t.Fatal("forget reported the topic missing")
	}
	if s.Forget(topic.ID()) {
		t.Fatal("forget reported a gone topic present")
	}
	if len(s.Topics()) != 0 {
		t.Fatal("the topic stayed")
	}
}

func TestShortMemoryTopicsCopy(t *testing.T) {
	topic := shortTopic(t, "deploys")
	s := shortMemoryOf(t, topic)
	out := s.Topics()
	out[0] = shortTopic(t, "other")
	if s.Topics()[0].ID() != topic.ID() {
		t.Fatal("Topics shares its slice with the caller")
	}
}

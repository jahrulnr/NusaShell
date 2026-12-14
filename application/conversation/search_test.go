package appconversation

import (
	"reflect"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func TestThreadWordsNormalizes(t *testing.T) {
	got := ThreadWords("  Growth   THREAD 04999 ")
	want := []string{"growth", "thread", "04999"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ThreadWords = %v, want %v", got, want)
	}
}

func TestThreadWordsEmptyIsNoFilter(t *testing.T) {
	for _, q := range []string{"", "   "} {
		if got := ThreadWords(q); got != nil {
			t.Fatalf("ThreadWords(%q) = %v, want nil", q, got)
		}
	}
}

func TestThreadMatchesSingleWord(t *testing.T) {
	if ThreadMatches("Growth thread 04999", []string{"00042"}) {
		t.Fatal("ThreadMatches found 00042 in a title without it")
	}
	if !ThreadMatches("Growth thread 04999", []string{"04999"}) {
		t.Fatal("ThreadMatches missed 04999 in the title")
	}
}

func TestThreadMatchesEveryWordMustAppear(t *testing.T) {
	if !ThreadMatches("Growth thread 04999", []string{"growth", "thread"}) {
		t.Fatal("ThreadMatches missed growth+thread in the title")
	}
	if ThreadMatches("Growth thread 04999", []string{"growth", "alpha"}) {
		t.Fatal("ThreadMatches accepted a word the title lacks")
	}
}

func TestThreadMatchesIsPlainSubstring(t *testing.T) {
	if !ThreadMatches("100% done", []string{"100%"}) {
		t.Fatal("ThreadMatches should treat % as a literal substring")
	}
}

func TestRankThreadsOrdersExactPrefixRest(t *testing.T) {
	infos := []drepo.ConversationInfo{
		{ID: "c_big", Title: "Big plan"},
		{ID: "c_for", Title: "Plan for launch"},
		{ID: "c_plan", Title: "Plan"},
	}
	got := RankThreads(infos, "plan", ThreadWords("plan"))
	want := []string{"c_plan", "c_for", "c_big"}
	if len(got) != len(want) {
		t.Fatalf("RankThreads len = %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("RankThreads[%d] = %s (%q), want %s; full order %+v", i, got[i].ID, got[i].Title, id, got)
		}
	}
}

func TestRankThreadsEmptyQueryKeepsInput(t *testing.T) {
	infos := []drepo.ConversationInfo{
		{ID: "c_a", Title: "Alpha"},
		{ID: "c_b", Title: "Beta"},
	}
	got := RankThreads(infos, "", nil)
	if len(got) != 2 || got[0].ID != "c_a" || got[1].ID != "c_b" {
		t.Fatalf("RankThreads with no words = %+v, want the input order", got)
	}
}

func TestRankThreadsKeepsInputOrderInsideARank(t *testing.T) {
	infos := []drepo.ConversationInfo{
		{ID: "c_b", Title: "Thread b"},
		{ID: "c_a", Title: "Thread a"},
	}
	got := RankThreads(infos, "thread", ThreadWords("thread"))
	if len(got) != 2 || got[0].ID != "c_b" || got[1].ID != "c_a" {
		t.Fatalf("RankThreads = %+v, want Thread b before Thread a", got)
	}
}

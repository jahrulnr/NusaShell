package appconversation

import (
	"sort"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// ThreadWords is the title-query normalization: the trimmed query split on
// whitespace, each word lowercased. An empty or whitespace-only query has no
// words, which means no filter.
func ThreadWords(q string) []string {
	words := strings.Fields(q)
	if len(words) == 0 {
		return nil
	}
	for i, w := range words {
		words[i] = strings.ToLower(w)
	}
	return words
}

// ThreadMatches reports whether every query word appears in the title,
// case-insensitively. No words means every title matches.
func ThreadMatches(title string, words []string) bool {
	if len(words) == 0 {
		return true
	}
	t := strings.ToLower(title)
	for _, w := range words {
		if !strings.Contains(t, w) {
			return false
		}
	}
	return true
}

// RankThreads keeps the threads whose titles match the query words and
// stable-sorts them: an exact title match first, then a title that starts
// with the query, then the rest — the input order holds inside each rank.
// No words returns the input unchanged.
func RankThreads(infos []drepo.ConversationInfo, q string, words []string) []drepo.ConversationInfo {
	if len(words) == 0 {
		return infos
	}
	matched := make([]drepo.ConversationInfo, 0, len(infos))
	for _, info := range infos {
		if ThreadMatches(info.Title, words) {
			matched = append(matched, info)
		}
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	rank := func(title string) int {
		t := strings.ToLower(title)
		switch {
		case t == needle:
			return 0
		case strings.HasPrefix(t, needle):
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return rank(matched[i].Title) < rank(matched[j].Title)
	})
	return matched
}

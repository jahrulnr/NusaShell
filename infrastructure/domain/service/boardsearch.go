package service

import "sort"

// BoardMeaningHit is one ticket's similarity to a board search query: the
// cosine of the query vector and the ticket's stored vector.
type BoardMeaningHit struct {
	TicketID string
	Score    float64
}

// BoardMeaningFilter applies the meaning contract to scored tickets: the
// cosine must reach ThreadMeaningMinScore, a ticket the word path already
// returned is not repeated, and the survivors come back strongest first.
func BoardMeaningFilter(hits []BoardMeaningHit, wordIDs map[string]bool) []BoardMeaningHit {
	var out []BoardMeaningHit
	for _, h := range hits {
		if h.Score >= ThreadMeaningMinScore && !wordIDs[h.TicketID] {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// BoardSearchOrder is the page contract for one board search: the word
// hits keep their stored order first, the meaning hits follow in the order
// given (BoardMeaningFilter's strongest-first), no ticket appears twice,
// and the page never exceeds limit entries.
func BoardSearchOrder(word []string, meaning []BoardMeaningHit, limit int) []string {
	out := make([]string, 0, len(word)+len(meaning))
	seen := make(map[string]bool, len(word)+len(meaning))
	for _, id := range word {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, h := range meaning {
		if len(out) >= limit {
			break
		}
		if !seen[h.TicketID] {
			seen[h.TicketID] = true
			out = append(out, h.TicketID)
		}
	}
	return out
}

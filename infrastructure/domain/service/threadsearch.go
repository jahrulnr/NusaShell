package service

import "math"

// Thread-search bounds shared by the indexer and the search use case.
const (
	// ThreadSearchWindow is the most recent indexed messages one meaning
	// query scans, within the search scope.
	ThreadSearchWindow = 10000
	// ThreadMeaningMinScore is the cosine a meaning hit needs.
	ThreadMeaningMinScore = 0.30
	// ThreadVectorRunes is how much of a message's text is embedded.
	ThreadVectorRunes = 8000
)

// Cosine is the similarity of two vectors; mismatched or empty vectors
// score 0, which never reaches the meaning threshold.
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

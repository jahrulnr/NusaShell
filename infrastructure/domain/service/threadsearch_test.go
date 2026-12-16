package service

import "testing"

func TestCosine(t *testing.T) {
	cases := []struct {
		name string
		a, b []float32
		want float64
	}{
		{"identical", []float32{1, 2, 3}, []float32{1, 2, 3}, 1},
		{"orthogonal", []float32{1, 0}, []float32{0, 1}, 0},
		{"opposite", []float32{1, 0}, []float32{-1, 0}, -1},
		{"scaled", []float32{1, 2}, []float32{2, 4}, 1},
		{"empty", nil, []float32{1}, 0},
		{"mismatched", []float32{1, 2}, []float32{1}, 0},
		{"zero vector", []float32{0, 0}, []float32{1, 1}, 0},
	}
	for _, c := range cases {
		if got := Cosine(c.a, c.b); got < c.want-1e-9 || got > c.want+1e-9 {
			t.Errorf("%s: Cosine = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMeaningThreshold(t *testing.T) {
	// The contract's cutoff is inclusive: exactly 0.30 is a hit.
	if Cosine([]float32{3, 4}, []float32{3, 0}) < ThreadMeaningMinScore {
		t.Fatal("a 0.6 cosine should clear the threshold")
	}
	if got := Cosine([]float32{1, 1}, []float32{1, -1}); got >= ThreadMeaningMinScore {
		t.Fatalf("an orthogonal cosine %v should not clear the threshold", got)
	}
}

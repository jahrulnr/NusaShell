package valueobject

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func familyOf(t *testing.T, name string) int {
	t.Helper()
	base := name
	if i := strings.LastIndex(base, "-"); i >= 0 {
		allDigits := true
		for _, c := range base[i+1:] {
			if c < '0' || c > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			base = base[:i]
		}
	}
	for fi, fam := range animalFamilies {
		for _, n := range fam {
			if n == base {
				return fi
			}
		}
	}
	t.Fatalf("%s has no family", name)
	return -1
}

func TestPickLabelKeepsFamiliesDistinctWhileAnyAreFree(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	used := map[string]bool{}
	seen := map[int]bool{}
	for i := 0; i < len(animalFamilies); i++ {
		label := PickLabel(used, rng.IntN)
		fam := familyOf(t, label)
		if seen[fam] {
			t.Fatalf("pick %d = %q repeats family %d (earlier picks reused a glyph while another family was free)", i, label, fam)
		}
		seen[fam] = true
		used[label] = true
	}
	if len(seen) != len(animalFamilies) {
		t.Fatalf("after %d picks, distinct families = %d, want %d", len(animalFamilies), len(seen), len(animalFamilies))
	}
}

func TestPickLabelNeverRepeatsAUsedFamily(t *testing.T) {
	for _, intn := range []func(int) int{func(int) int { return 0 }, rand.New(rand.NewPCG(3, 4)).IntN} {
		used := map[string]bool{"cat": true}
		for i := 0; i < 40; i++ {
			label := PickLabel(used, intn)
			for _, relative := range []string{"cougar", "lynx", "bobcat"} {
				if label == relative {
					t.Fatalf("pick = %q — the cat family is used and other families are free", label)
				}
			}
			used[label] = true
		}
	}
}

func TestPickLabelNumbersExhaustedAnimals(t *testing.T) {
	used := map[string]bool{}
	for _, fam := range animalFamilies {
		for _, name := range fam {
			used[name] = true
		}
	}
	label := PickLabel(used, func(int) int { return 0 })
	if !strings.HasSuffix(label, "-2") {
		t.Fatalf("label = %q, want a -2 numbered animal once every name is taken", label)
	}
}

func TestPickLabelCountsNumberedLabelsTowardTheirFamily(t *testing.T) {
	used := map[string]bool{"cat-2": true}
	for i := 0; i < 30; i++ {
		label := PickLabel(used, rand.New(rand.NewPCG(5, 6)).IntN)
		for _, relative := range []string{"cat", "cougar", "lynx", "bobcat"} {
			if label == relative {
				t.Fatalf("pick = %q — cat-2 in use must count the cat family as used", label)
			}
		}
		used[label] = true
	}
}

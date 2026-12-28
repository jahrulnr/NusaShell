package valueobject

import (
	"math/rand/v2"
	"slices"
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
		if slices.Contains(fam, base) {
			return fi
		}
	}
	t.Fatalf("%s has no family", name)
	return -1
}

func TestPickLabelKeepsFamiliesDistinctWhileAnyAreFree(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	used := map[string]bool{}
	seen := map[int]bool{}
	for i := range animalFamilies {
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
		for range 40 {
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
	for range 30 {
		label := PickLabel(used, rand.New(rand.NewPCG(5, 6)).IntN)
		for _, relative := range []string{"cat", "cougar", "lynx", "bobcat"} {
			if label == relative {
				t.Fatalf("pick = %q — cat-2 in use must count the cat family as used", label)
			}
		}
		used[label] = true
	}
}

func TestRoleLabelSlugsAndJoinsParts(t *testing.T) {
	cases := []struct {
		name  string
		parts []string
		want  string
	}{
		{"words joined", []string{"automation", "Daily report"}, "automation-daily-report"},
		{"accents folded", []string{"automation", "Café Über"}, "automation-cafe-uber"},
		{"emoji only leaves the role", []string{"automation", "🤖"}, "automation"},
		{"japanese only leaves the role", []string{"automation", "日報"}, "automation"},
		{"empty and punctuation-only parts drop", []string{"skill-triage", "  ", "---"}, "skill-triage"},
		{"digits only", []string{"whatsapp", "6281234567890"}, "whatsapp-6281234567890"},
		{"underscores and dots separate", []string{"telegram", "chat_1.2"}, "telegram-chat-1-2"},
		{"one part keeps its hyphen", []string{"skill-triage"}, "skill-triage"},
		{"nothing at all", []string{"", "  "}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RoleLabel(tc.parts...)
			if got != tc.want {
				t.Fatalf("RoleLabel%q = %q, want %q", tc.parts, got, tc.want)
			}
			if got != "" && !ValidLabel(got) {
				t.Fatalf("RoleLabel%q = %q is not a valid label", tc.parts, got)
			}
		})
	}
}

func TestRoleLabelCutsALongNameAtAHyphen(t *testing.T) {
	long := "automation-nightly-report-of-the-weekly-sales-dashboard"
	got := RoleLabel("automation", "nightly report of the weekly sales dashboard")
	if len(got) > RoomLabelMax {
		t.Fatalf("label %q is %d long, want at most %d", got, len(got), RoomLabelMax)
	}
	if !ValidLabel(got) {
		t.Fatalf("label %q is not valid", got)
	}
	if !strings.HasPrefix(long, got+"-") {
		t.Fatalf("label %q did not cut the slug at a hyphen boundary", got)
	}
}

func TestRoleLabelSuffixSurvivesTheCut(t *testing.T) {
	if got := RoleLabelSuffix("otter", "sidekick"); got != "otter-sidekick" {
		t.Fatalf("RoleLabelSuffix(otter) = %q", got)
	}
	if got := RoleLabelSuffix("", "sidekick"); got != "sidekick" {
		t.Fatalf("RoleLabelSuffix(empty) = %q, want the suffix alone", got)
	}
	if got := RoleLabelSuffix("otter", ""); got != "otter" {
		t.Fatalf("RoleLabelSuffix(no suffix) = %q, want the base alone", got)
	}
	// A lead label that already fills the room: the suffix still reads and
	// the lead is what gets shortened, at a hyphen.
	lead := "automation-" + strings.Repeat("x", RoomLabelMax-len("automation-"))
	if len(lead) != RoomLabelMax {
		t.Fatalf("fixture lead label %q is %d long, want a full %d", lead, len(lead), RoomLabelMax)
	}
	got := RoleLabelSuffix(lead, "sidekick")
	if len(got) > RoomLabelMax || !ValidLabel(got) {
		t.Fatalf("RoleLabelSuffix(%q) = %q (len %d), want a valid label within %d", lead, got, len(got), RoomLabelMax)
	}
	if !strings.HasSuffix(got, "-sidekick") {
		t.Fatalf("label %q lost its suffix", got)
	}
	if base, _, _ := strings.Cut(got, "-sidekick"); !strings.HasPrefix(lead, base) || base == lead {
		t.Fatalf("label %q did not shorten the lead %q", got, lead)
	}
	if strings.Contains(got, "--") {
		t.Fatalf("label %q doubles a hyphen", got)
	}
	// A lead whose cut lands mid-word backs off to its hyphen: the words it
	// keeps stay whole.
	words := "automation-nightly-report-of-the-weekly-sales"
	if got := RoleLabelSuffix(words, "sidekick"); got != "automation-nightly-report-of-the-weekly-sidekick" {
		t.Fatalf("RoleLabelSuffix(%q) = %q, want the lead cut at its last whole word", words, got)
	}
}

func TestUniqueLabelNumbersOnlyWhenTaken(t *testing.T) {
	if got := UniqueLabel("automation-daily", map[string]bool{}); got != "automation-daily" {
		t.Fatalf("free base = %q, want the base itself", got)
	}
	used := map[string]bool{"automation-daily": true}
	if got := UniqueLabel("automation-daily", used); got != "automation-daily-2" {
		t.Fatalf("taken base = %q, want automation-daily-2", got)
	}
	used["automation-daily-2"] = true
	used["automation-daily-4"] = true
	if got := UniqueLabel("automation-daily", used); got != "automation-daily-3" {
		t.Fatalf("taken base and -2 = %q, want the smallest free number (3)", got)
	}
	// A free base is never numbered, even when a numbered sibling exists.
	if got := UniqueLabel("automation-daily", map[string]bool{"automation-daily-2": true}); got != "automation-daily" {
		t.Fatalf("free base beside a numbered sibling = %q", got)
	}
}

func TestUniqueLabelStaysWithinTheMaxLength(t *testing.T) {
	base := "automation-" + strings.Repeat("x", RoomLabelMax-len("automation-"))
	if len(base) != RoomLabelMax {
		t.Fatalf("fixture base %q is %d long, want %d", base, len(base), RoomLabelMax)
	}
	used := map[string]bool{base: true}
	two := UniqueLabel(base, used)
	if !strings.HasSuffix(two, "-2") || len(two) > RoomLabelMax || !ValidLabel(two) {
		t.Fatalf("numbered label = %q (len %d), want a valid -2 within %d", two, len(two), RoomLabelMax)
	}
	if !strings.HasPrefix(base, strings.TrimSuffix(two, "-2")) {
		t.Fatalf("numbered label %q did not shorten the base %q", two, base)
	}
	// A two-digit number shortens the base further.
	for n := 2; n <= 9; n++ {
		used[UniqueLabel(base, used)] = true
	}
	ten := UniqueLabel(base, used)
	if !strings.HasSuffix(ten, "-10") || len(ten) > RoomLabelMax || !ValidLabel(ten) {
		t.Fatalf("tenth label = %q (len %d), want a valid -10 within %d", ten, len(ten), RoomLabelMax)
	}
	if strings.Contains(ten, "--") {
		t.Fatalf("label %q doubles a hyphen", ten)
	}
}

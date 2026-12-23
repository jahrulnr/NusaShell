package aggregate

import (
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var applyNow = time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)

func learnedSeed(t *testing.T, p *LearnedProfile, kind enum.LearnedKind, text string) string {
	t.Helper()
	if err := p.Add(kind, text, "evidence "+text, "m_"+text, applyNow); err != nil {
		t.Fatal(err)
	}
	return p.Lines()[len(p.Lines())-1].ID()
}

func TestApplyWorksDropsMergesUpdatesAddsInOrder(t *testing.T) {
	p := NewLearnedProfile()
	dropID := learnedSeed(t, p, enum.LearnedKindAbout, "drops me")
	keepID := learnedSeed(t, p, enum.LearnedKindAbout, "keeps me")
	fromID := learnedSeed(t, p, enum.LearnedKindAbout, "folds into keep")
	// Ops arrive adds-first on purpose: the phases still run drops first,
	// so the merge sees the post-drop state.
	ops := []LearnedOp{
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "brand new", Evidence: "ev"},
		{Op: enum.LearnedOpMerge, ID: keepID, From: fromID, Text: "keeps me and folds"},
		{Op: enum.LearnedOpUpdate, ID: keepID, Text: "keeps me, sharpened", Evidence: "ev"},
		{Op: enum.LearnedOpDrop, ID: dropID},
	}
	results := p.Apply(ops, applyNow)
	for i, r := range results {
		if r != nil {
			t.Fatalf("op %d refused: %v", i, r)
		}
	}
	var texts []string
	for _, l := range p.Lines() {
		texts = append(texts, l.Text())
	}
	want := map[string]bool{"keeps me, sharpened": true, "brand new": true}
	if len(texts) != 2 {
		t.Fatalf("lines = %v", texts)
	}
	for _, s := range texts {
		if !want[s] {
			t.Fatalf("unexpected line %q in %v", s, texts)
		}
	}
}

func TestApplyReportsPerOpInInputOrder(t *testing.T) {
	p := NewLearnedProfile()
	id := learnedSeed(t, p, enum.LearnedKindAbout, "exists")
	ops := []LearnedOp{
		{Op: enum.LearnedOpDrop, ID: "ll_missing"},
		{Op: enum.LearnedOpUpdate, ID: id, Text: "exists, better"},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "ok", Evidence: "ev"},
		{Op: enum.LearnedOpKind("bogus"), ID: id},
	}
	results := p.Apply(ops, applyNow)
	if results[0] == nil || !errors.Is(results[0], ErrLearnedNotFound) {
		t.Fatalf("drop result = %v", results[0])
	}
	if results[1] != nil || results[2] != nil {
		t.Fatalf("update/add results = %v %v", results[1], results[2])
	}
	if !errors.Is(results[3], ErrLearnedOpUnknown) {
		t.Fatalf("unknown op result = %v, want ErrLearnedOpUnknown", results[3])
	}
}

func TestMergeRules(t *testing.T) {
	p := NewLearnedProfile()
	keepID := learnedSeed(t, p, enum.LearnedKindAbout, "likes Go")
	fromID := learnedSeed(t, p, enum.LearnedKindAbout, "likes Go a lot")
	styleID := learnedSeed(t, p, enum.LearnedKindStyle, "short answers")

	// Unknown from.
	if err := p.Merge(keepID, "ll_missing", "likes Go", applyNow); !errors.Is(err, ErrLearnedNotFound) {
		t.Fatalf("missing from: %v", err)
	}
	// Different kinds.
	if err := p.Merge(keepID, styleID, "likes Go", applyNow); !errors.Is(err, ErrLearnedMergeKind) {
		t.Fatalf("kind mismatch: %v", err)
	}
	// Same line.
	if err := p.Merge(keepID, keepID, "likes Go", applyNow); !errors.Is(err, ErrLearnedMergeSame) {
		t.Fatalf("same id: %v", err)
	}
	// Two lines whose texts already agree may still merge — only naming
	// one line twice is refused. The pair is hydrated directly, the way
	// a stored record loads, since Add would refuse the duplicate.
	dupA, err := valueobject.NewLearnedLine("ll_da", enum.LearnedKindAbout, "same words", "ev-a", "", applyNow)
	if err != nil {
		t.Fatal(err)
	}
	dupB, err := valueobject.NewLearnedLine("ll_db", enum.LearnedKindAbout, "Same   Words", "ev-b", "", applyNow)
	if err != nil {
		t.Fatal(err)
	}
	p.Hydrate(dupA)
	p.Hydrate(dupB)
	if err := p.Merge("ll_da", "ll_db", "same words", applyNow); err != nil {
		t.Fatalf("same-text merge refused: %v", err)
	}
	for _, l := range p.Lines() {
		if l.ID() == "ll_db" {
			t.Fatal("the from line survived a same-text merge")
		}
	}
	// Refusals above changed nothing; the allowed merge removed one.
	if got := len(p.Lines()); got != 4 {
		t.Fatalf("lines after refusals and the same-text merge = %d, want 4", got)
	}

	// A real merge: id keeps evidence and createdAt, from goes.
	var before valueobject.LearnedLine
	for _, l := range p.Lines() {
		if l.ID() == keepID {
			before = l
		}
	}
	if err := p.Merge(keepID, fromID, "likes Go and Go a lot", applyNow); err != nil {
		t.Fatal(err)
	}
	var kept *valueobject.LearnedLine
	for _, l := range p.Lines() {
		if l.ID() == keepID {
			cp := l
			kept = &cp
		}
		if l.ID() == fromID {
			t.Fatal("from line survived the merge")
		}
	}
	if kept == nil || kept.Text() != "likes Go and Go a lot" {
		t.Fatalf("merged line = %+v", kept)
	}
	if kept.Evidence() != before.Evidence() || !kept.CreatedAt().Equal(before.CreatedAt()) {
		t.Fatalf("merge moved evidence/createdAt: %+v vs %+v", kept, before)
	}
}

func TestApplyPutBack(t *testing.T) {
	// Fill about to the cap, then drop one line and refuse its add: the
	// dropped line comes back and the drop reports the put-back.
	p := NewLearnedProfile()
	var dropID string
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		id := learnedSeed(t, p, enum.LearnedKindAbout, "fact "+string(rune('a'+i)))
		if i == 0 {
			dropID = id
		}
	}
	ops := []LearnedOp{
		{Op: enum.LearnedOpDrop, ID: dropID},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "one too many", Evidence: "ev", Refused: errors.New("caller said no")},
	}
	results := p.Apply(ops, applyNow)
	if results[0] == nil {
		t.Fatal("put-back drop reported success")
	}
	if results[1] == nil {
		t.Fatal("refused add reported success")
	}
	if got := p.Used(enum.LearnedKindAbout); got != LearnedProfileMaxPerKind {
		t.Fatalf("about count = %d after put-back, want %d", got, LearnedProfileMaxPerKind)
	}
	for _, l := range p.Lines() {
		if l.ID() == dropID {
			return
		}
	}
	t.Fatal("the dropped line was not put back")
}

func TestApplyPutBackProfileRefusal(t *testing.T) {
	// Same setup, but the add fails inside the profile (duplicate text):
	// a profile refusal counts for the put-back exactly like a caller's.
	p := NewLearnedProfile()
	var dropID string
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		id := learnedSeed(t, p, enum.LearnedKindAbout, "fact "+string(rune('a'+i)))
		if i == 0 {
			dropID = id
		}
	}
	ops := []LearnedOp{
		{Op: enum.LearnedOpDrop, ID: dropID},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "fact b", Evidence: "ev"}, // duplicate of a kept line
	}
	results := p.Apply(ops, applyNow)
	if !errors.Is(results[1], ErrLearnedDuplicate) {
		t.Fatalf("add result = %v, want duplicate", results[1])
	}
	if results[0] == nil {
		t.Fatal("put-back drop reported success")
	}
	if got := p.Used(enum.LearnedKindAbout); got != LearnedProfileMaxPerKind {
		t.Fatalf("about count = %d, want the cap restored", got)
	}
}

func TestApplyNoPutBackWhenKindWasNotFull(t *testing.T) {
	p := NewLearnedProfile()
	id := learnedSeed(t, p, enum.LearnedKindAbout, "only line")
	ops := []LearnedOp{
		{Op: enum.LearnedOpDrop, ID: id},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "new", Evidence: "ev", Refused: errors.New("no")},
	}
	results := p.Apply(ops, applyNow)
	if results[0] != nil {
		t.Fatalf("drop of a non-full kind was put back: %v", results[0])
	}
	if got := p.Used(enum.LearnedKindAbout); got != 0 {
		t.Fatalf("about count = %d, want 0 — the drop stands", got)
	}
}

func TestApplyPutBackNeverAboveCap(t *testing.T) {
	// Two drops, one refused add on a full kind: only one line goes back.
	p := NewLearnedProfile()
	var ids []string
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		ids = append(ids, learnedSeed(t, p, enum.LearnedKindAbout, "fact "+string(rune('a'+i))))
	}
	ops := []LearnedOp{
		{Op: enum.LearnedOpDrop, ID: ids[0]},
		{Op: enum.LearnedOpDrop, ID: ids[1]},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "overflow", Evidence: "ev", Refused: errors.New("no")},
	}
	p.Apply(ops, applyNow)
	if got := p.Used(enum.LearnedKindAbout); got != LearnedProfileMaxPerKind-1 {
		t.Fatalf("about count = %d, want %d — one put-back for one refusal", got, LearnedProfileMaxPerKind-1)
	}
}

func TestApplyUnparsableKindCountsForNoKind(t *testing.T) {
	p := NewLearnedProfile()
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		learnedSeed(t, p, enum.LearnedKindAbout, "fact "+string(rune('a'+i)))
	}
	results := p.Apply([]LearnedOp{
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKind("bogus"), Text: "x", Evidence: "ev"},
	}, applyNow)
	if results[0] == nil {
		t.Fatal("bogus-kind add applied")
	}
	if got := p.Used(enum.LearnedKindAbout); got != LearnedProfileMaxPerKind {
		t.Fatalf("bogus add disturbed the full kind: %d", got)
	}
}

func TestUsed(t *testing.T) {
	p := NewLearnedProfile()
	if p.Used(enum.LearnedKindAbout) != 0 || p.Used(enum.LearnedKindStyle) != 0 {
		t.Fatal("empty profile reports usage")
	}
	learnedSeed(t, p, enum.LearnedKindStyle, "one")
	learnedSeed(t, p, enum.LearnedKindStyle, "two")
	if p.Used(enum.LearnedKindStyle) != 2 || p.Used(enum.LearnedKindAbout) != 0 {
		t.Fatalf("usage = about %d style %d", p.Used(enum.LearnedKindAbout), p.Used(enum.LearnedKindStyle))
	}
}

// The put-back debt is per kind: a refused about add on a full about
// list owes about lines only — a dropped style line stays dropped even
// though the pass refused an add.
func TestApplyPutBackIsPerKind(t *testing.T) {
	p := NewLearnedProfile()
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		learnedSeed(t, p, enum.LearnedKindAbout, "about "+string(rune('a'+i)))
	}
	styleID := learnedSeed(t, p, enum.LearnedKindStyle, "a style line")
	refused := errors.New("caller said no")
	results := p.Apply([]LearnedOp{
		{Op: enum.LearnedOpDrop, ID: styleID},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "one too many", Evidence: "ev", Refused: refused},
	}, applyNow)
	if results[0] != nil {
		t.Fatalf("the style drop was put back by an about refusal: %v", results[0])
	}
	if !errors.Is(results[1], refused) {
		t.Fatalf("refused add result = %v, want the caller's refusal", results[1])
	}
	if p.Used(enum.LearnedKindStyle) != 0 {
		t.Fatal("the dropped style line came back on another kind's refusal")
	}
	if p.Used(enum.LearnedKindAbout) != LearnedProfileMaxPerKind {
		t.Fatalf("about count = %d, want the untouched cap", p.Used(enum.LearnedKindAbout))
	}
}

// Both kinds full, one drop and one refused add each: each kind pays
// back its own drop — the debts never cross.
func TestApplyPutBackEachKindOwesItsOwn(t *testing.T) {
	p := NewLearnedProfile()
	var aboutID, styleID string
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		id := learnedSeed(t, p, enum.LearnedKindAbout, "about "+string(rune('a'+i)))
		if i == 0 {
			aboutID = id
		}
		id = learnedSeed(t, p, enum.LearnedKindStyle, "style "+string(rune('a'+i)))
		if i == 0 {
			styleID = id
		}
	}
	refused := errors.New("no")
	results := p.Apply([]LearnedOp{
		{Op: enum.LearnedOpDrop, ID: aboutID},
		{Op: enum.LearnedOpDrop, ID: styleID},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindAbout, Text: "about overflow", Evidence: "ev", Refused: refused},
		{Op: enum.LearnedOpAdd, Kind: enum.LearnedKindStyle, Text: "style overflow", Evidence: "ev", Refused: refused},
	}, applyNow)
	for _, i := range []int{0, 1} {
		if !errors.Is(results[i], ErrLearnedPutBack) {
			t.Fatalf("drop op %d = %v, want ErrLearnedPutBack", i, results[i])
		}
	}
	for _, i := range []int{2, 3} {
		if !errors.Is(results[i], refused) {
			t.Fatalf("add op %d = %v, want the caller's refusal", i, results[i])
		}
	}
	if p.Used(enum.LearnedKindAbout) != LearnedProfileMaxPerKind || p.Used(enum.LearnedKindStyle) != LearnedProfileMaxPerKind {
		t.Fatalf("counts = about %d style %d, want both restored to the cap",
			p.Used(enum.LearnedKindAbout), p.Used(enum.LearnedKindStyle))
	}
}

// A caller-refused op is answered with its own refusal and never
// reaches the profile: drop, update, and merge each change nothing.
func TestApplyCallerRefusedChangesNothing(t *testing.T) {
	p := NewLearnedProfile()
	keepID := learnedSeed(t, p, enum.LearnedKindAbout, "keeps me")
	fromID := learnedSeed(t, p, enum.LearnedKindAbout, "folds away")
	styleID := learnedSeed(t, p, enum.LearnedKindStyle, "a style line")
	refused := errors.New("the caller said no")
	before := p.Lines()
	results := p.Apply([]LearnedOp{
		{Op: enum.LearnedOpDrop, ID: keepID, Refused: refused},
		{Op: enum.LearnedOpUpdate, ID: keepID, Text: "rewritten", Evidence: "ev", Refused: refused},
		{Op: enum.LearnedOpMerge, ID: keepID, From: fromID, Text: "merged", Refused: refused},
		{Op: enum.LearnedOpDrop, ID: styleID, Refused: refused},
	}, applyNow)
	for i, r := range results {
		if !errors.Is(r, refused) {
			t.Fatalf("op %d = %v, want the caller's refusal", i, r)
		}
	}
	after := p.Lines()
	if len(after) != len(before) {
		t.Fatalf("refused ops changed the set: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if after[i].ID() != before[i].ID() || after[i].Text() != before[i].Text() {
			t.Fatalf("line %d changed under refusal: %+v -> %+v", i, before[i], after[i])
		}
	}
}

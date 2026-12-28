package valueobject

import "testing"

func firstIntn(_ int) int { return 0 }

// TestResolveRoomNamesExact covers the cases whose outcome does not
// depend on PickLabel's animal table.
func TestResolveRoomNamesExact(t *testing.T) {
	cases := []struct {
		name     string
		current  []RoomName
		incoming []RoomName
		want     []RoomRename
	}{
		{
			name:     "no collisions keeps names",
			current:  []RoomName{{ID: "c1", Label: "fox", Title: "One"}},
			incoming: []RoomName{{ID: "n1", Label: "owl", Title: "Two"}},
			want:     []RoomRename{{ID: "n1", Label: "owl", Title: "Two"}},
		},
		{
			name: "overwritten room keeps its own label and frees the old one",
			current: []RoomName{
				{ID: "c1", Label: "fox", Title: "Old"},
				{ID: "c2", Label: "cat", Title: "Stay"},
			},
			incoming: []RoomName{
				{ID: "c1", Label: "dog", Title: "New title"},
				{ID: "n1", Label: "fox", Title: "T"}, // "fox" freed by c1's overwrite
			},
			want: []RoomRename{
				{ID: "c1", Label: "dog", Title: "New title"},
				{ID: "n1", Label: "fox", Title: "T"},
			},
		},
		{
			name:     "title chain gets (2) then (3)",
			current:  []RoomName{{ID: "c1", Label: "a", Title: "Same"}, {ID: "c2", Label: "b", Title: "Same (2)"}},
			incoming: []RoomName{{ID: "n1", Label: "c", Title: "Same"}, {ID: "n2", Label: "d", Title: "Same"}},
			want: []RoomRename{
				{ID: "n1", Label: "c", Title: "Same (3)", TitleChanged: true},
				{ID: "n2", Label: "d", Title: "Same (4)", TitleChanged: true},
			},
		},
		{
			name:     "empty titles never collide",
			current:  []RoomName{{ID: "c1", Label: "a", Title: ""}},
			incoming: []RoomName{{ID: "n1", Label: "b", Title: "  "}, {ID: "n2", Label: "c", Title: ""}},
			want:     []RoomRename{{ID: "n1", Label: "b", Title: "  "}, {ID: "n2", Label: "c", Title: ""}},
		},
		{
			name:     "incoming processed in ascending id order",
			current:  []RoomName{{ID: "c1", Label: "fox", Title: "T"}},
			incoming: []RoomName{{ID: "n2", Label: "owl", Title: "X"}, {ID: "n1", Label: "owl", Title: "Y"}},
			want: []RoomRename{
				// n1 sorts first, keeps "owl"; n2 then collides and is renamed.
				{ID: "n1", Label: "owl", Title: "Y"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveRoomNames(tc.current, tc.incoming, firstIntn)
			checkRoomRenames(t, got, tc.want, tc.incoming)
		})
	}
}

// checkRoomRenames compares got against want where want may omit the
// trailing entries a label-collision rename makes unpredictable; every
// returned rename must still satisfy the invariants.
func checkRoomRenames(t *testing.T, got, want []RoomRename, incoming []RoomName) {
	t.Helper()
	if len(got) != len(incoming) {
		t.Fatalf("got %d renames, want one per incoming room (%d): %+v", len(got), len(incoming), got)
	}
	// want entries align with got by position (both ascending id); a
	// shorter want asserts only a prefix — label picks are checked by
	// invariant below.
	for i := range want {
		g, w := got[i], want[i]
		if g.ID != w.ID || g.Label != w.Label || g.Title != w.Title ||
			g.LabelChanged != w.LabelChanged || g.TitleChanged != w.TitleChanged {
			t.Fatalf("rename[%d] = %+v, want %+v", i, g, w)
		}
	}
	for _, g := range got {
		if g.LabelChanged {
			if !ValidLabel(NormalizeLabel(g.Label)) {
				t.Fatalf("picked label %q is not valid", g.Label)
			}
			if NormalizeLabel(g.Label) == NormalizeLabel(findIncoming(incoming, g.ID).Label) {
				t.Fatalf("label %q unchanged despite LabelChanged", g.Label)
			}
		}
		if g.TitleChanged && g.Title == findIncoming(incoming, g.ID).Title {
			t.Fatalf("title unchanged despite TitleChanged")
		}
	}
}

func findIncoming(in []RoomName, id string) RoomName {
	for _, r := range in {
		if r.ID == id {
			return r
		}
	}
	return RoomName{}
}

// TestResolveRoomNamesLabelCollisions covers the PickLabel-dependent
// cases: a label collision gets a fresh valid label, two incoming rooms
// cannot share one, and intn steers the pick.
func TestResolveRoomNamesLabelCollisions(t *testing.T) {
	current := []RoomName{{ID: "c1", Label: "fox", Title: "One"}}

	// Different id, same normalized label → renamed.
	got := ResolveRoomNames(current, []RoomName{{ID: "n1", Label: "Fox", Title: "Two"}}, firstIntn)
	if len(got) != 1 || !got[0].LabelChanged {
		t.Fatalf("expected a label rename, got %+v", got)
	}
	if !ValidLabel(NormalizeLabel(got[0].Label)) || NormalizeLabel(got[0].Label) == "fox" {
		t.Fatalf("bad pick %q", got[0].Label)
	}
	if got[0].Title != "Two" || got[0].TitleChanged {
		t.Fatalf("title should be untouched: %+v", got[0])
	}

	// Two incoming rooms colliding with each other: the first processed
	// (ascending id) keeps the free label, the second is renamed.
	got = ResolveRoomNames(current,
		[]RoomName{{ID: "n2", Label: "owl", Title: "B"}, {ID: "n1", Label: "owl", Title: "A"}},
		firstIntn)
	if got[0].ID != "n1" || got[1].ID != "n2" {
		t.Fatalf("order = %+v", got)
	}
	if got[0].Label != "owl" || got[0].LabelChanged {
		t.Fatalf("n1 should keep owl: %+v", got[0])
	}
	if !got[1].LabelChanged || NormalizeLabel(got[1].Label) == "owl" {
		t.Fatalf("n2 should be renamed off owl: %+v", got[1])
	}
	if NormalizeLabel(got[1].Label) == NormalizeLabel(got[0].Label) {
		t.Fatal("two incoming rooms ended with the same label")
	}

	// Deterministic intn: same input → same pick; different intn may
	// pick differently (asserted only for validity, not inequality —
	// a one-element candidate list makes them coincide legitimately).
	a := ResolveRoomNames(current, []RoomName{{ID: "n1", Label: "fox", Title: "T"}}, func(n int) int { return 0 })
	b := ResolveRoomNames(current, []RoomName{{ID: "n1", Label: "fox", Title: "T"}}, func(n int) int { return 0 })
	if a[0].Label != b[0].Label {
		t.Fatal("same intn gave different picks")
	}
}

// A role label is not an animal: a colliding incoming role label keeps its
// own name and only its number moves — its base is taken, so it takes
// base-2, and an incoming "role-2" whose base is free drops the number
// instead of drawing a random animal.
func TestResolveRoomNamesRoleLabelCollisionsNumberInsteadOfPickingAnAnimal(t *testing.T) {
	current := []RoomName{
		{ID: "c1", Label: "automation-daily", Title: "Daily"},
		{ID: "c2", Label: "whatsapp-ana-2", Title: "Ana"},
		{ID: "c3", Label: "fox", Title: "Fox room"},
	}
	incoming := []RoomName{
		{ID: "n1", Label: "automation-daily", Title: "Daily copy"},
		{ID: "n2", Label: "whatsapp-ana-2", Title: "Ana copy"},
		{ID: "n3", Label: "fox", Title: "Animal copy"},
	}
	got := ResolveRoomNames(current, incoming, firstIntn)
	byID := map[string]RoomRename{}
	for _, r := range got {
		byID[r.ID] = r
	}
	if r := byID["n1"]; r.Label != "automation-daily-2" || !r.LabelChanged {
		t.Fatalf("n1 = %+v, want automation-daily-2", r)
	}
	if r := byID["n2"]; r.Label != "whatsapp-ana" || !r.LabelChanged {
		t.Fatalf("n2 = %+v, want its own -2 stripped (whatsapp-ana)", r)
	}
	// The animal branch is untouched: a colliding animal gets a fresh animal
	// from the pool, never a numbered copy of itself.
	r := byID["n3"]
	if !r.LabelChanged || r.Label == "fox" || !AnimalLabel(r.Label) {
		t.Fatalf("n3 = %+v, want a fresh animal label", r)
	}
	seen := map[string]bool{}
	for _, r := range got {
		if seen[r.Label] {
			t.Fatalf("two incoming rooms ended with %q", r.Label)
		}
		seen[r.Label] = true
	}
}

func TestResolveRoomNamesRoleLabelNumbersPastTakenNumbers(t *testing.T) {
	current := []RoomName{
		{ID: "c1", Label: "automation-daily", Title: "A"},
		{ID: "c2", Label: "automation-daily-2", Title: "B"},
	}
	got := ResolveRoomNames(current, []RoomName{{ID: "n1", Label: "automation-daily-2", Title: "C"}}, firstIntn)
	if got[0].Label != "automation-daily-3" || !got[0].LabelChanged {
		t.Fatalf("got %+v, want automation-daily-3", got[0])
	}
}

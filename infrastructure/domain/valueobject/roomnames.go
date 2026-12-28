package valueobject

import (
	"math/rand/v2"
	"sort"
	"strings"
)

// RoomName is one conversation room's naming facts — the id plus the
// label (@handle) and title the owner sees. Restore extend uses it to
// decide which names incoming rooms take next to the live ones; #180
// reuses the same rule for its own room merges.
type RoomName struct {
	ID    string
	Label string
	Title string
}

// RoomRename is the naming decision for one incoming room: the final
// label and title it takes, and whether either differs from what the
// archive carried. Label and Title always hold the FINAL values —
// callers persisting them write both.
type RoomRename struct {
	ID, Label, Title string
	LabelChanged     bool
	TitleChanged     bool
}

// ResolveRoomNames decides the names incoming rooms take next to the
// current rooms. An incoming room whose id matches a current room
// overwrites it: the old room's names stop counting and the incoming
// room keeps its own archived names. A different id whose label
// collides with a taken one gets a fresh label: an animal label — its own
// "-N" number aside — takes a new animal via PickLabel, and any other
// label (a role label such as "automation-daily") takes UniqueLabel on its
// own base, its number stripped, so it keeps its name and only its number
// moves. A title collision gets the first free "<title> (2)", "(3)", … .
// Incoming rooms are processed in ascending id order and each processed
// room's final names count as taken for the next. Labels compare after
// NormalizeLabel, titles after strings.TrimSpace; an empty title never
// collides. intn supplies PickLabel's randomness (rand.IntN in
// production, a deterministic stub in tests); nil means rand.IntN.
func ResolveRoomNames(current, incoming []RoomName, intn func(n int) int) []RoomRename {
	if intn == nil {
		intn = rand.IntN
	}
	byID := make(map[string]RoomName, len(current))
	for _, c := range current {
		byID[c.ID] = c
	}
	// Overwritten rooms' names stop counting before any incoming room
	// is placed — their replacements carry the archive's names instead.
	overwritten := make(map[string]bool, len(incoming))
	for _, in := range incoming {
		if _, ok := byID[in.ID]; ok {
			overwritten[in.ID] = true
		}
	}
	usedLabels := map[string]bool{}
	usedTitles := map[string]bool{}
	for _, c := range current {
		if overwritten[c.ID] {
			continue
		}
		if l := NormalizeLabel(c.Label); l != "" {
			usedLabels[l] = true
		}
		if t := strings.TrimSpace(c.Title); t != "" {
			usedTitles[t] = true
		}
	}

	ordered := make([]RoomName, len(incoming))
	copy(ordered, incoming)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })

	out := make([]RoomRename, 0, len(ordered))
	for _, in := range ordered {
		r := RoomRename{ID: in.ID, Label: in.Label, Title: in.Title}
		if !overwritten[in.ID] {
			if norm := NormalizeLabel(in.Label); norm != "" {
				if usedLabels[norm] {
					if AnimalLabel(norm) {
						r.Label = PickLabel(usedLabels, intn)
					} else {
						r.Label = UniqueLabel(labelNumberSuffix.ReplaceAllString(norm, ""), usedLabels)
					}
					r.LabelChanged = true
				} else {
					r.Label = norm
				}
			} else {
				r.Label = ""
			}
			title := strings.TrimSpace(in.Title)
			if title != "" && usedTitles[title] {
				for n := 2; ; n++ {
					candidate := title + " (" + itoa(n) + ")"
					if !usedTitles[candidate] {
						r.Title = candidate
						r.TitleChanged = true
						break
					}
				}
			}
		}
		if l := NormalizeLabel(r.Label); l != "" {
			usedLabels[l] = true
		}
		if t := strings.TrimSpace(r.Title); t != "" {
			usedTitles[t] = true
		}
		out = append(out, r)
	}
	return out
}

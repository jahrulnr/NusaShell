package job

import "testing"

// A fresh room takes the label base the launch asked for; the store still
// owns the handle and numbers a second room asking for the same one.
func TestFreshRoomTakesItsLabelBase(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	if err := sendInRoom(t, d, "c_fresh", SendOptions{LabelBase: "automation-daily"}); err != nil {
		t.Fatal(err)
	}
	conv, err := d.Convs.Load(t.Context(), "c_fresh")
	if err != nil {
		t.Fatal(err)
	}
	if got := conv.Label(); got != "automation-daily" {
		t.Fatalf("label = %q, want the base the launch asked for", got)
	}

	if err := sendInRoom(t, d, "c_fresh2", SendOptions{LabelBase: "automation-daily"}); err != nil {
		t.Fatal(err)
	}
	second, err := d.Convs.Load(t.Context(), "c_fresh2")
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Label(); got != "automation-daily-2" {
		t.Fatalf("second label = %q, want the base numbered", got)
	}
}

// An existing room ignores the label base: its handle is the one it has.
func TestExistingRoomIgnoresLabelBase(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	conv := seedRoom(t, d.Convs, "room", "hi")
	before := conv.Label()

	if err := sendInRoom(t, d, "room", SendOptions{LabelBase: "automation-daily"}); err != nil {
		t.Fatal(err)
	}
	after, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Label(); got != before {
		t.Fatalf("label = %q, want the room's own %q", got, before)
	}
}

// A queued or replayed fresh send keeps its label base: the replay document
// the acceptance stores carries it.
func TestOwnerInputPayloadCarriesLabelBase(t *testing.T) {
	j := &Send{ProviderID: "gw1", ModelID: "m1", Message: "hi", Opts: SendOptions{
		Title:     "Automation · Daily",
		LabelBase: "automation-daily",
	}}
	doc := OwnerInputPayload(j)
	if doc.LabelBase != "automation-daily" {
		t.Fatalf("payload labelBase = %q, want automation-daily", doc.LabelBase)
	}
}

package pagescript

import (
	"strconv"
	"strings"
	"testing"
)

// The merged hit-test + describe must carry the chromedp programs
// byte-for-byte: pickElement finds the element at the point (diving
// into same-origin frames) and descriptorExtractor reads it, exactly
// as pickObject + describe do over two CDP calls.
func TestAnnotateDescribeAtEmbedsPrograms(t *testing.T) {
	expr := AnnotateDescribeAt(10.5, -3)
	if !strings.Contains(expr, AnnotatePick) {
		t.Fatal("merged describe lacks the pickElement program")
	}
	if !strings.Contains(expr, AnnotateDescriptor) {
		t.Fatal("merged describe lacks the descriptorExtractor program")
	}
	if !strings.Contains(expr, "10.5") || !strings.Contains(expr, "-3") {
		t.Fatalf("coordinates missing from merged describe: %s", expr)
	}
}

// The picker swallows the whole pointer sequence in the window capture
// phase — pointerdown/mousedown/pointerup/mouseup/click/dragstart — so
// the page never sees an interaction while armed; pointermove stays
// un-prevented to drive the hover outline and the region drag. The
// install is idempotent, upgrades a picker an older build left behind,
// and records viewport CSS pixels with a sequence that grows per pick.
func TestAnnotatePickerInstall(t *testing.T) {
	p := AnnotatePicker
	for _, want := range []string{
		"__nusaAnnotatePicker",     // the installed marker the guard reads
		"pointerdown", "mousedown", // press: recorded, then cancelled
		"pointerup", "mouseup", // release: the pick lands here
		"pointercancel",
		"'click'", // cancelled, stores nothing
		"'dragstart'",
		"'pointermove'", // hover + drag rect, not prevented
		"'mousemove'",
		"'mouseout'",     // hides the hover overlay
		"preventDefault", // the page never sees the sequence
		"stopPropagation",
		"stopImmediatePropagation",
		"__nusaAnnotateOverlay",    // the in-page hover overlay
		"pointer-events:none",      // it never takes the pointer itself
		"window.__nusaAnnotate = ", // where the pick lands
		"kind: 'element'",          // element pick shape
		"kind: 'region'",           // region pick shape
		"seq:",                     // pick sequence
		"clientX", "clientY",       // viewport CSS px
		annotateLabelJS, // the chip label is the descriptor's own
		annotateRoleJS,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("picker install lacks %q", want)
		}
	}
	// The chip label reuses the descriptor's role + name/immediate
	// computation — the same strings AnnotateDescriptor embeds, not a
	// second copy.
	if !strings.Contains(AnnotateDescriptor, annotateLabelJS) ||
		!strings.Contains(AnnotateDescriptor, annotateRoleJS) {
		t.Error("descriptor no longer embeds the shared role/label programs")
	}
	// The guard must come before the listener registration.
	if strings.Index(p, "__nusaAnnotatePicker") > strings.Index(p, "addEventListener") {
		t.Error("install guard must precede addEventListener")
	}
	// Every swallowed event is a capture-phase window listener.
	for _, ev := range []string{"pointerdown", "mousedown", "pointerup", "mouseup", "pointercancel", "click", "dragstart", "pointermove", "mousemove", "mouseout"} {
		if !strings.Contains(p, "'"+ev+"'") {
			t.Errorf("picker install lacks the %s listener", ev)
		}
	}
	// A recorded pick owns the outline: the hover must not redraw the box
	// or chip while window.__nusaAnnotate stands — that redraw is the
	// flicker the pending comment showed.
	if !strings.Contains(p, "if (window.__nusaAnnotate) { hide(); return; }") {
		t.Error("picker hover is not suppressed while a pick is recorded")
	}
}

// Disarm removes every listener the install recorded, takes the overlay
// down, and deletes the recorded pick; the read answers the pick or
// null.
func TestAnnotatePickerOffAndRead(t *testing.T) {
	off := AnnotatePickerOff
	for _, want := range []string{
		"removeEventListener",
		"__nusaAnnotatePicker",
		"__nusaAnnotateOverlay", // the overlay comes down with the mode
		"delete window.__nusaAnnotate",
	} {
		if !strings.Contains(off, want) {
			t.Errorf("picker disarm lacks %q", want)
		}
	}
	read := AnnotatePickerRead
	if !strings.Contains(read, "__nusaAnnotate") || !strings.Contains(read, "null") {
		t.Fatalf("picker read = %q", read)
	}
}

// Consuming a pick deletes the record — the hover's suppression lifts on
// the next pointer move — and takes the badge down like MarkerRemove,
// without disarming the picker.
func TestAnnotatePickClear(t *testing.T) {
	c := AnnotatePickClear
	for _, want := range []string{
		"delete window.__nusaAnnotate",
		"__nusashell_marker",
		"remove()",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("pick clear lacks %q", want)
		}
	}
	if strings.Contains(c, "__nusaAnnotatePicker") || strings.Contains(c, "removeEventListener") {
		t.Error("pick clear disarms the picker — it must only consume the pick")
	}
}

// Coordinates format like the chromedp path's %g so integer points
// stay integers in the expression text.
func TestAnnotateDescribeAtFormatsCoordinates(t *testing.T) {
	expr := AnnotateDescribeAt(42, 7)
	if !strings.Contains(expr, "(42,7)") {
		t.Fatalf("integer coordinates not %%g-shaped: %s", expr)
	}
	if got := strconv.FormatFloat(1.5, 'g', -1, 64); got != "1.5" {
		t.Fatalf("sanity: %s", got)
	}
}

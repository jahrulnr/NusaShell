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

// The picker installs once: a marker on window makes a second install
// a no-op so two evaluates never stack listeners. The listener is
// capture-phase on window, swallows the click, and records viewport
// CSS pixels with a sequence that grows per pick.
func TestAnnotatePickerInstall(t *testing.T) {
	p := AnnotatePicker
	for _, want := range []string{
		"__nusaAnnotatePicker",     // the installed marker the guard reads
		"addEventListener('click'", // the event
		", true)",                  // capture phase
		"preventDefault",           // the page never sees the click
		"stopPropagation",
		"window.__nusaAnnotate = ", // where the pick lands
		"seq:",                     // pick sequence
		"clientX", "clientY",       // viewport CSS px
	} {
		if !strings.Contains(p, want) {
			t.Errorf("picker install lacks %q", want)
		}
	}
	// The guard must come before the listener registration.
	if strings.Index(p, "__nusaAnnotatePicker") > strings.Index(p, "addEventListener") {
		t.Error("install guard must precede addEventListener")
	}
}

// Disarm removes the same listener (same capture flag) and deletes the
// recorded pick; the read answers the pick or null.
func TestAnnotatePickerOffAndRead(t *testing.T) {
	off := AnnotatePickerOff
	for _, want := range []string{
		"removeEventListener('click'",
		"__nusaAnnotatePicker",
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

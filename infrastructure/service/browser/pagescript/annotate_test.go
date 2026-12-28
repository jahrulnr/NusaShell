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
	p := AnnotatePicker("dark")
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
		"epoch",                    // the install's pick identity
		"crypto.getRandomValues",   // the epoch mint (works on http too)
		"seq:",                     // pick sequence, monotone within the epoch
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
	// A recorded pick owns the outline: the hover must not redraw — or
	// hide — the box or chip while window.__nusaAnnotate stands, since
	// the box now carries the pending pick's outline. That redraw is
	// the flicker the pending comment showed.
	if !strings.Contains(p, "if (window.__nusaAnnotate) return;") {
		t.Error("picker hover is not suppressed while a pick is recorded")
	}
	if strings.Contains(p, "__nusaAnnotate) { hide()") {
		t.Error("picker hover hides the pending pick's outline")
	}
}

// The recorded pick opens the comment card in a shadow root on
// __nusaAnnotateCard: the pick's outline stays on the picker box, the
// card tracks the element on scroll/resize, its events never reach the
// picker listeners, and the answer lands once on
// window.__nusaAnnotateResult for the status read.
func TestAnnotatePickerCard(t *testing.T) {
	p := AnnotatePicker("dark")
	for _, want := range []string{
		"__nusaAnnotateCard",    // the card host
		"attachShadow",          // page styles cannot reach the card
		"__nusaAnnotateResult",  // where the answer lands
		"action: 'add'",         // submit shape
		"action: 'cancel'",      // cancel shape
		"epoch, seq: pickSeq",   // the pick's own (epoch, seq)
		"Comment for the agent", // textarea placeholder
		"maxlength=\"2000\"",    // comment cap
		"Include screenshot",    // the shot checkbox
		"Add to message",        // submit button
		"isComposing",           // Enter ignores IME composition
		"shiftKey",              // Shift+Enter keeps the newline
		"'keydown'",             // the textarea's key handler
		"composedPath",          // card events skip the picker listeners
		"getBoundingClientRect", // the outline tracks the element
		"isConnected",           // a gone element cancels the card
		"'scroll'",              // tracking listeners
		"'resize'",
		"264",                   // card width
		"rgba(95,184,166,0.04)", // pending outline fill
		"pointer-events:auto",   // the card takes clicks the none-host passes through
		".nac-btns .nac-add{",   // the primary rule out-specifies .nac-btns button
		"chost.addEventListener(t, (e) => e.stopPropagation())", // the page never sees the card's input
	} {
		if !strings.Contains(p, want) {
			t.Errorf("picker card lacks %q", want)
		}
	}
	// A pick pending means no new press: the pointerdown handler must
	// return before recording while __nusaAnnotate stands.
	if !strings.Contains(p, "if (window.__nusaAnnotate) return;\n    if (e.button === 0)") {
		t.Error("picker records a new pick while one is pending")
	}
}

// The theme rides the install expression: the assignment to
// window.__nusaAnnotateTheme lands before the installer's
// already-installed guard, so a re-arm under another theme retints the
// next card; the two themes' programs differ only in that assignment.
// The card's stylesheet seals the shadow root against inherited page
// styles and pins the caret and cursor itself.
func TestAnnotatePickerTheme(t *testing.T) {
	dark, light := AnnotatePicker("dark"), AnnotatePicker("light")
	if dark == light {
		t.Fatal("the two themes produce the same program")
	}
	assign := `window.__nusaAnnotateTheme = "`
	if !strings.Contains(dark, assign+`dark"`) || !strings.Contains(light, assign+`light"`) {
		t.Fatalf("theme assignment missing: %.80q / %.80q", dark, light)
	}
	// Everything after the assignment is the shared installer: the only
	// double-quoted theme literal is the assignment's JSON value.
	norm := func(p, theme string) string { return strings.Replace(p, `"`+theme+`"`, `"T"`, 1) }
	if norm(dark, "dark") != norm(light, "light") {
		t.Error("the theme programs differ beyond the assignment")
	}
	for _, p := range []string{dark, light} {
		if strings.Index(p, "__nusaAnnotateTheme") > strings.Index(p, "__nusaAnnotatePicker") {
			t.Error("the theme assignment must precede the install guard")
		}
		for _, want := range []string{
			":host{all:initial}", // no inherited page style reaches the card
			"caret-color:",       // the text caret is always visible
			"cursor:text",        // the textarea keeps its own cursor
			"color-scheme:",      // the card follows the theme
			"accent-color:",      // the screenshot checkbox
			":focus-visible",     // buttons and the checkbox keep a ring
		} {
			if !strings.Contains(p, want) {
				t.Errorf("picker lacks %q", want)
			}
		}
	}
	if !strings.Contains(AnnotatePickerOff, "delete window.__nusaAnnotateTheme") {
		t.Error("disarm leaves the theme behind")
	}
	// A theme value that is not "light" reads as dark in the palette.
	if !strings.Contains(dark, "=== 'light' ? 'light' : 'dark'") {
		t.Error("the palette does not default to dark")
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
		"__nusaAnnotateCard",    // the comment card comes down too
		"delete window.__nusaAnnotate",
		"delete window.__nusaAnnotateResult",
	} {
		if !strings.Contains(off, want) {
			t.Errorf("picker disarm lacks %q", want)
		}
	}
	read := AnnotatePickerRead
	if !strings.Contains(read, "__nusaAnnotate") || !strings.Contains(read, "null") {
		t.Fatalf("picker read = %q", read)
	}
	res := AnnotatePickerResultRead
	if !strings.Contains(res, "__nusaAnnotateResult") || !strings.Contains(res, "null") {
		t.Fatalf("picker result read = %q", res)
	}
}

// Consuming a pick deletes the record — the hover's suppression lifts on
// the next pointer move — and takes the badge down like MarkerRemove,
// without disarming the picker.
func TestAnnotatePickClear(t *testing.T) {
	c := AnnotatePickClear
	for _, want := range []string{
		"delete window.__nusaAnnotate",
		"delete window.__nusaAnnotateResult",
		"__nusashell_marker",
		"__nusaAnnotateCard", // the card leaves with the pick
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

// The chrome veil names both picker elements, fades them with one
// constructed stylesheet — never visibility, never removal — only while
// a picker is armed, and the disarm and clear programs show them again.
func TestAnnotateChromeVeil(t *testing.T) {
	h := AnnotateChromeHide
	for _, want := range []string{
		"__nusaAnnotateOverlay",
		"__nusaAnnotateCard",
		"opacity:0!important",
		"__nusaAnnotatePicker", // the armed check comes first
		"adoptedStyleSheets",
		"__nusaAnnotateVeil",
		"CSSStyleSheet",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("chrome hide lacks %q", want)
		}
	}
	for _, ban := range []string{"visibility", "remove()"} {
		if strings.Contains(h, ban) {
			t.Errorf("chrome hide uses %q — it must only fade", ban)
		}
	}
	if strings.Index(h, "__nusaAnnotatePicker") > strings.Index(h, "adoptedStyleSheets") {
		t.Error("chrome hide creates the sheet before checking the picker is armed")
	}
	s := AnnotateChromeShow
	for _, want := range []string{"__nusaAnnotateVeil", "adoptedStyleSheets"} {
		if !strings.Contains(s, want) {
			t.Errorf("chrome show lacks %q", want)
		}
	}
	if !strings.Contains(AnnotatePickerOff, AnnotateChromeShow) {
		t.Error("picker off does not show the chrome again")
	}
	if !strings.Contains(AnnotatePickClear, AnnotateChromeShow) {
		t.Error("pick clear does not show the chrome again")
	}
}

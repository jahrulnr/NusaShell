package appbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repopick "github.com/jahrulnr/nusashell/infrastructure/repository/pick"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// annotateStoresOn wires pick storage onto an already-built app — the
// native fixture's app needs the same stores the chromedp path uses.
func annotateStoresOn(t *testing.T, app *App) {
	t.Helper()
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	picks, err := repopick.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app.UseAnnotations(uploads, picks)
}

// evalExprs returns the expressions the fake saw, in call order.
func evalExprs(nb *nativeFake) []string {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	var out []string
	for _, c := range nb.calls {
		if c.name == "Evaluate" {
			if s, ok := c.args.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Arm installs the picker expression on the current tab and records the
// room's mode; disarm evaluates the removal program. Status reports the
// mode under annotation.
func TestNativeAnnotateModeArmDisarm(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	nb.reset()
	if _, err := app.SetAnnotateMode(ctx, "c1", true, "dark"); err != nil {
		t.Fatal(err)
	}
	exprs := evalExprs(nb)
	if len(exprs) != 1 || exprs[0] != pagescript.AnnotatePicker("dark") {
		t.Fatalf("arm evaluates = %v, want the picker install", exprs)
	}

	// A status read while armed evaluates the picker read; a null page
	// answer re-installs (idempotent) — both are the picker's programs.
	nb.reset()
	nb.evalFunc = func(string, bool, bool) (json.RawMessage, error) { return json.RawMessage("null"), nil }
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok {
		t.Fatalf("status = %v %v", ok, err)
	}
	if st.Annotation == nil || !st.Annotation.Armed || st.Annotation.Pick != nil {
		t.Fatalf("annotation = %+v", st.Annotation)
	}
	exprs = evalExprs(nb)
	joined := strings.Join(exprs, "|")
	if !strings.Contains(joined, "__nusaAnnotate") {
		t.Fatalf("armed status did not read the picker: %v", exprs)
	}

	nb.reset()
	nb.evalFunc = nil
	if _, err := app.SetAnnotateMode(ctx, "c1", false, ""); err != nil {
		t.Fatal(err)
	}
	exprs = evalExprs(nb)
	if len(exprs) != 1 || exprs[0] != pagescript.AnnotatePickerOff {
		t.Fatalf("disarm evaluates = %v, want the picker removal", exprs)
	}
	st, _, err = app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Annotation == nil || st.Annotation.Armed || st.Annotation.Pick != nil {
		t.Fatalf("disarmed annotation = %+v", st.Annotation)
	}
}

// The recorded pick reaches status with its kind: an element pick is
// {epoch, x, y, seq, kind:"element"} with no box; a region pick adds the
// dragged width and height. A pick without an epoch or a positive seq
// is not a pick — a re-armed page's stale shape never reports.
func TestNativeStatusAnnotationPick(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetAnnotateMode(ctx, "c1", true, "dark"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw  string
		pick *dservice.BrowserAnnotationPick
	}{
		{`{"epoch":"e1","seq":3,"x":11.5,"y":22,"kind":"element"}`,
			&dservice.BrowserAnnotationPick{Epoch: "e1", Seq: 3, X: 11.5, Y: 22, Kind: "element"}},
		{`{"epoch":"e1","seq":4,"x":10,"y":20,"kind":"region","width":120,"height":80}`,
			&dservice.BrowserAnnotationPick{Epoch: "e1", Seq: 4, X: 10, Y: 20, Kind: "region", Width: 120, Height: 80}},
		{`{"seq":5,"x":1,"y":2,"kind":"element"}`, nil},
		{`{"epoch":"e1","seq":0,"x":1,"y":2,"kind":"element"}`, nil},
	} {
		nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
			if expr == pagescript.AnnotatePickerRead {
				return json.RawMessage(tc.raw), nil
			}
			return json.RawMessage("null"), nil
		}
		st, _, err := app.Status(ctx, "c1")
		if err != nil {
			t.Fatal(err)
		}
		if st.Annotation == nil {
			t.Fatalf("annotation = %+v", st.Annotation)
		}
		if tc.pick == nil {
			if st.Annotation.Pick != nil {
				t.Fatalf("pick = %+v, want dropped", *st.Annotation.Pick)
			}
			continue
		}
		if st.Annotation.Pick == nil || *st.Annotation.Pick != *tc.pick {
			t.Fatalf("pick = %+v, want %+v", st.Annotation.Pick, *tc.pick)
		}
	}
}

// The comment card's answer reaches status as annotation.result: a
// valid add or cancel maps through with its fields; a foreign action,
// a non-object page answer, or an answer whose (epoch, seq) is not the
// standing pick's is dropped — a re-armed picker's stale result never
// commits. The result is read only while a pick stands — the card's
// lifetime is the pick's.
func TestNativeStatusAnnotationResult(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetAnnotateMode(ctx, "c1", true, "dark"); err != nil {
		t.Fatal(err)
	}
	pick := `{"epoch":"e1","seq":3,"x":11.5,"y":22,"kind":"element"}`
	for _, tc := range []struct {
		raw  string
		want *dservice.BrowserAnnotationResult
	}{
		{`{"epoch":"e1","seq":3,"action":"add","comment":"looks wrong","screenshot":true}`,
			&dservice.BrowserAnnotationResult{Epoch: "e1", Seq: 3, Action: "add", Comment: "looks wrong", Screenshot: true}},
		{`{"epoch":"e1","seq":3,"action":"cancel","comment":"","screenshot":false}`,
			&dservice.BrowserAnnotationResult{Epoch: "e1", Seq: 3, Action: "cancel"}},
		{`{"epoch":"e1","seq":3,"action":"submit","comment":"x","screenshot":true}`, nil},
		{`{"epoch":"e2","seq":3,"action":"add","comment":"x","screenshot":true}`, nil},
		{`{"epoch":"e1","seq":4,"action":"add","comment":"x","screenshot":true}`, nil},
		{`"add"`, nil},
		{`null`, nil},
	} {
		nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
			if expr == pagescript.AnnotatePickerRead {
				return json.RawMessage(pick), nil
			}
			if expr == pagescript.AnnotatePickerResultRead {
				return json.RawMessage(tc.raw), nil
			}
			return json.RawMessage("null"), nil
		}
		st, _, err := app.Status(ctx, "c1")
		if err != nil {
			t.Fatal(err)
		}
		if st.Annotation == nil {
			t.Fatalf("annotation = %+v", st.Annotation)
		}
		if tc.want == nil {
			if st.Annotation.Result != nil {
				t.Fatalf("result = %+v, want dropped", *st.Annotation.Result)
			}
		} else if st.Annotation.Result == nil || *st.Annotation.Result != *tc.want {
			t.Fatalf("result = %+v, want %+v", st.Annotation.Result, *tc.want)
		}
	}

	// No pick standing: the result read never runs and nothing reports.
	resultReads := 0
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		if expr == pagescript.AnnotatePickerResultRead {
			resultReads++
			return json.RawMessage(`{"epoch":"e1","seq":3,"action":"add","comment":"x","screenshot":true}`), nil
		}
		return json.RawMessage("null"), nil
	}
	st, _, err := app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if resultReads != 0 || st.Annotation == nil || st.Annotation.Result != nil {
		t.Fatalf("result read %d times, annotation = %+v", resultReads, st.Annotation)
	}
}

// Without a lease the mode belongs to the chromedp live view: a 409;
// with a lease but no tab, the arm has nowhere to install: a 404.
func TestNativeAnnotateModeRefusals(t *testing.T) {
	ctx := context.Background()
	app, _, _ := annotationStores(t)
	if _, err := app.SetAnnotateMode(ctx, "c1", true, "dark"); appErr(t, err).StatusCode() != http.StatusConflict {
		t.Fatalf("no-lease err = %v", err)
	} else if !strings.Contains(err.Error(), "live view") {
		t.Fatalf("no-lease detail = %v", err)
	}

	app2, _, _, _ := nativeFixture(t)
	if _, err := app2.SetAnnotateMode(ctx, "c1", true, "dark"); appErr(t, err).StatusCode() != http.StatusNotFound {
		t.Fatalf("no-tab err = %v", err)
	}
}

// Annotate on a native tab runs describe → chrome hidden → paint → png
// screenshot → badge removal → chrome shown, in the chromedp order, and
// stores the pick like the chromedp path does.
func TestNativeAnnotateSequence(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	annotateStoresOn(t, app)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"missed":false,"selector":"button#go","tagName":"button","name":"Go","rect":{"x":1,"y":2,"width":30,"height":14}}`
	var evals []string
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		evals = append(evals, expr)
		if expr == pagescript.AnnotateDescribeAt(10, 20) {
			return json.RawMessage(descriptor), nil
		}
		return json.RawMessage("null"), nil
	}
	nb.shot = []byte("PNG-BYTES")
	nb.reset()

	pick, err := app.Annotate(ctx, "c1", AnnotateInput{Kind: "element", X: 10, Y: 20, Marker: 2})
	if err != nil {
		t.Fatal(err)
	}
	if pick.Descriptor.TagName != "button" || pick.Descriptor.Selector != "button#go" {
		t.Fatalf("descriptor = %+v", pick.Descriptor)
	}
	if pick.Descriptor.Point.X != 10 || pick.Descriptor.Point.Y != 20 {
		t.Fatalf("point = %+v", pick.Descriptor.Point)
	}
	if pick.Marker != 2 || pick.PickID == "" || pick.Upload == "" {
		t.Fatalf("pick = %+v", pick)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Evaluate,Evaluate,Screenshot,Evaluate,Evaluate" {
		t.Fatalf("port calls = %v", got)
	}
	if len(evals) != 5 {
		t.Fatalf("evals = %v", evals)
	}
	if evals[0] != pagescript.AnnotateDescribeAt(10, 20) {
		t.Fatalf("first eval = %q", evals[0][:80])
	}
	if evals[1] != pagescript.AnnotateChromeHide {
		t.Fatalf("hide eval = %q", evals[1][:80])
	}
	if !strings.Contains(evals[2], pagescript.AnnotateMarkerPaint) || !strings.HasSuffix(evals[2], ",2)") {
		t.Fatalf("paint eval = %q", evals[2][:120])
	}
	if evals[3] != pagescript.AnnotateMarkerRemove {
		t.Fatalf("remove eval = %q", evals[3][:80])
	}
	if evals[4] != pagescript.AnnotateChromeShow {
		t.Fatalf("show eval = %q", evals[4][:80])
	}
}

// A region and a page mark run the same sequence with PageInfo as the
// first evaluation instead of the hit-test describe.
func TestNativeAnnotateSequenceRegionPage(t *testing.T) {
	for _, tc := range []struct {
		kind string
		in   AnnotateInput
	}{
		{"region", AnnotateInput{Kind: "region", X: 5, Y: 6, Width: 100, Height: 50, Marker: 3}},
		{"page", AnnotateInput{Kind: "page", Marker: 4}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			app, conn, _, _ := nativeFixture(t)
			annotateStoresOn(t, app)
			ctx := context.Background()
			nb := conn.live(t)
			if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
				t.Fatal(err)
			}
			descriptor := `{"missed":false,"selector":"","tagName":"","name":"","rect":{"x":0,"y":0,"width":800,"height":600}}`
			var evals []string
			nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
				evals = append(evals, expr)
				if expr == pagescript.AnnotatePageInfo {
					return json.RawMessage(descriptor), nil
				}
				return json.RawMessage("null"), nil
			}
			nb.shot = []byte("PNG-BYTES")
			nb.reset()

			if _, err := app.Annotate(ctx, "c1", tc.in); err != nil {
				t.Fatal(err)
			}
			if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Evaluate,Evaluate,Screenshot,Evaluate,Evaluate" {
				t.Fatalf("port calls = %v", got)
			}
			if len(evals) != 5 {
				t.Fatalf("evals = %v", evals)
			}
			if evals[0] != pagescript.AnnotatePageInfo {
				t.Fatalf("first eval = %q", evals[0][:80])
			}
			if evals[1] != pagescript.AnnotateChromeHide {
				t.Fatalf("hide eval = %q", evals[1][:80])
			}
			if !strings.Contains(evals[2], pagescript.AnnotateRegionPaint) {
				t.Fatalf("paint eval = %q", evals[2][:120])
			}
			if evals[3] != pagescript.AnnotateMarkerRemove || evals[4] != pagescript.AnnotateChromeShow {
				t.Fatalf("tail evals = %q %q", evals[3][:80], evals[4][:80])
			}
		})
	}
}

// A failed chrome hide fails the mark: no badge paint, no screenshot —
// but the badge removal and the chrome show still run, so the page is
// never left veiled.
func TestNativeAnnotateChromeHideFails(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	annotateStoresOn(t, app)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"missed":false,"selector":"button#go","tagName":"button","name":"Go","rect":{"x":1,"y":2,"width":30,"height":14}}`
	var evals []string
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		evals = append(evals, expr)
		if expr == pagescript.AnnotateDescribeAt(10, 20) {
			return json.RawMessage(descriptor), nil
		}
		if expr == pagescript.AnnotateChromeHide {
			return nil, errors.New("hide failed")
		}
		return json.RawMessage("null"), nil
	}
	nb.shot = []byte("PNG-BYTES")
	nb.reset()

	if _, err := app.Annotate(ctx, "c1", AnnotateInput{Kind: "element", X: 10, Y: 20, Marker: 2}); err == nil {
		t.Fatal("annotate succeeded despite the failed hide")
	}
	if nb.called("Screenshot") {
		t.Fatal("screenshot ran after the hide failed")
	}
	for _, e := range evals {
		if strings.Contains(e, pagescript.AnnotateMarkerPaint) || strings.Contains(e, pagescript.AnnotateRegionPaint) {
			t.Fatalf("badge painted after the hide failed: %q", e[:120])
		}
	}
	if len(evals) != 4 || evals[0] != pagescript.AnnotateDescribeAt(10, 20) ||
		evals[1] != pagescript.AnnotateChromeHide || evals[2] != pagescript.AnnotateMarkerRemove ||
		evals[3] != pagescript.AnnotateChromeShow {
		t.Fatalf("evals = %v", evals)
	}
}

// A failed screenshot still fails the mark, and the badge removal and
// the chrome show run on their own budget.
func TestNativeAnnotateScreenshotFails(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	annotateStoresOn(t, app)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"missed":false,"selector":"button#go","tagName":"button","name":"Go","rect":{"x":1,"y":2,"width":30,"height":14}}`
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		if expr == pagescript.AnnotateDescribeAt(10, 20) {
			return json.RawMessage(descriptor), nil
		}
		return json.RawMessage("null"), nil
	}
	nb.failCall("Screenshot", errors.New("shot failed"))
	nb.reset()

	if _, err := app.Annotate(ctx, "c1", AnnotateInput{Kind: "element", X: 10, Y: 20, Marker: 2}); err == nil {
		t.Fatal("annotate succeeded despite the failed screenshot")
	}
	evals := evalExprs(nb)
	if len(evals) != 5 || evals[3] != pagescript.AnnotateMarkerRemove || evals[4] != pagescript.AnnotateChromeShow {
		t.Fatalf("evals = %v", evals)
	}
}

// A point with no element is the chromedp path's 422.
func TestNativeAnnotateNoElement(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	annotateStoresOn(t, app)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.evalFunc = func(string, bool, bool) (json.RawMessage, error) { return json.RawMessage("null"), nil }
	_, err := app.Annotate(ctx, "c1", AnnotateInput{Kind: "element", X: 1, Y: 1})
	if appErr(t, err).StatusCode() != 422 {
		t.Fatalf("err = %v", err)
	}
}

// A mark in flight owns the badge: a second mark is the chromedp 409.
func TestNativeAnnotateGuard(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	annotateStoresOn(t, app)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.nativeRooms["c1"].annotating.Store(true)
	app.mu.Unlock()
	nb.reset()
	_, err := app.Annotate(ctx, "c1", AnnotateInput{Kind: "element", X: 1, Y: 1})
	if appErr(t, err).StatusCode() != http.StatusConflict {
		t.Fatalf("guard err = %v", err)
	}
	if nb.called("Screenshot") {
		t.Fatal("guarded annotate reached the screenshot")
	}
}

// Preview runs the same merged describe and answers the element's
// fields; a mark in flight skips it like the chromedp path.
func TestNativeAnnotatePreview(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"missed":false,"selector":"a.home","tagName":"a","name":"Home","rect":{"x":5,"y":6,"width":40,"height":20}}`
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		if expr == pagescript.AnnotateDescribeAt(30, 40) {
			return json.RawMessage(descriptor), nil
		}
		return json.RawMessage("null"), nil
	}
	pv, err := app.PreviewAnnotate(ctx, "c1", 30, 40)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Missed || pv.Skipped || pv.TagName != "a" || pv.Name != "Home" || pv.Selector != "a.home" || pv.Rect == nil {
		t.Fatalf("preview = %+v", pv)
	}

	app.mu.Lock()
	app.nativeRooms["c1"].annotating.Store(true)
	app.mu.Unlock()
	pv, err = app.PreviewAnnotate(ctx, "c1", 30, 40)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Skipped {
		t.Fatalf("busy preview = %+v", pv)
	}
}

// Clear consumes the recorded pick and removes the badge through the
// pick-clear program, best-effort.
func TestNativeAnnotateClear(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	app.ClearAnnotate(ctx, "c1")
	found := false
	for _, e := range evalExprs(nb) {
		if e == pagescript.AnnotatePickClear {
			found = true
		}
	}
	if !found {
		t.Fatalf("clear did not evaluate the pick clearer: %v", evalExprs(nb))
	}
}

// The armed theme rides the install: arming "light" evaluates the light
// program, the status read's re-arm after a null pick rebuilds the same
// one, and arming again under "dark" changes it.
func TestNativeAnnotateModeTheme(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	if _, err := app.SetAnnotateMode(ctx, "c1", true, "light"); err != nil {
		t.Fatal(err)
	}
	exprs := evalExprs(nb)
	if len(exprs) != 1 || exprs[0] != pagescript.AnnotatePicker("light") {
		t.Fatalf("arm light evaluates = %v", exprs)
	}

	// A null pick read means the picker died with its document: the
	// status re-arm rebuilds it under the same theme.
	nb.reset()
	nb.evalFunc = func(string, bool, bool) (json.RawMessage, error) { return json.RawMessage("null"), nil }
	if _, _, err := app.Status(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	light := pagescript.AnnotatePicker("light")
	found := false
	for _, e := range evalExprs(nb) {
		if e == light {
			found = true
		}
	}
	if !found {
		t.Fatalf("re-arm did not evaluate the light picker: %v", evalExprs(nb))
	}

	nb.reset()
	nb.evalFunc = nil
	if _, err := app.SetAnnotateMode(ctx, "c1", true, "dark"); err != nil {
		t.Fatal(err)
	}
	exprs = evalExprs(nb)
	if len(exprs) != 1 || exprs[0] != pagescript.AnnotatePicker("dark") {
		t.Fatalf("re-arm dark evaluates = %v", exprs)
	}
}

package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

const findPage = `<!doctype html><title>Find</title><style>#box{height:60px;overflow:auto}</style>
<h1>Alpha beta</h1><p>one <b>al</b>pha, two a.c abc</p><p>split al</p><p>pha split</p>
<p style="display:none">alpha</p><p style="visibility:hidden">alpha</p><textarea>alpha</textarea><script>var alpha</script>
<p>spaced
   out<br>words</p><div id=box><div style="height:900px"></div><p id=deep>ALPHA</p></div>
<div style="height:3000px"></div><div id=host></div><p id=last>alpha</p>
<script>host.attachShadow({mode:'open'}).innerHTML='<p>alpha in shadow</p>'</script>`

func TestFindInPage(t *testing.T) {
	m := newTabManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "style-src 'unsafe-inline'; script-src 'unsafe-inline'")
		_, _ = w.Write([]byte(findPage))
	}))
	t.Cleanup(srv.Close)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	before := evalText(t, s, `document.documentElement.outerHTML`)
	find := func(query string, step, active, matches int) {
		t.Helper()
		raw, err := s.Eval(ctx, pagescript.Find(query, step))
		if err != nil {
			t.Fatal(err)
		}
		var got dservice.BrowserFind
		if err := json.Unmarshal(raw, &got); err != nil || got != (dservice.BrowserFind{Matches: matches, Active: active}) {
			t.Errorf("find %q step %d = %s, want %d of %d", query, step, raw, active, matches)
		}
	}
	// Heading, across <b>, inside the scrolling box, in the shadow root, last.
	find("alpha", 0, 1, 5)
	find("alpha", 1, 2, 5)
	find("alpha", 1, 3, 5)
	inView := `(e => { const r = e.getBoundingClientRect(), b = box.getBoundingClientRect(); return String(r.top >= b.top - 1 && r.bottom <= b.bottom + 1) })(deep)`
	if got := evalText(t, s, inView); got != "true" {
		t.Error("the match inside a scrolling box was not brought into view")
	}
	find("alpha", 1, 4, 5)
	find("alpha", 1, 5, 5)
	if got := evalText(t, s, `(r => String(r.top >= 0 && r.bottom <= innerHeight))(last.getBoundingClientRect())`); got != "true" {
		t.Error("the last match was not brought into view")
	}
	find("alpha", 1, 1, 5)
	find("alpha", -1, 5, 5)
	find("alpha", 0, 5, 5)
	find("ALPHA BETA", 0, 1, 1)
	find("spaced out words", 0, 1, 1)
	find("a.c", 0, 1, 1)
	find("al pha", 0, 0, 0)
	find("nothing here", 1, 0, 0)
	find("alpha", 0, 1, 5)
	if got := evalText(t, s, `[CSS.highlights.get('nusa-find').size, CSS.highlights.get('nusa-find-active').size].join()`); got != "5,1" {
		t.Errorf("marks = %s", got)
	}
	find("  ", 0, 0, 0)
	if got := evalText(t, s, `String(CSS.highlights.size)`); got != "0" {
		t.Errorf("an empty query left %s marks", got)
	}
	if after := evalText(t, s, `document.documentElement.outerHTML`); after != before {
		t.Error("find changed the page's document")
	}
}

// A zoomed page lays out on fewer px while its picture keeps the device's
// size, in screenshots and in the live view.
func TestZoomKeepsThePictureSharp(t *testing.T) {
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: tabServer(t).URL + "/other", Wait: true}); err != nil {
		t.Fatal(err)
	}
	set := func(change func(*dservice.BrowserDevice)) {
		t.Helper()
		if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) { change(&d); return d, nil }); err != nil {
			t.Fatal(err)
		}
	}
	set(func(d *dservice.BrowserDevice) { d.Width, d.Height, d.Zoom = 800, 600, 200 })
	if got := evalText(t, s, `[innerWidth, innerHeight, devicePixelRatio].join()`); got != "400,300,2" {
		t.Errorf("layout at 200%% = %s", got)
	}
	if p := s.Page(); p.Width != 400 || p.Height != 300 {
		t.Errorf("page = %dx%d, want its layout viewport", p.Width, p.Height)
	}
	frames := s.Watch(ctx)
	if _, err := s.Eval(ctx, `document.body.style.background = 'teal'`); err != nil {
		t.Fatal(err)
	}
	quiet := time.NewTimer(2 * time.Second)
	pictures := 0
	for watching := true; watching; {
		select {
		case f := <-frames:
			if len(f.JPEG) == 0 {
				continue
			}
			pictures++
			c, _, err := image.DecodeConfig(bytes.NewReader(f.JPEG))
			if err != nil || c.Width != 800 || c.Height != 600 {
				t.Fatalf("live picture = %dx%d, %v; want 800x600", c.Width, c.Height, err)
			}
		case <-quiet.C:
			watching = false
		}
	}
	if pictures == 0 || pictures > 10 {
		t.Errorf("a still page sent %d pictures", pictures)
	}
	set(func(d *dservice.BrowserDevice) { d.Zoom = 50 })
	if got := evalText(t, s, `[innerWidth, innerHeight].join()`); got != "1600,1200" {
		t.Errorf("layout at 50%% = %s", got)
	}
	set(func(d *dservice.BrowserDevice) { d.Zoom = 0 })
	if got := evalText(t, s, `[innerWidth, innerHeight, devicePixelRatio].join()`); got != "800,600,1" {
		t.Errorf("layout back at 100%% = %s", got)
	}
}

func evalText(t *testing.T, s dservice.BrowserSession, expr string) string {
	t.Helper()
	raw, err := s.Eval(t.Context(), expr)
	if err != nil {
		t.Fatal(err)
	}
	return unquote(t, raw)
}

// Zooming while someone watches brings the picture of the zoomed page.
func TestZoomShowsInARunningLiveView(t *testing.T) {
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<style>body{background:#fff}@media(max-width:420px){body{background:#f00}}@media(min-width:1500px){body{background:#00f}}</style>`))
	}))
	t.Cleanup(srv.Close)
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	frames := s.Watch(ctx)
	shows := func(what string, want [3]bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case f := <-frames:
				if len(f.JPEG) == 0 {
					continue
				}
				img, _, err := image.Decode(bytes.NewReader(f.JPEG))
				if err != nil {
					t.Fatal(err)
				}
				r, g, b, _ := img.At(5, 5).RGBA()
				if [3]bool{r > 0x8000, g > 0x8000, b > 0x8000} == want {
					return
				}
			case <-deadline:
				t.Fatalf("the live view never showed the page at %s", what)
			}
		}
	}
	white, red, blue := [3]bool{true, true, true}, [3]bool{true, false, false}, [3]bool{false, false, true}
	zoom := func(percent int) {
		t.Helper()
		if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
			d.Width, d.Height, d.Zoom = 800, 600, percent
			return d, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	zoom(0)
	shows("100%", white)
	for _, percent := range []int{110, 125, 150, 175, 200} {
		zoom(percent)
	}
	shows("200%", red)
	zoom(50)
	shows("50%", blue)
	zoom(200)
	shows("200% again", red)
	zoom(0)
	shows("100% again", white)
}

// A screenshot in progress must not put back the screen size it started with.
func TestAScreenshotDoesNotUndoAZoom(t *testing.T) {
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 32 {
		zoom, want := 200, "400"
		if i%2 == 1 {
			zoom, want = 50, "1600"
		}
		shot := make(chan error, 1)
		go func() {
			_, err := s.Screenshot(ctx)
			shot <- err
		}()
		time.Sleep(time.Duration(i%8) * 4 * time.Millisecond)
		if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
			d.Width, d.Height, d.Zoom = 800, 600, zoom
			return d, nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-shot; err != nil {
			t.Fatal(err)
		}
		if got := evalText(t, s, `String(innerWidth)`); got != want {
			t.Fatalf("change %d: the page is %s wide at %d%%, want %s", i, got, zoom, want)
		}
	}
}

func TestAClickByRefLandsWhenZoomed(t *testing.T) {
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<body style="margin:0;height:3000px"><button style="position:absolute;left:180px;top:1400px;width:24px;height:16px;padding:0" onclick="document.title = 'hit ' + event.isTrusted">Go</button>`))
	}))
	t.Cleanup(srv.Close)
	for _, percent := range []int{50, 150, 200} {
		if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
			d.Width, d.Height, d.Zoom = 800, 600, percent
			return d, nil
		}); err != nil {
			t.Fatal(err)
		}
		clickRole(t, ctx, s, `button "Go"`)
		waitUntil(t, 5*time.Second, fmt.Sprintf("the click at %d%%", percent), func() bool {
			return evalText(t, s, `document.title`) == "hit true"
		})
	}
}

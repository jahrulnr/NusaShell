package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// A page that leaks a near-white caret and hides the cursor into every
// descendant — the exact inheritance the card's shadow root must cut.
const annotateThemePage = `<!doctype html><title>Leak</title>
<style>:root{caret-color:#fff;cursor:none}</style>
<button id="go" style="margin:40px">Go</button>`

// The comment card follows the theme it was armed with and no page
// style reaches it: on a page whose :root paints a white caret and no
// cursor, the light card's textarea still computes the light foreground
// caret and a text cursor.
func TestAnnotateCardFollowsTheme(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(annotateThemePage))
	}))
	defer srv.Close()

	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Eval(ctx, pagescript.AnnotatePicker("light")); err != nil {
		t.Fatal(err)
	}
	// A real click is a pick: the card opens on the button.
	if err := s.Click(ctx, 60, 50, "", 1); err != nil {
		t.Fatal(err)
	}
	const probe = `(function(){var h=document.getElementById('__nusaAnnotateCard');` +
		`if(!h||!h.shadowRoot)return null;var ta=h.shadowRoot.querySelector('.nac-ta');` +
		`if(!ta)return null;var cs=getComputedStyle(ta);` +
		`return {caret:cs.caretColor,cursor:cs.cursor,card:getComputedStyle(h.shadowRoot.querySelector('.nac-card')).backgroundColor}})()`
	var got struct {
		Caret  string `json:"caret"`
		Cursor string `json:"cursor"`
		Card   string `json:"card"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, err := s.Eval(ctx, probe)
		if err == nil && string(raw) != "null" {
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the comment card never opened: %s", raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got.Caret != "rgb(29, 28, 26)" {
		t.Fatalf("caret-color = %s, want the light foreground rgb(29, 28, 26)", got.Caret)
	}
	if got.Cursor != "text" {
		t.Fatalf("cursor = %s, want text", got.Cursor)
	}
	if got.Card != "rgb(255, 255, 255)" {
		t.Fatalf("card background = %s, want the light background", got.Card)
	}
	if _, err := s.Eval(ctx, pagescript.AnnotatePickerOff); err != nil {
		t.Fatal(err)
	}
}

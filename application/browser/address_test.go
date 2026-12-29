package appbrowser

import (
	"context"
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The exhaustive edge table lives on the classifier itself: every owner
// path — Start on either engine and the live view's navigate — resolves
// through addressTarget, so one table pins the whole contract.
func TestAddressTarget(t *testing.T) {
	const search = "https://www.google.com/search?q="
	for _, tc := range []struct{ in, want string }{
		{"about:blank", "about:blank"},
		{"  about:blank  ", "about:blank"},
		// Bare names and ordinary text search.
		{"huggingface", search + "huggingface"},
		{"nas", search + "nas"},
		{"nas:8080/docs", search + "nas%3A8080%2Fdocs"},
		{"  Hugging Face & tools  ", search + "Hugging+Face+%26+tools"},
		{"site:example.com", search + "site%3Aexample.com"},
		{"person@example.com", search + "person%40example.com"},
		{"docs about https://example.com", search + "docs+about+https%3A%2F%2Fexample.com"},
		{"999.999.999.999", search + "999.999.999.999"},
		// An inner "://" in a path or query is text, not a scheme.
		{"example.com/?redirect=https://example.org/", "https://example.com/?redirect=https://example.org/"},
		{"foo bar baz", search + "foo+bar+baz"},
		{"a..com", search + "a..com"},
		{"-bad.com", search + "-bad.com"},
		{"example.com:abc", search + "example.com%3Aabc"},
		{"localhost:abc", search + "localhost%3Aabc"},
		{"[::1]extra", search + "%5B%3A%3A1%5Dextra"},
		{"[127.0.0.1]:8080", search + "%5B127.0.0.1%5D%3A8080"},
		{"//example.com", search + "%2F%2Fexample.com"},
		// Explicit http(s) — any case, port, path — stays direct, as does
		// every other explicit scheme's refusal.
		{"http://huggingface:8080/docs", "http://huggingface:8080/docs"},
		{"HTTPS://nas", "https://nas"},
		{"http://user:pw@example.com/", "http://user:pw@example.com/"},
		// Scheme-less addresses navigate with the existing scheme pick.
		{"example.com/docs", "https://example.com/docs"},
		{"example.com.", "https://example.com."},
		{"printer.local", "http://printer.local"},
		{"nas.lan:8080/x", "http://nas.lan:8080/x"},
		{"localhost", "http://localhost"},
		{"localhost.", "http://localhost."},
		{"localhost:8080", "http://localhost:8080"},
		{"127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"10.0.0.5", "http://10.0.0.5"},
		{"8.8.8.8", "https://8.8.8.8"},
		{"[::1]:8080", "http://[::1]:8080"},
		{"::1", "http://[::1]"},
		{"bücher.de", "https://b%C3%BCcher.de"},
		{"xn--bcher-kva.de", "https://xn--bcher-kva.de"},
	} {
		got, err := addressTarget(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("%s = %s, want %s", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ in string }{
		{""},
		{"   "},
		{"file:///etc/passwd"},
		{"ftp://example.com"},
		{"javascript://example.com"},
		{"http://"},
		{"https://exa mple.com"},
		{"http:8080"},
		{"https:/nas"},
		{"HTTPS:example.com"},
		{"user:pass@example.com"},
		{"user:pass word@example.com"},
	} {
		if got, err := addressTarget(tc.in); err == nil {
			t.Fatalf("%s = %s, want a refusal", tc.in, got)
		}
	}
}

// The live view's navigate input is the same address bar: it classifies
// once and the session sees only the resolved target.
type driveSession struct {
	fitSession
	loads []dservice.BrowserLoad
}

func (s *driveSession) Navigate(_ context.Context, load dservice.BrowserLoad) error {
	s.loads = append(s.loads, load)
	return nil
}

func TestDriveNavigateResolvesLikeStart(t *testing.T) {
	ctx := context.Background()
	s := &driveSession{lease: dservice.BrowserLease{Controller: "v1"}}
	app := &App{}
	for _, tc := range []struct{ in, want string }{
		{"huggingface", "https://www.google.com/search?q=huggingface"},
		{"printer.local", "http://printer.local"},
		{"example.com/docs", "https://example.com/docs"},
	} {
		if _, err := app.drive(ctx, "c1", s, "v1", Input{Type: "navigate", URL: tc.in}); err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		load := s.loads[len(s.loads)-1]
		if load.URL != tc.want {
			t.Fatalf("%s navigated to %s, want %s", tc.in, load.URL, tc.want)
		}
	}
	// A refusal reaches no session, and a viewer without the lease gets
	// the same not-driving answer as every other input.
	before := len(s.loads)
	if _, err := app.drive(ctx, "c1", s, "v1", Input{Type: "navigate", URL: "file:///etc/passwd"}); err == nil {
		t.Fatal("file: navigate must refuse")
	}
	if len(s.loads) != before {
		t.Fatal("a refused navigate reached the session")
	}
	if _, err := app.drive(ctx, "c1", s, "v2", Input{Type: "navigate", URL: "huggingface"}); !errors.Is(err, ErrNotDriving) {
		t.Fatalf("navigate without the lease: %v", err)
	}
}

// The owner's Start on the native bridge resolves the same way: a bare
// name becomes the search, a local name its http address — and the
// agent's Navigate keeps normalizeURL, bare name and all.
func TestNativeStartResolvesAddress(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if err := app.Start(ctx, "c1", "huggingface"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "https://www.google.com/search?q=huggingface" {
		t.Fatalf("Start load = %+v (found %v)", load, ok)
	}

	nb.reset()
	if err := app.Start(ctx, "c1", "printer.local"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "http://printer.local" {
		t.Fatalf("Start load = %+v (found %v), want http://printer.local", load, ok)
	}

	// The agent's own Navigate is untouched: a bare single-label name
	// still gets the canonical http guess, not a search.
	nb.reset()
	if _, err := app.Navigate(ctx, "c1", "huggingface"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "http://huggingface" {
		t.Fatalf("agent Navigate load = %+v (found %v), want http://huggingface", load, ok)
	}
	cf.assertQuiet(t)
}

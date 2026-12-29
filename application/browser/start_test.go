package appbrowser

import (
	"context"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// startSession and startBrowser implement only what Start calls; the
// embedded interfaces are never reached.
type startSession struct {
	dservice.BrowserSession
	loads []dservice.BrowserLoad
}

func (s *startSession) Navigate(_ context.Context, load dservice.BrowserLoad) error {
	s.loads = append(s.loads, load)
	return nil
}

func (s *startSession) Page() dservice.BrowserPage { return dservice.BrowserPage{} }

type startBrowser struct {
	dservice.Browser
	session *startSession
	opened  []string
	err     error
}

func (b *startBrowser) Open(_ context.Context, convID string) (dservice.BrowserSession, error) {
	b.opened = append(b.opened, convID)
	if b.err != nil {
		return nil, b.err
	}
	return b.session, nil
}

func TestStart(t *testing.T) {
	ctx := context.Background()
	newApp := func() (*App, *startBrowser) {
		b := &startBrowser{session: &startSession{}}
		return &App{browser: b}, b
	}

	t.Run("opens a blank tab when no address is given", func(t *testing.T) {
		app, b := newApp()
		if err := app.Start(ctx, "c_1", "  "); err != nil {
			t.Fatal(err)
		}
		if len(b.opened) != 1 || b.opened[0] != "c_1" || len(b.session.loads) != 0 {
			t.Fatalf("opened=%v navigated=%v", b.opened, b.session.loads)
		}
	})

	t.Run("goes to the address, adding https to a bare host", func(t *testing.T) {
		app, b := newApp()
		if err := app.Start(ctx, "c_1", "example.com/docs"); err != nil {
			t.Fatal(err)
		}
		if got := b.session.loads; len(got) != 1 || got[0].URL != "https://example.com/docs" {
			t.Fatalf("navigated = %v", got)
		}
	})

	t.Run("adds http to a bare local-network host and https to any other", func(t *testing.T) {
		for _, tc := range []struct{ in, want string }{
			{"localhost:8080", "http://localhost:8080"},
			{"127.0.0.1:18080", "http://127.0.0.1:18080"},
			{"[::1]:8080", "http://[::1]:8080"},
			{"192.168.1.10/app", "http://192.168.1.10/app"},
			{"10.0.0.5", "http://10.0.0.5"},
			{"172.16.3.4", "http://172.16.3.4"},
			{"172.32.0.1", "https://172.32.0.1"},
			{"169.254.1.1", "http://169.254.1.1"},
			{"8.8.8.8", "https://8.8.8.8"},
			{"printer.local", "http://printer.local"},
			{"nas.lan", "http://nas.lan"},
			{"gitlab.telkomsel.co.id/x", "https://gitlab.telkomsel.co.id/x"},
			{"example.com", "https://example.com"},
			{"http://192.168.1.10", "http://192.168.1.10"},
			{"https://nas", "https://nas"},
		} {
			app, b := newApp()
			if err := app.Start(ctx, "c_1", tc.in); err != nil {
				t.Fatalf("%s: %v", tc.in, err)
			}
			if got := b.session.loads; len(got) != 1 || got[0].URL != tc.want {
				t.Fatalf("%s: navigated = %v, want %s", tc.in, got, tc.want)
			}
		}
	})

	t.Run("searches ordinary text and bare single-label names", func(t *testing.T) {
		for _, tc := range []struct{ in, want string }{
			{"huggingface", "https://www.google.com/search?q=huggingface"},
			{"nas", "https://www.google.com/search?q=nas"},
			{"nas:8080/docs", "https://www.google.com/search?q=nas%3A8080%2Fdocs"},
			{"  Hugging Face & tools  ", "https://www.google.com/search?q=Hugging+Face+%26+tools"},
			{"site:example.com", "https://www.google.com/search?q=site%3Aexample.com"},
			{"person@example.com", "https://www.google.com/search?q=person%40example.com"},
			{"docs about https://example.com", "https://www.google.com/search?q=docs+about+https%3A%2F%2Fexample.com"},
			{"999.999.999.999", "https://www.google.com/search?q=999.999.999.999"},
		} {
			app, b := newApp()
			if err := app.Start(ctx, "c_1", tc.in); err != nil {
				t.Fatalf("%s: %v", tc.in, err)
			}
			if got := b.session.loads; len(got) != 1 || got[0].URL != tc.want {
				t.Fatalf("%s: navigated = %v, want %s", tc.in, got, tc.want)
			}
		}
	})

	t.Run("refuses an address that is not http or https before opening anything", func(t *testing.T) {
		app, b := newApp()
		err := app.Start(ctx, "c_1", "file:///etc/passwd")
		if got := apperror.As(err).StatusCode(); got != 400 {
			t.Fatalf("status = %d, err = %v", got, err)
		}
		if len(b.opened) != 0 {
			t.Fatalf("a browser was opened for a refused address: %v", b.opened)
		}
	})

	t.Run("needs a thread", func(t *testing.T) {
		app, _ := newApp()
		if got := apperror.As(app.Start(ctx, "", "")).StatusCode(); got != 400 {
			t.Fatalf("status = %d", got)
		}
	})

	t.Run("passes on a browser that cannot start", func(t *testing.T) {
		app, b := newApp()
		b.err = apperror.New(503, "no browser found", nil)
		if got := apperror.As(app.Start(ctx, "c_1", "")).StatusCode(); got != 503 {
			t.Fatalf("status = %d", got)
		}
	})
}

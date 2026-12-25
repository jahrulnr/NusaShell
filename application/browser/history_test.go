package appbrowser

import (
	"context"
	"fmt"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type historyBrowser struct {
	dservice.Browser
	onLoad func(dservice.BrowserLoaded)
}

func (b *historyBrowser) OnLoad(fn func(dservice.BrowserLoaded)) { b.onLoad = fn }
func (b *historyBrowser) Profiles() []dservice.BrowserProfile {
	return []dservice.BrowserProfile{{Name: "default"}, {Name: "work"}}
}

type memHistory struct {
	recorded []string
	searched []string
	deleted  []string
}

func (h *memHistory) Record(_ context.Context, profile, url, title string, _ time.Time) error {
	h.recorded = append(h.recorded, profile+" "+url+" "+title)
	return nil
}

func (h *memHistory) DeleteProfile(_ context.Context, profile string) error {
	h.deleted = append(h.deleted, profile)
	return nil
}

func (h *memHistory) Search(_ context.Context, profile, query string, limit int) ([]drepo.BrowserVisit, error) {
	h.searched = append(h.searched, fmt.Sprintf("%s|%s|%d", profile, query, limit))
	return nil, nil
}

// Only web pages a tab loaded are kept, and suggestions read the
// default profile unless another is named.
func TestVisitedPages(t *testing.T) {
	b, h := &historyBrowser{}, &memHistory{}
	app := &App{browser: b}
	app.UseHistory(h)
	for _, l := range []dservice.BrowserLoaded{
		{Profile: "default", URL: "https://example.com/", Title: " Example "},
		{Profile: "default", URL: "about:blank"},
		{Profile: "default", URL: "data:text/html,hi"},
		{Profile: "default", URL: "file:///etc/hosts"},
		{Profile: "work", URL: "http://intranet.test/"},
	} {
		b.onLoad(l)
	}
	if len(h.recorded) != 2 || h.recorded[0] != "default https://example.com/ Example" || h.recorded[1] != "work http://intranet.test/ " {
		t.Fatalf("recorded = %q", h.recorded)
	}
	ctx := context.Background()
	_, _ = app.Visited(ctx, "", "ex", 0)
	_, _ = app.Visited(ctx, "work", "", 500)
	if h.searched[0] != "default|ex|8" || h.searched[1] != "work||50" {
		t.Fatalf("searched = %q", h.searched)
	}
}

// The P1 control routes act on an open browser: with none, they answer
// the 409 conflict and never start a Chrome session for it.
func TestControlsRefuseNoBrowser(t *testing.T) {
	f := &chromedpFake{}
	app := &App{browser: f}
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"history": func() error { _, err := app.History(ctx, "c_1", -1); return err },
		"reload":  func() error { return app.Reload(ctx, "c_1", false) },
		"stop":    func() error { return app.StopLoading(ctx, "c_1") },
		"device":  func() error { return app.SetDevicePreset(ctx, "c_1", "mobile") },
	} {
		if err := call(); err == nil || apperror.As(err).StatusCode() != 409 {
			t.Fatalf("%s: err = %v, want 409", name, err)
		}
	}
	if f.called("Open") || f.called("NewTab") || f.called("SwitchProfile") {
		t.Fatalf("a session was started: %v", f.recorded())
	}
}

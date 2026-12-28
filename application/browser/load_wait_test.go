package appbrowser

import (
	"context"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// waitSession records the loads it is asked for and its screenshots; the
// embedded interface is never reached.
type waitSession struct {
	dservice.BrowserSession
	navs  []dservice.BrowserLoad
	shots int
}

func (s *waitSession) Navigate(_ context.Context, load dservice.BrowserLoad) error {
	s.navs = append(s.navs, load)
	return nil
}

func (s *waitSession) Page() dservice.BrowserPage { return dservice.BrowserPage{} }

func (s *waitSession) Screenshot(context.Context) ([]byte, error) {
	s.shots++
	return []byte("JPEG"), nil
}

// waitBrowser is a chromedp-path Browser that records Open and NewTab;
// NewTab is called whether or not a browser already runs — starting one
// for a thread with none is the manager's job.
type waitBrowser struct {
	dservice.Browser
	session *waitSession
	opens   []string
	loads   []dservice.BrowserLoad
}

func (b *waitBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}

func (b *waitBrowser) Open(_ context.Context, convID string) (dservice.BrowserSession, error) {
	b.opens = append(b.opens, convID)
	return b.session, nil
}

func (b *waitBrowser) NewTab(_ context.Context, convID string, load dservice.BrowserLoad) (dservice.BrowserSession, error) {
	b.loads = append(b.loads, load)
	return b.session, nil
}

// The owner's routes never wait on a load — Start navigates with Wait
// off, OpenTab opens with Wait off and no screenshot — while the agent's
// NewTab waits and shoots. OpenTab asks for a tab even when the thread
// has no browser yet: it becomes the first.
func TestOwnerLoadsStartWithoutWaiting(t *testing.T) {
	ctx := context.Background()
	b := &waitBrowser{session: &waitSession{}}
	app := New(b, nil, nil, nil)

	if err := app.Start(ctx, "c1", "example.com/slow"); err != nil {
		t.Fatal(err)
	}
	if got := b.session.navs; len(got) != 1 || got[0].URL != "https://example.com/slow" || got[0].Wait {
		t.Fatalf("Start navigated = %+v, want https://example.com/slow with Wait off", got)
	}

	if _, err := app.OpenTab(ctx, "c1", "example.com/next", false); err != nil {
		t.Fatal(err)
	}
	if got := b.loads; len(got) != 1 || got[0].URL != "https://example.com/next" || got[0].Wait {
		t.Fatalf("OpenTab load = %+v, want https://example.com/next with Wait off", got)
	}
	if b.session.shots != 0 {
		t.Fatalf("OpenTab took %d screenshots — a load still in flight has none", b.session.shots)
	}

	if _, err := app.NewTab(ctx, "c1", "example.com/agent"); err != nil {
		t.Fatal(err)
	}
	if got := b.loads; len(got) != 2 || got[1].URL != "https://example.com/agent" || !got[1].Wait {
		t.Fatalf("NewTab load = %+v, want https://example.com/agent with Wait on", got)
	}
	if b.session.shots != 1 {
		t.Fatalf("NewTab screenshots = %d, want 1", b.session.shots)
	}
}

// OpenTab with no browser running still asks the manager for a tab — it
// is the thread's first — and a blank address opens an empty load.
func TestOpenTabWithNoBrowserAsksForFirstTab(t *testing.T) {
	ctx := context.Background()
	b := &waitBrowser{session: &waitSession{}}
	app := New(b, nil, nil, nil)

	if _, err := app.OpenTab(ctx, "c2", "", false); err != nil {
		t.Fatal(err)
	}
	if len(b.loads) != 1 || b.loads[0].URL != "" || b.loads[0].Wait {
		t.Fatalf("OpenTab loads = %+v, want one blank load with Wait off", b.loads)
	}
	if len(b.opens) != 0 {
		t.Fatalf("OpenTab opened a session directly: %v", b.opens)
	}
}

// The same split on the native bridge: the owner's Start and OpenTab
// navigate with Wait off, the agent's Navigate and NewTab with Wait on.
func TestNativeOwnerLoadsStartWithoutWaiting(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if err := app.Start(ctx, "c1", "https://a.test/slow"); err != nil {
		t.Fatal(err)
	}
	load, ok := lastLoad(nb, "Navigate")
	if !ok || load.URL != "https://a.test/slow" || load.Wait {
		t.Fatalf("Start navigate = %+v (found %v), want Wait off", load, ok)
	}
	if nb.count("Screenshot") != 0 {
		t.Fatalf("Start took a screenshot: %d", nb.count("Screenshot"))
	}

	nb.reset()
	if _, err := app.OpenTab(ctx, "c1", "https://a.test/next", false); err != nil {
		t.Fatal(err)
	}
	load, ok = lastLoad(nb, "Navigate")
	if !ok || load.URL != "https://a.test/next" || load.Wait {
		t.Fatalf("OpenTab navigate = %+v (found %v), want Wait off", load, ok)
	}
	if nb.count("Screenshot") != 0 {
		t.Fatalf("OpenTab took a screenshot: %d", nb.count("Screenshot"))
	}

	nb.reset()
	if _, err := app.NewTab(ctx, "c1", "https://a.test/agent"); err != nil {
		t.Fatal(err)
	}
	load, ok = lastLoad(nb, "Navigate")
	if !ok || load.URL != "https://a.test/agent" || !load.Wait {
		t.Fatalf("NewTab navigate = %+v (found %v), want Wait on", load, ok)
	}

	nb.reset()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/tool"); err != nil {
		t.Fatal(err)
	}
	load, ok = lastLoad(nb, "Navigate")
	if !ok || load.URL != "https://a.test/tool" || !load.Wait {
		t.Fatalf("agent Navigate = %+v (found %v), want Wait on", load, ok)
	}
}

// lastLoad returns the BrowserLoad the last call of name carried.
func lastLoad(nb *nativeFake, name string) (dservice.BrowserLoad, bool) {
	calls := nb.callsOf(name)
	if len(calls) == 0 {
		return dservice.BrowserLoad{}, false
	}
	load, ok := calls[len(calls)-1].args.(dservice.BrowserLoad)
	return load, ok
}

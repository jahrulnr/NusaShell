package appbrowser

import (
	"context"
	"slices"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Status and the tabs route answer the same entries: both read the one
// nativeTabList builder, so loading, icon, active, and the pending
// address can never disagree between them.
func TestNativeStatusAndTabsAgree(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	// The first tab is still blank and on its way to a pending address,
	// loading, with a site icon; the second committed normally.
	nb.mu.Lock()
	nb.tabs["c1"][0].Page = dservice.BrowserPage{
		URL: "about:blank", PendingURL: "https://pending.test/", Loading: true,
		Width: 1280, Height: 800,
	}
	nb.tabs["c1"][0].Icon = "icon-1"
	nb.mu.Unlock()

	st, ok, err := app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("room with tabs must report open")
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Tabs, tabs) {
		t.Fatalf("Status tabs = %+v, Tabs() = %+v", st.Tabs, tabs)
	}
	if len(tabs) != 2 {
		t.Fatalf("tabs = %+v", tabs)
	}
	first, second := tabs[0], tabs[1]
	if first.URL != "https://pending.test/" || !first.Loading || first.Icon != "icon-1" || first.Active {
		t.Fatalf("first tab = %+v", first)
	}
	if second.URL != "https://b.test/" || second.Loading || second.Active == first.Active {
		t.Fatalf("second tab = %+v", second)
	}
	cf.assertQuiet(t)
}

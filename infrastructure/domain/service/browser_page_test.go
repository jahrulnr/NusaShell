package service

import "testing"

// Address is where the page was meant to be: the failed address on an
// error page, the pending address on a still-blank page, the page's own
// URL otherwise.
func TestBrowserPageAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		page BrowserPage
		want string
	}{
		{"plain page", BrowserPage{URL: "https://a.test/"}, "https://a.test/"},
		{"blank without pending", BrowserPage{URL: "about:blank"}, "about:blank"},
		{"blank pending", BrowserPage{URL: "about:blank", PendingURL: "https://b.test/"}, "https://b.test/"},
		{"error wins over pending", BrowserPage{
			URL: "chrome-error://chromewebdata/", PendingURL: "https://b.test/",
			Error: &BrowserLoadError{URL: "https://c.test/", Code: "ERR_FAILED"},
		}, "https://c.test/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.page.Address(); got != tc.want {
				t.Fatalf("Address() = %q, want %q", got, tc.want)
			}
		})
	}
}

// Holds finds the tab a link's address already lives on: the page itself,
// the address it failed or is loading, and — while it simply is there —
// the address it was asked for before a redirect.
func TestBrowserPageHolds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		page    BrowserPage
		address string
		want    bool
	}{
		{"case and default port", BrowserPage{URL: "https://a.test/"}, "https://A.test", true},
		{"explicit default port", BrowserPage{URL: "https://a.test/x"}, "https://a.test:443/x", true},
		{"http default port", BrowserPage{URL: "http://a.test/x"}, "http://a.test:80/x", true},
		{"nondefault port differs", BrowserPage{URL: "https://a.test/x"}, "https://a.test:8443/x", false},
		{"empty path is root", BrowserPage{URL: "https://a.test"}, "https://a.test/", true},
		{"query must match", BrowserPage{URL: "https://a.test/x"}, "https://a.test/x?q=1", false},
		{"page query must match", BrowserPage{URL: "https://a.test/x?q=1"}, "https://a.test/x", false},
		{"fragment must match", BrowserPage{URL: "https://a.test/x"}, "https://a.test/x#p", false},
		{"trailing slash differs", BrowserPage{URL: "https://a.test/x/"}, "https://a.test/x", false},
		{"about blank never matches", BrowserPage{URL: "about:blank"}, "about:blank", false},
		{"unparseable address", BrowserPage{URL: "https://a.test/"}, "not a url", false},
		// Redirected load: the page is /new, asked for as /old — both find it.
		{"redirected: asked address", BrowserPage{URL: "https://a.test/new", RequestedURL: "https://a.test/old"}, "https://a.test/old", true},
		{"redirected: landed address", BrowserPage{URL: "https://a.test/new", RequestedURL: "https://a.test/old"}, "https://a.test/new", true},
		{"redirected: other address", BrowserPage{URL: "https://a.test/new", RequestedURL: "https://a.test/old"}, "https://a.test/other", false},
		// The page moved on by itself: requested is empty, only the page counts.
		{"moved on: old address", BrowserPage{URL: "https://a.test/other"}, "https://a.test/old", false},
		{"moved on: current address", BrowserPage{URL: "https://a.test/other"}, "https://a.test/other", true},
		// Error and pending pages hold their Address(); RequestedURL is ignored there.
		{"error page holds failed address", BrowserPage{
			URL: "chrome-error://chromewebdata/", RequestedURL: "https://a.test/old",
			Error: &BrowserLoadError{URL: "https://a.test/old", Code: "ERR_FAILED"},
		}, "https://a.test/old", true},
		{"error page ignores requested", BrowserPage{
			URL: "chrome-error://chromewebdata/", RequestedURL: "https://a.test/old",
			Error: &BrowserLoadError{URL: "https://a.test/new", Code: "ERR_FAILED"},
		}, "https://a.test/newer", false},
		{"pending page holds pending address", BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall", RequestedURL: "https://a.test/old",
		}, "https://a.test/stall", true},
		{"pending page ignores requested", BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall", RequestedURL: "https://a.test/old",
		}, "https://a.test/old", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.page.Holds(tc.address); got != tc.want {
				t.Fatalf("Holds(%q) = %v, want %v", tc.address, got, tc.want)
			}
		})
	}
}

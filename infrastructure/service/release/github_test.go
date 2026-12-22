package release

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// lastRequest records what the fake server saw; the handler runs on the
// server goroutine, so reads go through the mutex.
type lastRequest struct {
	mu     sync.Mutex
	uri    string
	header http.Header
}

func (l *lastRequest) get() (string, http.Header) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.uri, l.header
}

// newFake serves one fixed response for any request and records the last
// request it saw.
func newFake(t *testing.T, status int, body string) (*httptest.Server, *lastRequest) {
	t.Helper()
	seen := &lastRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.mu.Lock()
		seen.uri = r.URL.RequestURI()
		seen.header = r.Header.Clone()
		seen.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func TestLatestReadsTagNotesURLAndAssets(t *testing.T) {
	srv, seen := newFake(t, http.StatusOK, `[{
		"tag_name": "0.10.4",
		"html_url": "https://github.com/jahrulnr/NusaShell/releases/tag/0.10.4",
		"body": "## [0.10.4] - 2026-10-27\n\n### Fixed\n\n- thing",
		"published_at": "2026-10-27T17:00:00Z",
		"name": "ignored field",
		"assets": [
			{"name":"nusashell-linux-amd64","size":42,"browser_download_url":"https://dl.test/amd64"},
			{"name":"SHA256SUMS","size":7,"browser_download_url":"https://dl.test/sums"}
		]
	}]`)
	g := NewGitHub(srv.Client(), srv.URL+"/", "jahrulnr/NusaShell", "", "nusashell/0.0.0")

	rel, err := g.Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest error: %v", err)
	}
	if rel.Version().String() != "0.10.4" {
		t.Fatalf("version = %s", rel.Version())
	}
	if rel.URL() != "https://github.com/jahrulnr/NusaShell/releases/tag/0.10.4" {
		t.Fatalf("url = %s", rel.URL())
	}
	if !strings.HasPrefix(rel.Notes(), "## [0.10.4]") {
		t.Fatalf("notes = %q", rel.Notes())
	}
	if !rel.PublishedAt().Equal(time.Date(2026, 10, 27, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("publishedAt = %s", rel.PublishedAt())
	}
	bin, ok := rel.Asset("nusashell-linux-amd64")
	if !ok || bin.URL() != "https://dl.test/amd64" || bin.Size() != 42 {
		t.Fatalf("binary asset = %+v ok=%v", bin, ok)
	}
	if _, ok := rel.Asset("SHA256SUMS"); !ok {
		t.Fatal("SHA256SUMS asset missing")
	}
	uri, header := seen.get()
	if uri != "/repos/jahrulnr/NusaShell/releases?per_page=100" {
		t.Fatalf("request uri = %s", uri)
	}
	if header.Get("Accept") != "application/vnd.github+json" || header.Get("User-Agent") != "nusashell/0.0.0" {
		t.Fatalf("headers = %v", header)
	}
}

// The listing mixes both release trains and GitHub's own flags: drafts and
// prereleases never count, a tag must carry the prefix and a plain
// MAJOR.MINOR.PATCH remainder, and the highest survivor wins.
func TestLatestPicksHighestMatchingTag(t *testing.T) {
	body := `[
		{"tag_name":"desktop-v0.3.0","html_url":"https://x.test/d3"},
		{"tag_name":"0.9.1","html_url":"https://x.test/091"},
		{"tag_name":"0.10.0","html_url":"https://x.test/0100"},
		{"tag_name":"1.0.0","prerelease":true,"html_url":"https://x.test/100"},
		{"tag_name":"0.11.0","draft":true,"html_url":"https://x.test/0110"},
		{"tag_name":"v0.12.0","html_url":"https://x.test/v0120"},
		{"tag_name":"desktop-v0.2.9","html_url":"https://x.test/d29"},
		{"tag_name":"desktop-v0.4.0","draft":true,"html_url":"https://x.test/d40"}
	]`
	for _, tc := range []struct {
		prefix string
		want   string
	}{
		{"", "0.10.0"},
		{"desktop-v", "0.3.0"},
	} {
		srv, _ := newFake(t, http.StatusOK, body)
		g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", tc.prefix, "nusashell/0.0.0")
		rel, err := g.Latest(context.Background())
		if err != nil {
			t.Fatalf("prefix %q: Latest error: %v", tc.prefix, err)
		}
		if rel.Version().String() != tc.want {
			t.Fatalf("prefix %q: version = %s, want %s", tc.prefix, rel.Version(), tc.want)
		}
	}
}

func TestLatestNoMatchNamesThePrefix(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, `[]`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "desktop-v", "nusashell/0.0.0")
	_, err := g.Latest(context.Background())
	if err == nil || err.Error() != "release check: no published release tagged desktop-vMAJOR.MINOR.PATCH" {
		t.Fatalf("error = %v", err)
	}
}

func TestLatestRejectsNonOK(t *testing.T) {
	srv, _ := newFake(t, http.StatusNotFound, `{"message":"Not Found"}`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	_, err := g.Latest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want the 404 named", err)
	}
}

func TestLatestRejectsNonVersionTag(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, `[{"tag_name":"v0.10.4","html_url":"https://x.test/r"}]`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	if _, err := g.Latest(context.Background()); err == nil {
		t.Fatal("a v-prefixed tag was accepted")
	}
}

func TestLatestRejectsMalformedAsset(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, `[{"tag_name":"0.1.0","html_url":"https://x.test/r",
		"assets":[{"name":"nusashell-linux-amd64","size":1,"browser_download_url":""}]}]`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	if _, err := g.Latest(context.Background()); err == nil {
		t.Fatal("an asset without a download url was accepted")
	}
}

func TestLatestRejectsBrokenJSON(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, `[{"tag_name":`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	if _, err := g.Latest(context.Background()); err == nil {
		t.Fatal("truncated JSON was accepted")
	}
}

func TestLatestHonorsContext(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, `[{"tag_name":"0.1.0","html_url":"https://x.test/r"}]`)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Latest(ctx); err == nil {
		t.Fatal("a canceled context still produced a release")
	}
}

func TestFetchStreamsTheFile(t *testing.T) {
	payload := strings.Repeat("x", 300_000)
	srv, seen := newFake(t, http.StatusOK, payload)
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell/0.0.0")
	var got bytes.Buffer
	n, err := g.Fetch(context.Background(), srv.URL+"/dl/bin", &got, 1<<20)
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if n != int64(len(payload)) || got.String() != payload {
		t.Fatalf("fetched %d bytes, content mismatch", n)
	}
	if uri, header := seen.get(); uri != "/dl/bin" || header.Get("User-Agent") != "nusashell/0.0.0" {
		t.Fatalf("request uri=%s headers=%v", uri, header)
	}
}

func TestFetchRefusesOversizedFile(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, strings.Repeat("x", 1000))
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	if _, err := g.Fetch(context.Background(), srv.URL, &bytes.Buffer{}, 999); err == nil {
		t.Fatal("a file over the limit was accepted")
	}
}

func TestFetchFailsBeforeWritingOnNonOK(t *testing.T) {
	srv, _ := newFake(t, http.StatusNotFound, "not here")
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	var got bytes.Buffer
	if _, err := g.Fetch(context.Background(), srv.URL, &got, 1<<10); err == nil {
		t.Fatal("404 download succeeded")
	}
	if got.Len() != 0 {
		t.Fatalf("bytes written from an error page: %q", got.String())
	}
}

// An oversized download must not leave more than the accepted limit in
// the destination. The current LimitReader(limit+1) writes the refusal
// byte before returning the size error; a staging writer can't always
// discard it, and a generic caller sees corrupt bytes despite the failure.
func TestFetchOversizedWritesAtMostLimit(t *testing.T) {
	srv, _ := newFake(t, http.StatusOK, strings.Repeat("x", 1000))
	g := NewGitHub(srv.Client(), srv.URL, "jahrulnr/NusaShell", "", "nusashell")
	var got bytes.Buffer
	if _, err := g.Fetch(context.Background(), srv.URL, &got, 999); err == nil {
		t.Fatal("oversized file accepted")
	}
	if got.Len() > 999 {
		t.Fatalf("Fetch wrote %d bytes despite limit 999", got.Len())
	}
}

package serviceplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type roundTrip func(*http.Request) int

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: f(req), Body: http.NoBody, Header: http.Header{}, Request: req}, nil
}

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func hermesFiles(t *testing.T, files map[string]string) valueobject.PluginSource {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
}

func fetchCatalog(t *testing.T, f *Fetcher, src valueobject.PluginSource, previous []valueobject.PluginMarketplaceEntry) map[string]valueobject.PluginMarketplaceEntry {
	t.Helper()
	dir, _, cleanup, err := f.FetchMarketplace(context.Background(), src, previous)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	body, err := os.ReadFile(filepath.Join(dir, repository.PluginCatalogFile))
	if err != nil {
		t.Fatal(err)
	}
	var catalog valueobject.PluginCatalog
	if err := json.Unmarshal(body, &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Name != HermesMarketplace {
		t.Fatalf("name = %q", catalog.Name)
	}
	out := map[string]valueobject.PluginMarketplaceEntry{}
	for _, entry := range catalog.Entries {
		out[entry.Name] = entry
	}
	return out
}

func TestHermesCatalogSaysWhatRunsHereAtThePinnedCommit(t *testing.T) {
	src := hermesFiles(t, map[string]string{
		"README.md":    "# catalog",
		"removed.yaml": "removed:\n  - name: old-one\n    reason: Renamed to new-one.\n    date: 2026-11-19\n  - name: portable\n    reason: listed again\n",
		"portable.yaml": "name: portable\ntitle: Portable One\nrepo: https://github.com/acme/mono\nsha: " + testSHA + "\nsubdir: packages/one\n" +
			"description: Signs in with OAuth.\nmaintainer: acme\ntier: verified\ncategory: tools\nversion: 1.2\nplatforms: [macos, linux]\n" +
			"known_issues:\n  - Needs a phone: it has to be on.\n  - Plain words.\n",
		"native.yaml":  "name: native\nrepo: https://github.com/acme/native.git\nsha: " + testSHA + "\ndescription: Python.\nknown_issues: One sentence.\n",
		"busy.yaml":    "name: busy\nrepo: https://github.com/acme/busy\nsha: " + testSHA + "\n",
		"gitlab.yaml":  "name: gitlab\nrepo: https://gitlab.com/acme/gitlab\nsha: " + testSHA + "\n",
		"branch.yaml":  "name: branch\nrepo: https://github.com/acme/branch\nsha: main\n",
		"broken.yaml":  "name: [\n",
		"unsafe1.yaml": "name: unsafe1\nrepo: https://github.com/acme/mono\nsha: " + testSHA + "\nsubdir: ../../etc\n",
	})
	var asked atomic.Int32
	f := NewFetcher(nil)
	f.http = &http.Client{Transport: roundTrip(func(req *http.Request) int {
		asked.Add(1)
		switch req.URL.String() {
		case "https://raw.githubusercontent.com/acme/mono/" + testSHA + "/packages/one/plugin.json":
			return http.StatusOK
		case "https://raw.githubusercontent.com/acme/busy/" + testSHA + "/plugin.json":
			return http.StatusBadGateway
		}
		return http.StatusNotFound
	})}
	got := fetchCatalog(t, f, src, nil)
	p := got["portable"]
	if !p.Installable || p.Unchecked || p.Title != "Portable One" || p.Version != "1.2" || p.Tier != "verified" || strings.Join(p.Systems, ",") != "darwin,linux" ||
		p.Source != (valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://github.com/acme/mono", SHA: testSHA, Subdir: "packages/one", Format: enum.PluginFormatAgentPlugins}) {
		t.Fatalf("portable = %+v", p)
	}
	if want := []string{hermesOAuth, "Needs a phone: it has to be on.", "Plain words."}; fmt.Sprint(p.Notes) != fmt.Sprint(want) {
		t.Fatalf("notes = %q", p.Notes)
	}
	if n := got["native"]; n.Installable || n.Unchecked || n.Reason != hermesNative || len(n.Notes) != 1 {
		t.Fatalf("native = %+v", n)
	}
	for _, name := range []string{"busy", "gitlab"} {
		if e := got[name]; !e.Installable || !e.Unchecked {
			t.Fatalf("%s = %+v, want it unchecked", name, e)
		}
	}
	for _, name := range []string{"branch", "unsafe1"} {
		if e := got[name]; e.Installable || e.Reason == "" {
			t.Fatalf("%s = %+v, want it refused", name, e)
		}
	}
	if e := got["old-one"]; e.Installable || e.Removed != "2026-11-19: Renamed to new-one." {
		t.Fatalf("removed = %+v", e)
	}
	if _, ok := got["broken"]; ok {
		t.Fatal("an unreadable entry was listed")
	}

	// A refresh asks only about what is still open.
	var previous []valueobject.PluginMarketplaceEntry
	for _, entry := range got {
		previous = append(previous, entry)
	}
	asked.Store(0)
	again := fetchCatalog(t, f, src, previous)
	if asked.Load() != 1 {
		t.Fatalf("the refresh asked %d times, want once for the busy entry", asked.Load())
	}
	if fmt.Sprint(again["portable"]) != fmt.Sprint(p) || fmt.Sprint(again["native"]) != fmt.Sprint(got["native"]) {
		t.Fatalf("the refresh changed answers: %+v %+v", again["portable"], again["native"])
	}
}

func TestHermesCheckStopsWhenTheHostAsksForAPause(t *testing.T) {
	files := map[string]string{"removed.yaml": "removed: []\n"}
	for i := range 2000 {
		name := fmt.Sprintf("p%d", i)
		files[name+".yaml"] = "name: " + name + "\nrepo: https://github.com/acme/" + name + "\nsha: " + testSHA + "\n"
	}
	var asked atomic.Int32
	f := NewFetcher(nil)
	f.http = &http.Client{Transport: roundTrip(func(*http.Request) int {
		asked.Add(1)
		return http.StatusTooManyRequests
	})}
	got := fetchCatalog(t, f, hermesFiles(t, files), nil)
	if len(got) != 2000 || !got["p7"].Unchecked || !got["p7"].Installable {
		t.Fatalf("%d entries, p7 = %+v", len(got), got["p7"])
	}
	if asked.Load() > 3*hermesChecks {
		t.Fatalf("asked %d times after the host said to slow down", asked.Load())
	}
}

func TestOrdinaryMarketplaceIsNotTranslated(t *testing.T) {
	src := hermesFiles(t, map[string]string{"settings.yaml": "a: 1\n"})
	dir, _, cleanup, err := NewFetcher(nil).FetchMarketplace(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if dir != src.Path {
		t.Fatalf("dir = %s, want the source itself", dir)
	}
}

func TestPinnedFetchTakesOneCommitAndOneFolder(t *testing.T) {
	url, _, first := makeGitPluginRepo(t)
	dir, revision, cleanup, err := NewFetcher(nil).Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, SHA: first, Subdir: "plug"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != first {
		t.Fatalf("revision = %s, want %s", revision, first)
	}
	if got := git(t, dir, "rev-list", "--all", "--count"); got > "1" {
		t.Fatalf("history came along: %s commits", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err != nil {
		t.Fatal(err)
	}
}

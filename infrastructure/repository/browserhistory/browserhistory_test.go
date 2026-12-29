package repobrowserhistory

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestHistory(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := New(db)
	at := time.UnixMilli(1_000)
	visit := func(profile, url, title string) {
		t.Helper()
		at = at.Add(time.Second)
		if err := r.Record(ctx, profile, url, title, at); err != nil {
			t.Fatal(err)
		}
	}
	visit("default", "https://example.com/github-notes", "Notes")
	visit("default", "https://github.com/", "GitHub")
	visit("default", "https://example.com/a_b", "")
	visit("default", "https://example.com/github-notes", "")
	visit("work", "https://intranet.test/", "Intranet")

	urls := func(q string) []string {
		t.Helper()
		got, err := r.Search(ctx, "default", q, 8)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range got {
			out = append(out, v.URL)
		}
		return out
	}
	if got := urls(""); len(got) != 3 || got[0] != "https://example.com/github-notes" {
		t.Fatalf("most recent first, this profile only: %v", got)
	}
	if got := urls("git"); len(got) != 2 || got[0] != "https://github.com/" {
		t.Fatalf("a page whose host starts with the query comes first: %v", got)
	}
	if got := urls("a_b"); len(got) != 1 {
		t.Fatalf("an underscore matches itself: %v", got)
	}
	if got := urls("%"); len(got) != 0 {
		t.Fatalf("a percent sign matches itself: %v", got)
	}
	notes, _ := r.Search(ctx, "default", "notes", 1)
	if len(notes) != 1 || notes[0].Visits != 2 || notes[0].Title != "Notes" {
		t.Fatalf("a revisit counts and keeps the known title: %+v", notes)
	}
}

// Every whitespace-delimited term must occur in the url or the title, in
// any order; the full query still ranks prefixes first.
func TestHistoryTerms(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := New(db)
	at := time.UnixMilli(1_000)
	visit := func(profile, url, title string) {
		t.Helper()
		at = at.Add(time.Second)
		if err := r.Record(ctx, profile, url, title, at); err != nil {
			t.Fatal(err)
		}
	}
	visit("default", "https://unrelated.test/page", "Model Setup Guide")
	visit("default", "https://example.com/deep/page", "guide to model setup")
	visit("default", "https://github.com/", "Release notes")
	visit("default", "https://example.com/100%", "Hundred")
	visit("default", "https://example.com/1000", "Thousand")
	visit("default", "https://kappa.test/", "alpha beta gamma delta epsilon zeta eta theta iota")
	visit("default", "http://www.uniqprefix.test/x", "")
	visit("default", "https://plain.test/?q=uniqprefix", "")
	visit("work", "https://work.test/", "guide model intranet")

	urls := func(profile, q string) []string {
		t.Helper()
		got, err := r.Search(ctx, profile, q, 8)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range got {
			out = append(out, v.URL)
		}
		return out
	}
	has := func(list []string, want string) bool {
		for _, u := range list {
			if u == want {
				return true
			}
		}
		return false
	}

	// "guide model" matches the title-only page and the mixed page; the
	// other profile's row stays out.
	got := urls("default", "guide model")
	if len(got) != 2 || !has(got, "https://unrelated.test/page") || !has(got, "https://example.com/deep/page") {
		t.Fatalf("guide model = %v", got)
	}
	if got := urls("work", "guide model"); len(got) != 1 || got[0] != "https://work.test/" {
		t.Fatalf("work profile guide model = %v", got)
	}

	// Terms split across url and title: github lives only in the url,
	// notes only in the title.
	if got := urls("default", "github notes"); len(got) != 1 || got[0] != "https://github.com/" {
		t.Fatalf("github notes = %v", got)
	}

	// The full query still ranks a prefix first: "Model Setup Guide"
	// starts with "model setup", "guide to model setup" does not.
	got = urls("default", "model setup")
	if len(got) != 2 || got[0] != "https://unrelated.test/page" {
		t.Fatalf("model setup = %v, want the prefix match first", got)
	}

	// A wildcard character matches itself: "100%" finds the literal
	// percent url, not "1000".
	if got := urls("default", "100%"); len(got) != 1 || got[0] != "https://example.com/100%" {
		t.Fatalf("100%% = %v", got)
	}

	// A term nothing contains empties the result — and every word must
	// match, however many there are: nine present words find the page,
	// a missing ninth does not.
	if got := urls("default", "guide zzzmissing"); len(got) != 0 {
		t.Fatalf("missing term = %v", got)
	}
	if got := urls("default", "alpha beta gamma delta epsilon zeta eta theta iota"); len(got) != 1 || got[0] != "https://kappa.test/" {
		t.Fatalf("nine terms = %v", got)
	}
	if got := urls("default", "alpha beta gamma delta epsilon zeta eta theta missing"); len(got) != 0 {
		t.Fatalf("nine terms with a missing word = %v", got)
	}

	// An http://www. url earns the same prefix rank as an https one.
	got = urls("default", "uniqprefix")
	if len(got) != 2 || got[0] != "http://www.uniqprefix.test/x" {
		t.Fatalf("uniqprefix = %v, want the www prefix first", got)
	}
}

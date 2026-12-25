package service

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// WithContentOf must copy the parent's declared list: two children of one
// context declaring different projects must not share a backing array —
// the race detector catches the overwrite the old append-on-parent code
// allowed.
func TestWithContentOfChildrenDoNotShareBackingArray(t *testing.T) {
	parent := WithContentOf(context.Background(), "p1")

	var wg sync.WaitGroup
	results := make([][]string, 2)
	for i, id := range []string{"pa", "pb"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			child := WithContentOf(parent, id)
			results[i] = ContentProjects(child)
		}(i, id)
	}
	wg.Wait()

	for i, want := range [][]string{{"p1", "pa"}, {"p1", "pb"}} {
		got := results[i]
		if len(got) != len(want) {
			t.Fatalf("child %d projects = %v, want %v", i, got, want)
		}
		for j := range want {
			if got[j] != want[j] {
				t.Fatalf("child %d projects = %v, want %v", i, got, want)
			}
		}
	}
	// The parent is untouched by either child.
	if got := ContentProjects(parent); len(got) != 1 || got[0] != "p1" {
		t.Fatalf("parent projects = %v, want [p1]", got)
	}
}

func TestProjectsHolding(t *testing.T) {
	base := t.TempDir()
	var list []aggregate.Project
	for id, dir := range map[string]string{"p_app": "app", "p_docs": "app/docs", "p_apple": "apple"} {
		p, err := aggregate.NewProject(id, id, []string{filepath.Join(base, filepath.FromSlash(dir))}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, *p)
	}
	for root, want := range map[string][]string{
		"app":      {"p_app", "p_docs"},
		"app/docs": {"p_app", "p_docs"},
		"app/src":  {"p_app"},
		"apple":    {"p_apple"},
		"..other":  nil,
		"":         {"p_app", "p_apple", "p_docs"},
	} {
		got := ProjectsHolding(list, filepath.Join(base, filepath.FromSlash(root)))
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", root, got, want)
		}
	}
}

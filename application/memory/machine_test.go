package appmemory

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// One name saved from a local thread and from two SSH machines is three
// memories, and each thread reads its own through every way of reading:
// the index, names, and search with and without an embedding model.
func TestMemoriesStayOnTheirMachine(t *testing.T) {
	for _, semantic := range []bool{false, true} {
		app, _, _ := setup(t, nil)
		if semantic {
			app.embed = &embedder{}
		}
		ctx := context.Background()
		threads := map[string]string{"c_proj": "local", "c_ssh_a": "ssh:st_a", "c_ssh_b": "ssh:st_b"}
		scopes := map[string]string{"c_proj": "project:p_1", "c_ssh_a": "global", "c_ssh_b": "global"}
		for conv, machine := range threads {
			res, err := app.Save(ctx, conv, SaveInput{Name: "nginx", Type: "reference", Description: "deploy root of " + conv, Body: "deploy body of " + conv})
			if err != nil || !res.Created || res.Memory.Machine != machine || res.Memory.Scope != scopes[conv] {
				t.Fatalf("%s: %+v %v", conv, res, err)
			}
			for _, s := range res.Similar {
				if s.Machine != "shared" {
					t.Fatalf("%s was told about %s's memory", conv, s.Machine)
				}
			}
		}
		if res, err := app.Save(ctx, "c_ssh_a", SaveInput{Name: "terse", Type: "feedback", Description: "short deploy replies", Body: "Short."}); err != nil || res.Memory.Machine != "shared" || res.Memory.Scope != "global" {
			t.Fatalf("a preference from an SSH thread: %+v %v", res, err)
		}
		for conv, machine := range threads {
			idx, err := app.Index(ctx, conv)
			if err != nil || !strings.Contains(idx, "deploy root of "+conv) || !strings.Contains(idx, "- terse [global] — ") {
				t.Fatalf("%s index: %v\n%s", conv, err, idx)
			}
			for other := range threads {
				if other != conv && strings.Contains(idx, other) {
					t.Fatalf("%s sees %s's memory:\n%s", conv, other, idx)
				}
			}
			// Only a thread away from this computer is told which lines are
			// about its machine; a project thread's line keeps the project
			// scope, a project-less SSH thread's falls back to global.
			away := machine != "local"
			label := "global"
			if !away {
				label = "project"
			}
			mark := "- nginx [" + label + "]"
			if away {
				mark += " (this machine)"
			}
			if !strings.Contains(idx, mark+" — ") || strings.Contains(idx, "over SSH") != away {
				t.Fatalf("%s machine marks:\n%s", conv, idx)
			}
			byName, err := app.Recall(ctx, conv, RecallInput{Names: []string{"nginx"}})
			if err != nil || len(byName.Memories) != 1 || byName.Memories[0].Machine != machine {
				t.Fatalf("%s by name: %+v %v", conv, byName, err)
			}
			found, err := app.Recall(ctx, conv, RecallInput{Query: "deploy"})
			if err != nil || len(found.Memories) != 2 {
				t.Fatalf("%s search: %+v %v", conv, found, err)
			}
			for _, m := range found.Memories {
				if m.Machine != machine && m.Machine != "shared" {
					t.Fatalf("%s found a memory about %s", conv, m.Machine)
				}
			}
		}
	}
}

// A save that names no machine rewrites the memory the thread sees; naming
// one picks it, and mark and forget reach the other of a pair the same way.
func TestSaveMarkAndForgetPickAMachine(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	save := func(conv, machine, body string) SaveResult {
		t.Helper()
		res, err := app.Save(ctx, conv, SaveInput{Name: "freeze", Type: "user", Machine: machine, Description: "d", Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	everywhere := save("c_proj", "shared", "no merges on Friday")
	again := save("c_ssh_a", "", "no merges on Thursday")
	if again.Created || again.Memory.ID != everywhere.Memory.ID || again.Memory.Machine != "shared" {
		t.Fatalf("an update from an SSH thread left a twin: %+v", again)
	}
	here := save("c_ssh_a", "this", "this box is frozen")
	if !here.Created || here.Memory.Machine != "ssh:st_a" {
		t.Fatalf("explicit machine: %+v", here)
	}
	if got := save("c_ssh_a", "", "still frozen"); got.Memory.ID != here.Memory.ID {
		t.Fatalf("the nearer memory was not the one rewritten: %+v", got)
	}
	if v, err := app.Mark(ctx, "c_ssh_a", "freeze", "", "shared", "stale", "over"); err != nil || v.ID != everywhere.Memory.ID {
		t.Fatalf("mark shared: %+v %v", v, err)
	}
	if v, err := app.Forget(ctx, "c_ssh_a", "freeze", "", "", "thawed"); err != nil || v.ID != here.Memory.ID {
		t.Fatalf("forget takes the nearest: %+v %v", v, err)
	}
	if _, err := app.Forget(ctx, "c_ssh_b", "freeze", "", "this", "x"); code(err) != 404 {
		t.Fatalf("another machine's thread: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "x", Type: "user", Machine: "st_a", Description: "d", Body: "b"}); code(err) != 400 {
		t.Fatalf("an unknown machine word: %v", err)
	}
}

// Suggestions read from an SSH thread are about its machine, and one that
// repeats a name only another machine knows is still new.
func TestSuggestionsCarryTheMachine(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "root", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	suggest := func(conv string, s suggestion) (string, string) {
		t.Helper()
		p, err := app.place(ctx, conv)
		if err != nil {
			t.Fatal(err)
		}
		s.Evidence = "the site is in /srv/www"
		prop, why := app.suggest(ctx, p, map[string]string{"m_1": s.Evidence}, s)
		if prop == nil {
			return "", why
		}
		if err := app.proposals.Add(ctx, prop); err != nil {
			t.Fatal(err)
		}
		return prop.ID(), ""
	}
	add := suggestion{Op: "add", Type: "project", Name: "root", Description: "d", Body: "/srv/www"}
	if _, why := suggest("c_proj", add); why == "" {
		t.Fatal("a name the local thread has was suggested again")
	}
	id, why := suggest("c_ssh_a", add)
	if why != "" {
		t.Fatalf("refused: %s", why)
	}
	v, err := app.DecideProposal(ctx, id, "accept", nil)
	if err != nil || v.Machine != "ssh:st_a" {
		t.Fatalf("accept: %+v %v", v, err)
	}
	if m, err := app.repo.Get(ctx, v.AcceptedID); err != nil || m.Machine().String() != "ssh:st_a" {
		t.Fatalf("accepted memory: %v %v", m, err)
	}
	if _, why := suggest("c_ssh_b", suggestion{Op: "stale", Scope: "global", Name: "root", Reason: "moved"}); why == "" {
		t.Fatal("a thread suggested a change to another machine's memory")
	}
}

// Removing a machine forgets what was known about it and nothing else; the
// owner can still find and restore it.
func TestForgetMachine(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	for _, conv := range []string{"c_proj", "c_ssh_a", "c_ssh_b"} {
		if _, err := app.Save(ctx, conv, SaveInput{Name: "root", Type: "project", Description: "d", Body: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := app.place(ctx, "c_ssh_a")
	if err != nil {
		t.Fatal(err)
	}
	prop, why := app.suggest(ctx, p, map[string]string{"m_1": "port 8080"}, suggestion{Op: "add", Type: "project", Name: "port", Description: "d", Body: "8080", Evidence: "port 8080"})
	if prop == nil {
		t.Fatal(why)
	}
	if err := app.proposals.Add(ctx, prop); err != nil {
		t.Fatal(err)
	}
	if err := app.ForgetMachine(ctx, "st_a"); err != nil {
		t.Fatal(err)
	}
	if n, _ := app.proposals.CountPending(ctx); n != 0 {
		t.Fatalf("%d suggestions still wait", n)
	}
	gone, total, err := app.List(ctx, Filter{Status: "archived", Machine: "ssh:st_a"})
	if err != nil || total != 1 || gone[0].Reason != machineGone {
		t.Fatalf("forgotten: %+v %v", gone, err)
	}
	if _, total, _ := app.List(ctx, Filter{}); total != 2 {
		t.Fatalf("%d memories left, want the other two", total)
	}
	if v, err := app.Act(ctx, gone[0].ID, "restore", ""); err != nil || v.Status != "active" || v.Machine != "ssh:st_a" {
		t.Fatalf("restore: %+v %v", v, err)
	}
}

// The owner's page filters by machine and writes to one; without one a new
// memory takes its type's machine.
func TestOwnerPicksAMachine(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	for _, c := range []struct{ name, typ, machine, want string }{
		{"a", "project", "", "local"}, {"b", "user", "", "shared"}, {"c", "user", "ssh:st_a", "ssh:st_a"}, {"a", "project", "ssh:st_a", "ssh:st_a"},
	} {
		v, err := app.Create(ctx, OwnerInput{Name: c.name, Type: c.typ, Machine: c.machine, Description: "d", Body: "b"})
		if err != nil || v.Machine != c.want {
			t.Fatalf("%+v: %+v %v", c, v, err)
		}
		if v, err = app.Update(ctx, v.ID, OwnerInput{Type: "feedback", Machine: "local", Description: "d2", Body: "b"}); err != nil || v.Machine != c.want {
			t.Fatalf("an edit moved %+v: %+v %v", c, v, err)
		}
	}
	if _, err := app.Create(ctx, OwnerInput{Name: "a", Type: "project", Machine: "ssh:st_a", Description: "d", Body: "b"}); code(err) != 409 {
		t.Fatalf("taken name on a machine: %v", err)
	}
	if _, total, err := app.List(ctx, Filter{Machine: "ssh:st_a"}); err != nil || total != 2 {
		t.Fatalf("machine filter: %d %v", total, err)
	}
	if _, _, err := app.List(ctx, Filter{Machine: "vps"}); code(err) != 400 {
		t.Fatalf("unknown machine: %v", err)
	}
	if hits, _, err := app.repo.List(ctx, drepo.MemoryFilter{Machines: []valueobject.MemoryMachine{valueobject.SharedMemoryMachine()}, Types: []enum.MemoryType{enum.MemoryTypeFeedback}}); err != nil || len(hits) != 1 {
		t.Fatalf("shared: %d %v", len(hits), err)
	}
}

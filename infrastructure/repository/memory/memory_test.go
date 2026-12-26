package repomemory

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func memory(t *testing.T, scope valueobject.MemoryScope, typ enum.MemoryType, name, desc, body string, now time.Time) *aggregate.Memory {
	t.Helper()
	m, err := aggregate.NewMemory("", scope, valueobject.SharedMemoryMachine(), typ, name, desc, body, enum.MemorySourceAgent, "c_1", now)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func status(err error) int {
	if ae, ok := errors.AsType[*apperror.AppError](err); ok {
		return ae.StatusCode()
	}
	return 0
}

func TestSaveFindAndUniqueLiveName(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	global := valueobject.GlobalMemoryScope()
	proj, _ := valueobject.ProjectMemoryScope("p_1")
	m := memory(t, global, enum.MemoryTypeFeedback, "terse-replies", "Owner wants short answers", "Keep replies short.\n\n**Why:** reads on phone.", now)
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	got, err := r.FindByName(ctx, global, valueobject.SharedMemoryMachine(), "terse-replies")
	if err != nil || got.ID() != m.ID() || got.Body() != m.Body() || !got.VerifiedAt().Equal(now) || got.Status() != enum.MemoryStatusActive {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := r.FindByName(ctx, proj, valueobject.SharedMemoryMachine(), "terse-replies"); status(err) != 404 {
		t.Fatalf("other scope: %v", err)
	}
	dup := memory(t, global, enum.MemoryTypeUser, "terse-replies", "d", "b", now)
	if err := r.Save(ctx, dup); status(err) != 409 {
		t.Fatalf("duplicate live name: %v", err)
	}
	// A forgotten memory frees its name.
	if err := m.Archive("wrong", now); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, dup); err != nil {
		t.Fatalf("name of an archived memory: %v", err)
	}
	if n, err := r.PurgeArchived(ctx, now.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if _, err := r.Get(ctx, m.ID()); status(err) != 404 {
		t.Fatalf("purged memory still there: %v", err)
	}
}

func TestListRanksAndFilters(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	global := valueobject.GlobalMemoryScope()
	room, _ := valueobject.RoomMemoryScope("c_9")
	for _, m := range []*aggregate.Memory{
		memory(t, global, enum.MemoryTypeProject, "deploy-target", "Production deploys go to the Hetzner box", "Deploy with make deploy; the box is hetzner-1.", now),
		memory(t, global, enum.MemoryTypeUser, "role", "Owner is a backend engineer", "Go and SQL daily; new to frontend.", now.Add(time.Minute)),
		memory(t, room, enum.MemoryTypeReference, "deploy-dashboard", "Grafana board for deploys", "https://grafana.example/d/deploy", now.Add(2*time.Minute)),
	} {
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	all, total, err := r.List(ctx, drepo.MemoryFilter{})
	if err != nil || len(all) != 3 || total != 3 || all[0].Memory.Name() != "deploy-dashboard" {
		t.Fatalf("newest first: %v total %d, %v", names(all), total, err)
	}
	hits, _, err := r.List(ctx, drepo.MemoryFilter{Query: "how do we deploy?"})
	if err != nil || len(hits) != 2 || hits[0].Score <= 0 || hits[0].Score > 1 {
		t.Fatalf("search: %v %v", names(hits), err)
	}
	hits, _, err = r.List(ctx, drepo.MemoryFilter{Query: "deploy", Scopes: []valueobject.MemoryScope{global}})
	if err != nil || len(hits) != 1 || hits[0].Memory.Name() != "deploy-target" {
		t.Fatalf("scoped search: %v %v", names(hits), err)
	}
	hits, total, err = r.List(ctx, drepo.MemoryFilter{Scopes: []valueobject.MemoryScope{}})
	if err != nil || len(hits) != 0 || total != 0 {
		t.Fatalf("an explicitly empty scope list must match none, not all: %v total %d, %v", names(hits), total, err)
	}
	hits, _, err = r.List(ctx, drepo.MemoryFilter{Types: []enum.MemoryType{enum.MemoryTypeUser}})
	if err != nil || len(hits) != 1 {
		t.Fatalf("typed: %v %v", names(hits), err)
	}
	if hits, _, err := r.List(ctx, drepo.MemoryFilter{Query: `") OR * NEAR( "hetzner`}); err != nil || len(hits) != 1 {
		t.Fatalf("fts syntax in a query must be inert: %v %v", names(hits), err)
	}
	if n, err := r.DeleteScope(ctx, room); err != nil || n != 1 {
		t.Fatalf("delete scope = %d, %v", n, err)
	}
}

func TestUpdateRewritesOnlyExistingRows(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	global := valueobject.GlobalMemoryScope()
	m := memory(t, global, enum.MemoryTypeUser, "editor", "Owner uses Helix", "b", now)
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := r.SetEmbedding(ctx, m.ID(), "e1", []float32{1, 0}); err != nil {
		t.Fatal(err)
	}
	// A lifecycle write keeps the embedding.
	m.Recalled(now.Add(time.Minute))
	if err := r.Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Embeddings(ctx, "e1", nil, nil); len(got[m.ID()]) != 2 {
		t.Fatal("a recall dropped the embedding")
	}
	// A text rewrite drops it.
	_ = m.Revise("Owner uses Neovim", "b", enum.MemorySourceOwner, "", now.Add(2*time.Minute))
	if err := r.Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Embeddings(ctx, "e1", nil, nil); len(got) != 0 {
		t.Fatal("a rewrite kept the old embedding")
	}
	// A gone row is not found — Update cannot resurrect what a reset removed.
	if err := r.Delete(ctx, m.ID()); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(ctx, m); status(err) != 404 {
		t.Fatalf("update of a deleted row: %v", err)
	}
	if _, err := r.Get(ctx, m.ID()); status(err) != 404 {
		t.Fatalf("update resurrected the row: %v", err)
	}
}

func TestEmbeddingsFollowText(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	m := memory(t, valueobject.GlobalMemoryScope(), enum.MemoryTypeUser, "tz", "Owner is in Jakarta", "UTC+7", now)
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := r.SetEmbedding(ctx, m.ID(), "e1", []float32{0.5, -1, 3}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Embeddings(ctx, "e1", nil, nil)
	if err != nil || len(got[m.ID()]) != 3 || got[m.ID()][1] != -1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err = r.Embeddings(ctx, "e1", []valueobject.MemoryScope{valueobject.GlobalMemoryScope()}, nil); err != nil || len(got) != 1 {
		t.Fatalf("scoped embeddings = %v, %v", got, err)
	}
	if got, err = r.Embeddings(ctx, "e1", []valueobject.MemoryScope{}, nil); err != nil || len(got) != 0 {
		t.Fatalf("an explicitly empty embedding scope list must match none, not all: %v, %v", got, err)
	}
	if got, _ := r.Embeddings(ctx, "other-model", nil, nil); len(got) != 0 {
		t.Fatalf("another model's vectors: %v", got)
	}
	m.Recalled(now)
	_ = r.Save(ctx, m)
	if got, _ := r.Embeddings(ctx, "e1", nil, nil); len(got) != 1 {
		t.Fatal("a recall dropped the embedding")
	}
	_ = m.Revise("Owner is in Bali", "UTC+8", enum.MemorySourceOwner, "", now)
	_ = r.Save(ctx, m)
	if got, _ := r.Embeddings(ctx, "e1", nil, nil); len(got) != 0 {
		t.Fatal("a rewrite kept the old embedding")
	}
}

func names(hits []drepo.MemoryHit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Memory.Name())
	}
	return out
}

// seedPages writes n global memories named prefix-%05d, each a millisecond
// newer than the last, so list order is their index descending.
func seedPages(t *testing.T, r *Repository, n int, prefix string) {
	t.Helper()
	ctx := context.Background()
	base := time.UnixMilli(1_800_000_000_000)
	for i := range n {
		m := memory(t, valueobject.GlobalMemoryScope(), enum.MemoryTypeUser,
			fmt.Sprintf("%s-%05d", prefix, i), "desc", "body", base.Add(time.Duration(i)*time.Millisecond))
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
}

// M1–M3, M5: pages run past the old read budget, total counts every
// match, and walking the pages covers each row exactly once.
func TestListPagesEveryRow(t *testing.T) {
	r, ctx := open(t), context.Background()
	seedPages(t, r, 5000, "paged")

	hits, total, err := r.List(ctx, drepo.MemoryFilter{Limit: 100})
	if err != nil || len(hits) != 100 || total != 5000 {
		t.Fatalf("first page: %d rows total %d, %v", len(hits), total, err)
	}
	if hits[0].Memory.Name() != "paged-04999" {
		t.Fatalf("newest first: %s", hits[0].Memory.Name())
	}

	// The rows past the old ceiling are reachable and disjoint.
	deep, total, err := r.List(ctx, drepo.MemoryFilter{Limit: 100, Offset: 1000})
	if err != nil || len(deep) != 100 || total != 5000 {
		t.Fatalf("offset 1000: %d rows total %d, %v", len(deep), total, err)
	}
	if deep[0].Memory.Name() == hits[0].Memory.Name() {
		t.Fatal("offset 1000 repeated the first page")
	}

	tail, _, err := r.List(ctx, drepo.MemoryFilter{Limit: 100, Offset: 4900})
	if err != nil || len(tail) != 100 || tail[0].Memory.Name() != "paged-00099" {
		t.Fatalf("offset 4900: %d rows, %v", len(tail), err)
	}
	empty, total, err := r.List(ctx, drepo.MemoryFilter{Limit: 100, Offset: 5000})
	if err != nil || len(empty) != 0 || total != 5000 {
		t.Fatalf("offset 5000: %d rows total %d, %v", len(empty), total, err)
	}

	seen := map[string]bool{}
	for offset := 0; ; offset += 200 {
		page, _, err := r.List(ctx, drepo.MemoryFilter{Limit: 200, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range page {
			if seen[h.Memory.Name()] {
				t.Fatalf("row %s on two pages", h.Memory.Name())
			}
			seen[h.Memory.Name()] = true
		}
		if len(page) == 0 {
			break
		}
	}
	if len(seen) != 5000 {
		t.Fatalf("pages covered %d of 5000 rows", len(seen))
	}
}

// M4: the count is every matching row, not the first thousand.
func TestListCountMatchesEveryRow(t *testing.T) {
	r, ctx := open(t), context.Background()
	base := time.UnixMilli(1_800_000_000_000)
	for i := range 1500 {
		m := memory(t, valueobject.GlobalMemoryScope(), enum.MemoryTypeUser,
			fmt.Sprintf("needle-%04d", i), "desc", "body", base.Add(time.Duration(i)*time.Millisecond))
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 300 {
		m := memory(t, valueobject.GlobalMemoryScope(), enum.MemoryTypeUser,
			fmt.Sprintf("hay-%04d", i), "desc", "body", base.Add(time.Duration(2000+i)*time.Millisecond))
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	hits, total, err := r.List(ctx, drepo.MemoryFilter{Query: "needle", Limit: 100})
	if err != nil || len(hits) != 100 || total != 1500 {
		t.Fatalf("search page: %d rows total %d, %v", len(hits), total, err)
	}
	deep, _, err := r.List(ctx, drepo.MemoryFilter{Query: "needle", Limit: 100, Offset: 1400})
	if err != nil || len(deep) != 100 {
		t.Fatalf("search offset 1400: %d rows, %v", len(deep), err)
	}
}

// M6: equal bm25 scores order by seq DESC, so pages never repeat or skip.
func TestListBreaksBm25Ties(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	// Identical searchable text in different scopes: same bm25, unique
	// names not needed since the live-name index is per scope.
	for i := range 12 {
		scope, err := valueobject.RoomMemoryScope(fmt.Sprintf("t%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		m := memory(t, scope, enum.MemoryTypeUser, "samename", "samedesc", "samebody", now)
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	var order []string
	for offset := 0; offset < 12; offset += 5 {
		page, total, err := r.List(ctx, drepo.MemoryFilter{Query: "samename", Limit: 5, Offset: offset})
		if err != nil || total != 12 {
			t.Fatalf("offset %d: total %d, %v", offset, total, err)
		}
		for _, h := range page {
			order = append(order, h.Memory.Scope().String())
		}
	}
	want := []string{"room:t11", "room:t10", "room:t09", "room:t08", "room:t07",
		"room:t06", "room:t05", "room:t04", "room:t03", "room:t02", "room:t01", "room:t00"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("tie order %v, want seq DESC %v", order, want)
	}
}

// A persisted write announces itself once through OnChange — the id and
// whether it was a delete — while a refused write announces nothing. Bulk
// writes announce broadly (empty id), and only when rows actually moved.
func TestChangeNotices(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	global := valueobject.GlobalMemoryScope()
	proj, _ := valueobject.ProjectMemoryScope("p_1")
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	r.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	m := memory(t, global, enum.MemoryTypeUser, "editor", "Owner uses Helix", "b", now)
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	// A refused save — the live name is taken — says nothing.
	dup := memory(t, global, enum.MemoryTypeUser, "editor", "d", "b", now)
	if err := r.Save(ctx, dup); status(err) != 409 {
		t.Fatalf("duplicate: %v", err)
	}
	m.Recalled(now.Add(time.Minute))
	if err := r.Update(ctx, m); err != nil {
		t.Fatal(err)
	}
	// An update of a gone row announces nothing.
	gone := memory(t, proj, enum.MemoryTypeUser, "gone", "d", "b", now)
	if err := r.Update(ctx, gone); status(err) != 404 {
		t.Fatalf("missing update: %v", err)
	}
	if err := r.Delete(ctx, "mem_missing"); status(err) != 404 {
		t.Fatalf("missing delete: %v", err)
	}
	// Embeddings are not display state: no notice.
	if err := r.SetEmbedding(ctx, m.ID(), "e1", []float32{1}); err != nil {
		t.Fatal(err)
	}
	if n, err := r.DeleteScope(ctx, proj); err != nil || n != 0 {
		t.Fatalf("empty scope delete = %d, %v", n, err)
	}
	if len(got) != 2 || got[0] != (notice{m.ID(), false}) || got[1] != (notice{m.ID(), false}) {
		t.Fatalf("notices = %+v", got)
	}
	if err := r.Delete(ctx, m.ID()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != (notice{m.ID(), true}) {
		t.Fatalf("delete notice = %+v", got)
	}

	// A scope sweep and an archive purge announce broadly — once each,
	// and a second sweep over nothing announces nothing.
	p1 := memory(t, proj, enum.MemoryTypeProject, "one", "d", "b", now)
	p2 := memory(t, proj, enum.MemoryTypeProject, "two", "d", "b", now)
	for _, mm := range []*aggregate.Memory{p1, p2} {
		if err := r.Save(ctx, mm); err != nil {
			t.Fatal(err)
		}
	}
	got = nil
	if n, err := r.DeleteScope(ctx, proj); err != nil || n != 2 {
		t.Fatalf("scope delete = %d, %v", n, err)
	}
	if len(got) != 1 || got[0] != (notice{"", false}) {
		t.Fatalf("scope notices = %+v", got)
	}
	arch := memory(t, global, enum.MemoryTypeProject, "old", "d", "b", now)
	if err := arch.Archive("wrong", now); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, arch); err != nil {
		t.Fatal(err)
	}
	got = nil
	if n, err := r.PurgeArchived(ctx, now.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if len(got) != 1 || got[0] != (notice{"", false}) {
		t.Fatalf("purge notices = %+v", got)
	}
	if n, err := r.PurgeArchived(ctx, now.Add(time.Second)); err != nil || n != 0 {
		t.Fatalf("second purge = %d, %v", n, err)
	}
	if len(got) != 1 {
		t.Fatalf("empty purge noticed: %+v", got)
	}

	// A reset announces once, after the commit, and only when it removed
	// something.
	keep := memory(t, global, enum.MemoryTypeUser, "keep", "d", "b", now)
	if err := r.Save(ctx, keep); err != nil {
		t.Fatal(err)
	}
	got = nil
	if _, err := r.Reset(ctx, &global); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (notice{"", false}) {
		t.Fatalf("reset notices = %+v", got)
	}
	got = nil
	if _, err := r.Reset(ctx, &global); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("empty reset noticed: %+v", got)
	}
}

// Every read narrows by machine the same way: names, pages with their
// totals, full text, and vectors.
func TestMachinesKeepTheirMemoriesApart(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	now := time.UnixMilli(1_790_000_000_000)
	a, _ := valueobject.SSHMemoryMachine("st_a")
	local, shared := valueobject.LocalMemoryMachine(), valueobject.SharedMemoryMachine()
	ids := map[valueobject.MemoryMachine]string{}
	for _, mc := range []valueobject.MemoryMachine{local, shared, a} {
		m, err := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), mc, enum.MemoryTypeProject, "nginx", "where nginx lives", "on "+mc.String(), enum.MemorySourceAgent, "c_1", now)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Save(ctx, m); err != nil {
			t.Fatalf("%s: %v", mc, err)
		}
		if err := r.SetEmbedding(ctx, m.ID(), "e1", []float32{1}); err != nil {
			t.Fatal(err)
		}
		ids[mc] = m.ID()
	}
	twin, _ := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), a, enum.MemoryTypeUser, "nginx", "d", "b", enum.MemorySourceAgent, "c_1", now)
	if err := r.Save(ctx, twin); status(err) != 409 {
		t.Fatalf("a second live name on one machine: %v", err)
	}
	for mc, id := range ids {
		m, err := r.FindByName(ctx, valueobject.GlobalMemoryScope(), mc, "nginx")
		if err != nil || m.ID() != id || m.Machine() != mc {
			t.Fatalf("%s by name: %v %v", mc, m, err)
		}
		for _, q := range []string{"", "nginx"} {
			hits, total, err := r.List(ctx, drepo.MemoryFilter{Machines: []valueobject.MemoryMachine{mc}, Query: q})
			if err != nil || total != 1 || len(hits) != 1 || hits[0].Memory.ID() != id {
				t.Fatalf("%s list %q: %d %v", mc, q, total, err)
			}
		}
	}
	vecs, err := r.Embeddings(ctx, "e1", nil, valueobject.MemoryMachines(a))
	if err != nil || len(vecs) != 2 || vecs[ids[local]] != nil {
		t.Fatalf("vectors for the SSH machine: %v %v", vecs, err)
	}
	if _, total, err := r.List(ctx, drepo.MemoryFilter{}); err != nil || total != 3 {
		t.Fatalf("no machine named lists %d %v", total, err)
	}
}

package appmemory

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

type rooms map[string]string // conversation → project; "off" keeps memory out

// testProjects answers every project with both memory gates on unless gates
// overrides one. The owner-reset tests use the real repository; the memory
// reach tests only need the project aggregate's gate decision.
type testProjects struct {
	drepo.Project
	gates map[string][2]bool
	local map[string]bool
}

func (r testProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	p, err := aggregate.NewProject(id, id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		return nil, err
	}
	if gates, ok := r.gates[id]; ok {
		p.SetMemoryGlobalEnabled(gates[0])
		p.SetMemoryProjectEnabled(gates[1])
	}
	if r.local[id] {
		p.SetLocalModelsOnly(true)
	}
	return p, nil
}

// missingProjects models the short window after a project row is deleted
// while a room still carries its binding.
type missingProjects struct{ drepo.Project }

func (missingProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	return nil, apperror.NewNotFoundError("project "+id, nil)
}

func (r rooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	p, ok := r[id]
	if !ok {
		return drepo.ConversationInfo{}, apperror.New(404, "conversation not found", nil)
	}
	if p == "off" {
		return drepo.ConversationInfo{ID: id, MemoryOff: true}, nil
	}
	if strings.HasPrefix(p, "sandboxed") {
		info := drepo.ConversationInfo{ID: id, Marks: valueobject.RoomMarks{Sandboxed: true}}
		if proj, cut := strings.CutPrefix(p, "sandboxed:"); cut {
			info.ProjectID = proj
		}
		return info, nil
	}
	// "@st_a" is a thread with no project whose tools run on SSH machine st_a.
	if project, target, remote := strings.Cut(p, "@"); remote {
		return drepo.ConversationInfo{ID: id, ProjectID: project, Environment: enum.EnvironmentSSH, EnvironmentTargetID: target}, nil
	}
	return drepo.ConversationInfo{ID: id, ProjectID: p, Environment: enum.EnvironmentLocal}, nil
}

func (r rooms) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	return nil, nil
}

func (r rooms) UpdatedSince(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

// embedder maps each text onto a 2-d vector by keyword: "deploy" texts
// point one way, everything else the other.
type embedder struct{ calls int }

type failingEmbedder struct{ calls int }

func (e *failingEmbedder) Embed(context.Context, []string, dservice.EmbedPurpose) ([][]float32, string, error) {
	e.calls++
	return nil, "", errors.New("embedding unavailable")
}

func (e *embedder) Embed(_ context.Context, texts []string, _ dservice.EmbedPurpose) ([][]float32, string, error) {
	e.calls++
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if strings.Contains(strings.ToLower(t), "deploy") || strings.Contains(strings.ToLower(t), "ship") {
			out[i] = []float32{1, 0.05}
		} else {
			out[i] = []float32{0.05, 1}
		}
	}
	return out, "p/e", nil
}

func setup(t *testing.T, emb dservice.Embedder) (*App, *time.Time, *bool) {
	t.Helper()
	return setupWithProjects(t, emb, testProjects{})
}

func setupWithProjects(t *testing.T, emb dservice.Embedder, projects drepo.Project) (*App, *time.Time, *bool) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	on := true
	mode := "suggest"
	app := New(Deps{
		Memories: repomemory.New(db), Proposals: repomemory.NewProposals(db),
		Projects: projects, Rooms: rooms{"c_web": "", "c_proj": "p_1", "c_other": "p_2", "c_off": "off", "c_sbx": "sandboxed", "c_ssh_a": "@st_a", "c_ssh_b": "@st_b"}, Embed: emb, Redact: redact.String,
		Enabled: func() bool { return on }, Consolidation: func() string { return mode },
	})
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	app.now = func() time.Time { return now }
	return app, &now, &on
}

func code(err error) int {
	if ae, ok := errors.AsType[*apperror.AppError](err); ok {
		return ae.StatusCode()
	}
	return 0
}

func TestSaveRewritesByNameAndScopesByType(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	first, err := app.Save(ctx, "c_proj", SaveInput{Name: "terse", Type: "feedback", Description: "Owner wants short replies", Body: "Keep it short."})
	if err != nil || !first.Created || first.Memory.Scope != "global" {
		t.Fatalf("feedback defaults to global: %+v %v", first, err)
	}
	res, err := app.Save(ctx, "c_proj", SaveInput{Name: "db", Type: "project", Description: "Postgres 17 is the store", Body: "Chosen for JSONB."})
	if err != nil || res.Memory.Scope != "project:p_1" {
		t.Fatalf("project defaults to the thread's project: %+v %v", res, err)
	}
	res, err = app.Save(ctx, "c_web", SaveInput{Name: "db2", Type: "project", Description: "d", Body: "b"})
	if err != nil || res.Memory.Scope != "global" {
		t.Fatalf("project with no project goes global: %+v %v", res, err)
	}
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "x", Type: "project", Scope: "project", Description: "d", Body: "b"}); code(err) != 400 {
		t.Fatalf("project scope without a project: %v", err)
	}
	again, err := app.Save(ctx, "c_proj", SaveInput{Name: "terse", Type: "feedback", Description: "Owner wants short replies, no headers", Body: "Short, no headings."})
	if err != nil || again.Created || again.Memory.ID != first.Memory.ID || again.Memory.Body != "Short, no headings." {
		t.Fatalf("same name rewrites: %+v %v", again, err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "key", Type: "reference", Description: "API key", Body: "the key is sk-abcdefghijklmnop"}); code(err) != 400 {
		t.Fatalf("credential saved: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "Bad Name", Type: "user", Description: "d", Body: "b"}); code(err) != 400 {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := app.Save(ctx, "c_missing", SaveInput{Name: "a", Type: "user", Description: "d", Body: "b"}); code(err) != 404 {
		t.Fatalf("unknown thread: %v", err)
	}
}

// A thread sees global memory, its project's, and its own — never another
// project's or another thread's.
func TestVisibilityAndIndex(t *testing.T) {
	app, now, on := setup(t, nil)
	ctx := context.Background()
	must := func(conv string, in SaveInput) {
		t.Helper()
		if _, err := app.Save(ctx, conv, in); err != nil {
			t.Fatal(err)
		}
	}
	must("c_proj", SaveInput{Name: "who", Type: "user", Description: "Owner is a Go backend engineer", Body: "b"})
	must("c_proj", SaveInput{Name: "stack", Type: "project", Description: "Service runs on Postgres", Body: "b"})
	must("c_other", SaveInput{Name: "other-stack", Type: "project", Description: "Other project uses Mongo", Body: "b"})
	must("c_other", SaveInput{Name: "note", Type: "project", Scope: "thread", Description: "Thread-only note", Body: "b"})

	idx, err := app.Index(ctx, "c_proj")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"who [global]", "stack [project]", "## user", "## project"} {
		if !strings.Contains(idx, want) {
			t.Errorf("index lacks %q:\n%s", want, idx)
		}
	}
	for _, leak := range []string{"other-stack", "note"} {
		if strings.Contains(idx, leak) {
			t.Errorf("index leaks %q:\n%s", leak, idx)
		}
	}
	if strings.Index(idx, "## user") > strings.Index(idx, "## project") {
		t.Errorf("user memories come before project ones:\n%s", idx)
	}
	if _, err := app.Recall(ctx, "c_proj", RecallInput{Names: []string{"other-stack"}}); err != nil {
		t.Fatal(err)
	} else if res, _ := app.Recall(ctx, "c_proj", RecallInput{Names: []string{"other-stack"}}); len(res.Missing) != 1 {
		t.Fatalf("another project's memory recalled: %+v", res)
	}

	// A project memory ages: past 15 days "aging", past 30 "STALE".
	*now = now.Add(16 * 24 * time.Hour)
	if idx, _ := app.Index(ctx, "c_proj"); !strings.Contains(idx, "Service runs on Postgres · aging") || strings.Contains(idx, "engineer · aging") {
		t.Fatalf("aging:\n%s", idx)
	}
	*now = now.Add(15 * 24 * time.Hour)
	if idx, _ := app.Index(ctx, "c_proj"); !strings.Contains(idx, "Postgres · STALE") {
		t.Fatalf("stale:\n%s", idx)
	}
	if _, err := app.Mark(ctx, "c_proj", "stack", "", "", "verified", ""); err != nil {
		t.Fatal(err)
	}
	if idx, _ := app.Index(ctx, "c_proj"); strings.Contains(idx, "Postgres · ") {
		t.Fatalf("verified memory still flagged:\n%s", idx)
	}

	*on = false
	if idx, err := app.Index(ctx, "c_proj"); err != nil || idx != "" {
		t.Fatalf("memory off still indexes: %q %v", idx, err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "z", Type: "user", Description: "d", Body: "b"}); code(err) != 409 {
		t.Fatalf("memory off still saves: %v", err)
	}
}

// Project memory gates are read live on every memory entry point. Existing
// memories stay stored for the owner, but while a gate is off the project's
// threads cannot read, write, mark, or forget that scope; thread memory is
// outside these two gates.
func TestProjectMemoryGatesBlockDisabledScopes(t *testing.T) {
	gates := map[string][2]bool{"p_1": {true, true}}
	app, _, _ := setupWithProjects(t, nil, testProjects{gates: gates})
	ctx := context.Background()
	mustSave := func(in SaveInput) {
		t.Helper()
		if _, err := app.Save(ctx, "c_proj", in); err != nil {
			t.Fatal(err)
		}
	}
	mustSave(SaveInput{Name: "who", Type: "feedback", Description: "Owner wants short replies", Body: "b"})
	mustSave(SaveInput{Name: "stack", Type: "project", Description: "Service runs on Postgres", Body: "b"})
	mustSave(SaveInput{Name: "note", Type: "project", Scope: "thread", Description: "Thread-only note", Body: "b"})

	gates["p_1"] = [2]bool{false, false}
	idx, err := app.Index(ctx, "c_proj")
	if err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{"who [global]", "stack [project]"} {
		if strings.Contains(idx, blocked) {
			t.Errorf("disabled scope still indexed %q:\n%s", blocked, idx)
		}
	}
	if !strings.Contains(idx, "note [thread]") {
		t.Errorf("thread memory lost with project gates:\n%s", idx)
	}
	for _, name := range []string{"who", "stack"} {
		res, err := app.Recall(ctx, "c_proj", RecallInput{Names: []string{name}})
		if err != nil || len(res.Missing) != 1 || len(res.Memories) != 0 {
			t.Fatalf("disabled memory %q recall = %+v, %v", name, res, err)
		}
	}
	if res, err := app.Recall(ctx, "c_proj", RecallInput{Query: "Postgres short replies"}); err != nil || len(res.Memories) != 0 {
		t.Fatalf("disabled scopes still searched: %+v, %v", res, err)
	}

	for _, in := range []SaveInput{
		{Name: "who", Type: "feedback", Description: "d", Body: "b"},
		{Name: "who", Type: "feedback", Scope: "global", Description: "d", Body: "b"},
		{Name: "stack", Type: "project", Description: "d", Body: "b"},
		{Name: "stack", Type: "project", Scope: "project", Description: "d", Body: "b"},
		{Name: "new-global", Type: "feedback", Description: "d", Body: "b"},
		{Name: "new-global-explicit", Type: "feedback", Scope: "global", Description: "d", Body: "b"},
		{Name: "new-project", Type: "project", Description: "d", Body: "b"},
		{Name: "new-project-explicit", Type: "project", Scope: "project", Description: "d", Body: "b"},
		{Name: "new-project-ref", Type: "reference", Description: "d", Body: "b"},
		{Name: "new-project-ref-explicit", Type: "reference", Scope: "project", Description: "d", Body: "b"},
	} {
		if _, err := app.Save(ctx, "c_proj", in); code(err) != 409 {
			t.Fatalf("save %+v reached a disabled scope: %v", in, err)
		}
	}
	for _, name := range []string{"who", "stack"} {
		if _, err := app.Mark(ctx, "c_proj", name, "", "", "verified", ""); code(err) != 404 {
			t.Fatalf("default mark reached disabled memory %q: %v", name, err)
		}
		if _, err := app.Forget(ctx, "c_proj", name, "", "", "test"); code(err) != 404 {
			t.Fatalf("default forget reached disabled memory %q: %v", name, err)
		}
	}
	for _, scope := range []string{"global", "project"} {
		if _, err := app.Recall(ctx, "c_proj", RecallInput{Names: []string{"who"}, Scope: scope}); code(err) != 409 {
			t.Fatalf("explicit recall in disabled %s = %v, want 409", scope, err)
		}
		if _, err := app.Recall(ctx, "c_proj", RecallInput{Query: "Postgres", Scope: scope}); code(err) != 409 {
			t.Fatalf("scoped search in disabled %s = %v, want 409", scope, err)
		}
		if _, err := app.Mark(ctx, "c_proj", "who", scope, "", "verified", ""); code(err) != 409 {
			t.Fatalf("mark in disabled %s = %v, want 409", scope, err)
		}
		if _, err := app.Forget(ctx, "c_proj", "who", scope, "", "test"); code(err) != 409 {
			t.Fatalf("forget in disabled %s = %v, want 409", scope, err)
		}
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "thread-note", Type: "project", Scope: "thread", Description: "d", Body: "b"}); err != nil {
		t.Fatalf("thread memory blocked with project gates: %v", err)
	}
	if list, total, err := app.List(ctx, Filter{}); err != nil || total != 4 || len(list) != 4 {
		t.Fatalf("owner-facing memory list changed by agent gates: total %d list %+v err %v", total, list, err)
	}

	gates["p_1"] = [2]bool{true, true}
	res, err := app.Recall(ctx, "c_proj", RecallInput{Names: []string{"who", "stack"}})
	if err != nil || len(res.Memories) != 2 {
		t.Fatalf("memories did not return when gates reopened: %+v, %v", res, err)
	}
	res, err = app.Recall(ctx, "c_proj", RecallInput{Names: []string{"who"}, Scope: "global"})
	if err != nil || len(res.Memories) != 1 || res.Memories[0].Name != "who" {
		t.Fatalf("enabled scoped recall = %+v, %v", res, err)
	}
	if _, err := app.Recall(ctx, "c_proj", RecallInput{Scope: "global"}); code(err) != 400 {
		t.Fatalf("scope without names or query = %v, want 400", err)
	}
}

// A room can briefly still name a project whose row was deleted: project
// deletion releases rooms lazily. Memory treats it as outside any project
// instead of locking even global/thread memory behind the missing row.
func TestMissingProjectLeavesGlobalAndThreadMemoryReachable(t *testing.T) {
	app, _, _ := setupWithProjects(t, nil, missingProjects{})
	ctx := context.Background()
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "who", Type: "feedback", Description: "d", Body: "b"}); err != nil {
		t.Fatalf("global save blocked by missing project: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "note", Type: "project", Scope: "thread", Description: "d", Body: "b"}); err != nil {
		t.Fatalf("thread save blocked by missing project: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "stack", Type: "project", Scope: "project", Description: "d", Body: "b"}); code(err) != 400 {
		t.Fatalf("explicit project save without a project = %v, want 400", err)
	}
	idx, err := app.Index(ctx, "c_proj")
	if err != nil || !strings.Contains(idx, "who [global]") || !strings.Contains(idx, "note [thread]") {
		t.Fatalf("missing-project index = %q, %v", idx, err)
	}
}

// Each gate is independent: global memory can stay reachable while project
// memory is closed, and project memory can stay reachable while global is
// closed. A default save never retargets itself around a closed scope.
func TestProjectMemoryGatesAreIndependent(t *testing.T) {
	gates := map[string][2]bool{"p_1": {true, false}}
	app, _, _ := setupWithProjects(t, nil, testProjects{gates: gates})
	ctx := context.Background()
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "who", Type: "feedback", Description: "d", Body: "b"}); err != nil {
		t.Fatalf("global save blocked while global gate is on: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "stack", Type: "project", Description: "d", Body: "b"}); code(err) != 409 {
		t.Fatalf("project default save retargeted while project gate is off: %v", err)
	}
	idx, _ := app.Index(ctx, "c_proj")
	if !strings.Contains(idx, "who [global]") || strings.Contains(idx, "stack") {
		t.Fatalf("project-off index:\n%s", idx)
	}

	gates["p_1"] = [2]bool{false, true}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "stack", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatalf("project save blocked while project gate is on: %v", err)
	}
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "another", Type: "feedback", Description: "d", Body: "b"}); code(err) != 409 {
		t.Fatalf("global default save retargeted while global gate is off: %v", err)
	}
	idx, _ = app.Index(ctx, "c_proj")
	if strings.Contains(idx, "who [global]") || !strings.Contains(idx, "stack [project]") {
		t.Fatalf("global-off index:\n%s", idx)
	}
}

func TestMarkForgetRestorePurge(t *testing.T) {
	app, now, _ := setup(t, nil)
	ctx := context.Background()
	res, _ := app.Save(ctx, "c_web", SaveInput{Name: "editor", Type: "user", Description: "Owner uses Helix", Body: "b"})
	if _, err := app.Mark(ctx, "c_web", "editor", "", "", "stale", ""); code(err) != 400 {
		t.Fatalf("stale without a reason: %v", err)
	}
	v, err := app.Mark(ctx, "c_web", "editor", "", "", "stale", "owner mentioned switching to Zed")
	if err != nil || v.Status != "stale" || v.Freshness != "stale" {
		t.Fatalf("mark stale: %+v %v", v, err)
	}
	if idx, _ := app.Index(ctx, "c_web"); !strings.Contains(idx, "STALE: owner mentioned switching to Zed") {
		t.Fatalf("index:\n%s", idx)
	}
	if got, _ := app.Recall(ctx, "c_web", RecallInput{Query: "helix editor"}); len(got.Memories) != 0 {
		t.Fatalf("search returned a stale memory by default: %+v", got)
	}
	if got, _ := app.Recall(ctx, "c_web", RecallInput{Query: "helix editor", IncludeStale: true}); len(got.Memories) != 1 {
		t.Fatalf("include_stale: %+v", got)
	}
	if _, err := app.Forget(ctx, "c_web", "editor", "", "", "owner asked"); err != nil {
		t.Fatal(err)
	}
	if idx, _ := app.Index(ctx, "c_web"); strings.Contains(idx, "editor") {
		t.Fatalf("forgotten memory indexed:\n%s", idx)
	}
	// The name is free again; restoring the old one then clashes.
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "editor", Type: "user", Description: "Owner uses Zed", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Act(ctx, res.Memory.ID, "restore", ""); code(err) != 409 {
		t.Fatalf("restore over a live name: %v", err)
	}
	*now = now.Add(31 * 24 * time.Hour)
	if n, err := app.Purge(ctx); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
}

func TestSaveSucceedsWhenEmbeddingFails(t *testing.T) {
	emb := &failingEmbedder{}
	app, _, _ := setup(t, emb)
	got, err := app.Save(context.Background(), "c_web", SaveInput{Name: "release-flow", Type: "project", Description: "Release steps", Body: "Tag then ship."})
	if err != nil || got.Memory.Name != "release-flow" {
		t.Fatalf("Save = %+v, %v", got, err)
	}
	if emb.calls != 2 {
		t.Fatalf("embedding calls = %d, want 2 (document and similar-search query)", emb.calls)
	}
}

// blockingEmbedder answers only when its context ends or after delay — a
// stand-in for an embedding endpoint that never answers in time.
type blockingEmbedder struct{ delay time.Duration }

func (e *blockingEmbedder) Embed(ctx context.Context, _ []string, _ dservice.EmbedPurpose) ([][]float32, string, error) {
	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case <-time.After(e.delay):
		return [][]float32{{1, 0}}, "p/e", nil
	}
}

// A dead embedding endpoint must not hold a save: the memory is durable
// before the enrichment runs, and the enrichment shares one budget.
func TestSaveBoundsEmbeddingWait(t *testing.T) {
	old := embedBudget
	embedBudget = 300 * time.Millisecond
	defer func() { embedBudget = old }()
	emb := &blockingEmbedder{delay: 2 * time.Second}
	app, _, _ := setup(t, emb)
	start := time.Now()
	got, err := app.Save(context.Background(), "c_web", SaveInput{Name: "dead-embed", Type: "project", Description: "d", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Save took %v with a dead embedding endpoint", elapsed)
	}
	if got.Memory.Name != "dead-embed" || !got.Created {
		t.Fatalf("save lost its memory: %+v", got)
	}
}

func TestRecallBlendsSemanticAndReportsSimilar(t *testing.T) {
	emb := &embedder{}
	app, _, _ := setup(t, emb)
	ctx := context.Background()
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "release-flow", Type: "project", Description: "How releases go out", Body: "Tag, then ship with make release."}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "cats", Type: "user", Description: "Owner has two cats", Body: "Named Mochi and Kopi."}); err != nil {
		t.Fatal(err)
	}
	// No shared words with "release-flow", but the same direction.
	res, err := app.Recall(ctx, "c_web", RecallInput{Query: "how do we deploy"})
	if err != nil || len(res.Memories) == 0 || res.Memories[0].Name != "release-flow" {
		t.Fatalf("semantic recall: %+v %v", res, err)
	}
	if res.Memories[0].Recalls != 1 {
		t.Fatalf("recall not counted: %+v", res.Memories[0])
	}
	saved, err := app.Save(ctx, "c_web", SaveInput{Name: "deploy-steps", Type: "project", Description: "Deploy steps", Body: "Ship with make release after tagging."})
	if err != nil || len(saved.Similar) == 0 || saved.Similar[0].Name != "release-flow" {
		t.Fatalf("overlap not reported: %+v %v", saved, err)
	}
	for _, s := range saved.Similar {
		if s.Name == "cats" {
			t.Fatalf("unrelated memory reported similar: %+v", saved.Similar)
		}
	}
	idx, err := app.Recall(ctx, "c_web", RecallInput{})
	if err != nil || !strings.Contains(idx.Index, "release-flow") {
		t.Fatalf("empty recall answers the index: %+v %v", idx, err)
	}
}

// Deleting a project can be undone, so its memories are archived, not
// dropped, and come back with it — but not ones forgotten before.
func TestProjectDeleteArchivesAndRestoreBringsBack(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()
	for _, n := range []string{"keep", "gone"} {
		if _, err := app.Save(ctx, "c_proj", SaveInput{Name: n, Type: "project", Description: "d " + n, Body: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Forget(ctx, "c_proj", "gone", "", "", "was wrong"); err != nil {
		t.Fatal(err)
	}
	if err := app.ForgetProject(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if idx, _ := app.Index(ctx, "c_proj"); strings.Contains(idx, "keep") {
		t.Fatalf("deleted project's memory indexed:\n%s", idx)
	}
	if err := app.RestoreProject(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	idx, _ := app.Index(ctx, "c_proj")
	if !strings.Contains(idx, "keep") || strings.Contains(idx, "gone") {
		t.Fatalf("restore:\n%s", idx)
	}
}

// A switched-on project's room cannot mark or forget a GLOBAL memory: the
// stale reason renders into the index line every thread's model reads, so
// its words would reach rooms outside the rule (ADR-0021).
func TestMarkForgetGlobalRefusedInLocalOnlyProject(t *testing.T) {
	app, _, _ := setupWithProjects(t, nil, testProjects{local: map[string]bool{"p_1": true}})
	ctx := context.Background()
	// Seed a global memory as an outside room would.
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "shared", Type: "user", Scope: "global", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"mark", func() error {
			_, err := app.Mark(ctx, "c_proj", "shared", "global", "", "stale", "reason text")
			return err
		}},
		{"forget", func() error { _, err := app.Forget(ctx, "c_proj", "shared", "global", "", "reason text"); return err }},
	} {
		if err := call.fn(); err == nil || !strings.Contains(err.Error(), "stay in the project") {
			t.Fatalf("%s on a global memory from a switched room: %v", call.name, err)
		}
	}
	// The same calls from an ordinary room still work.
	if _, err := app.Mark(ctx, "c_web", "shared", "global", "", "stale", "owner said so"); err != nil {
		t.Fatalf("outside room mark refused: %v", err)
	}
}

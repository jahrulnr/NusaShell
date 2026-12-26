package reporestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func openAppDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func openVault(t *testing.T) *reposecret.Store {
	t.Helper()
	v, err := reposecret.New(filepath.Join(t.TempDir(), "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return v
}

func mustProject(t *testing.T, repo *repoproject.Repository, id, name string, pinned bool) {
	t.Helper()
	p, err := aggregate.NewProject(id, name, []string{"/work/" + id}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetInstructions("instructions for " + id); err != nil {
		t.Fatal(err)
	}
	p.SetPinned(pinned)
	if err := repo.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func mustAutomation(t *testing.T, repo *repoautomation.Repository, id, name, prompt string, version int64) {
	t.Helper()
	a, err := aggregate.NewAutomation(id, name, prompt, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov-x", "model-x", ""); err != nil {
		t.Fatal(err)
	}
	sched, err := valueobject.NewCronSchedule("0 9 * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(sched, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	for range version {
		if err := repo.Update(context.Background(), a, a.UpdatedAt()); err != nil {
			t.Fatal(err)
		}
	}
}

func mustMCPServer(t *testing.T, repo *repomcpserver.Repository, id, name string, env map[string]string) {
	t.Helper()
	s, err := aggregate.NewMCPServer(id, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStdio("run-"+name, []string{"--serve"}, env); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

func mustMemory(t *testing.T, repo *repomemory.Repository, id, scopeKind, scopeID, name, desc, body string) {
	t.Helper()
	var scope valueobject.MemoryScope
	var err error
	if scopeKind == "global" {
		scope = valueobject.GlobalMemoryScope()
	} else {
		scope, err = valueobject.ProjectMemoryScope(scopeID)
		if err != nil {
			t.Fatal(err)
		}
	}
	m, err := aggregate.NewMemory(id, scope, valueobject.LocalMemoryMachine(), enum.MemoryTypeProject, name, desc, body, enum.MemorySourceOwner, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

func mustRun(t *testing.T, repo *repoautomation.Repository, automationID string) {
	t.Helper()
	run, err := entity.NewAutomationRun(automationID, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	run.Finish(enum.RunCompleted, "", time.Now())
	if err := repo.SaveRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMergeDomainsWholeSource exercises the SourceDB path: definitions
// come from the archive's database through the owning repositories'
// lists, and nothing the selection does not own — runs, proposals,
// embeddings, links, sessions — is read or written.
func TestMergeDomainsWholeSource(t *testing.T) {
	ctx := context.Background()
	srcDB := openAppDB(t)
	tgtDB := openAppDB(t)
	targetSecrets := openVault(t)

	// Source fixtures: two of each settings domain plus memories.
	srcProjects := repoproject.New(srcDB)
	mustProject(t, srcProjects, "p_s1", "source one", true)
	mustProject(t, srcProjects, "p_s2", "source two", false)
	srcAuto := repoautomation.New(srcDB)
	mustAutomation(t, srcAuto, "au_s1", "src auto", "source prompt", 2)
	mustAutomation(t, srcAuto, "au_s2", "src auto two", "source prompt two", 0)
	mustRun(t, srcAuto, "au_s1") // a source run must never be imported
	srcSecrets := openVault(t)
	srcMCP := repomcpserver.New(srcDB, srcSecrets)
	mustMCPServer(t, srcMCP, "mcp_s1", "srcserver", map[string]string{"API_KEY": "source-env-value"})
	srcChannel := repochannel.New(srcDB)
	if err := srcChannel.Put(ctx, "telegram", json.RawMessage(`{"enabled":true,"allowedUserIds":["11"]}`)); err != nil {
		t.Fatal(err)
	}
	if err := srcChannel.Put(ctx, "telegram.offset", json.RawMessage(`4242`)); err != nil {
		t.Fatal(err)
	}
	if err := srcChannel.Put(ctx, "whatsapp", json.RawMessage(`{"enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	srcMem := repomemory.New(srcDB)
	mustMemory(t, srcMem, "mem_s1", "global", "", "src-memory", "source description", "source body")
	mustMemory(t, srcMem, "mem_s2", "project", "p_s1", "src-project-memory", "project desc", "project body")

	// Target fixtures: target-only rows of every domain, a same-id
	// automation at a different version with a run, a same-id memory
	// carrying an embedding, and unrelated sentinels.
	tgtProjects := repoproject.New(tgtDB)
	mustProject(t, tgtProjects, "p_keep", "target only", false)
	tgtAuto := repoautomation.New(tgtDB)
	mustAutomation(t, tgtAuto, "au_s1", "target auto", "old prompt", 5)
	mustRun(t, tgtAuto, "au_s1")
	mustAutomation(t, tgtAuto, "au_keep", "target keep", "keep prompt", 0)
	mustRun(t, tgtAuto, "au_keep")
	tgtMCP := repomcpserver.New(tgtDB, targetSecrets)
	mustMCPServer(t, tgtMCP, "mcp_keep", "keepserver", map[string]string{"KEEP": "target-env"})
	if err := targetSecrets.Set(ctx, "mcp/mcp_s1", `{"env":{"API_KEY":"target-vault-value"}}`); err != nil {
		t.Fatal(err)
	}
	tgtChannel := repochannel.New(tgtDB)
	if err := tgtChannel.Put(ctx, "discord", json.RawMessage(`{"token":"target-doc"}`)); err != nil {
		t.Fatal(err)
	}
	tgtMem := repomemory.New(tgtDB)
	mustMemory(t, tgtMem, "mem_keep", "global", "", "keep-memory", "keep desc", "keep body")
	mustMemory(t, tgtMem, "mem_s1", "global", "", "target-memory-name", "old desc", "old body")
	if err := tgtMem.SetEmbedding(ctx, "mem_s1", "embed-model", []float32{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := tgtDB.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
		VALUES ('sentinel-hash', 'csrf', 1, 1, 4102444800)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tgtDB.ExecContext(ctx, `INSERT INTO memory_proposals
		(id, conversation_id, op, scope, name, evidence, status, created_at)
		VALUES ('prop_sentinel', 'conv_x', 'add', 'global', 'sentinel-memory', 'evidence', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	chatRef, err := valueobject.NewChatRef("whatsapp", "1555", "")
	if err != nil {
		t.Fatal(err)
	}
	link, err := aggregate.NewChannelLink(chatRef, "conv_link", "linked chat", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := tgtChannel.Save(ctx, link); err != nil {
		t.Fatal(err)
	}

	counts, err := MergeDomains(ctx, ExtendDomainInput{
		SourceDB: srcDB, TargetDB: tgtDB, TargetSecrets: targetSecrets,
		Settings: true, Memory: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCounts := map[string]int{
		"projects": 2, "automations": 2, "mcp_servers": 1, "channel_settings": 2, "memories": 2,
	}
	for k, want := range wantCounts {
		if counts[k] != want {
			t.Fatalf("counts[%q] = %d, want %d (all: %v)", k, counts[k], want, counts)
		}
	}

	// Projects: source rows merged, target-only kept.
	p1, err := tgtProjects.Get(ctx, "p_s1")
	if err != nil || p1.Name() != "source one" || !p1.Pinned() {
		t.Fatalf("merged project p_s1 = %+v, err %v", p1, err)
	}
	if _, err := tgtProjects.Get(ctx, "p_keep"); err != nil {
		t.Fatalf("target-only project lost: %v", err)
	}

	// Automations: same-id row took the source definition and version;
	// its run history and the target-only automation's run survived.
	a1, err := tgtAuto.Get(ctx, "au_s1")
	if err != nil {
		t.Fatal(err)
	}
	if a1.Prompt() != "source prompt" || a1.Version() != 2 {
		t.Fatalf("merged automation au_s1 prompt=%q version=%d, want source prompt version 2", a1.Prompt(), a1.Version())
	}
	if runs, err := tgtAuto.Runs(ctx, "au_s1", 10); err != nil || len(runs) != 1 {
		t.Fatalf("automation runs after merge = %d, err %v; want the target's 1 run preserved", len(runs), err)
	}
	if _, err := tgtAuto.Get(ctx, "au_keep"); err != nil {
		t.Fatalf("target-only automation lost: %v", err)
	}
	if runs, err := tgtAuto.Runs(ctx, "au_keep", 10); err != nil || len(runs) != 1 {
		t.Fatalf("target-only automation runs = %d, err %v", len(runs), err)
	}

	// MCP: the row merged metadata-only — the source vault was never
	// read — so the definition took the source's fields while the
	// target's vault values stayed associated and byte-identical.
	ms, err := repomcpserver.New(tgtDB, targetSecrets).Get(ctx, "mcp_s1")
	if err != nil {
		t.Fatal(err)
	}
	if ms.Name() != "srcserver" || ms.Command() != "run-srcserver" || ms.Env()["API_KEY"] != "target-vault-value" {
		t.Fatalf("merged MCP server = name %q cmd %q env %v; want srcserver metadata with target vault values", ms.Name(), ms.Command(), ms.Env())
	}
	rawVault, err := targetSecrets.Get(ctx, "mcp/mcp_s1")
	if err != nil || rawVault != `{"env":{"API_KEY":"target-vault-value"}}` {
		t.Fatalf("target vault entry changed: %q err %v", rawVault, err)
	}
	if mk, err := repomcpserver.New(tgtDB, targetSecrets).Get(ctx, "mcp_keep"); err != nil || mk.Env()["KEEP"] != "target-env" {
		t.Fatalf("target-only MCP server lost or vault touched: %v %+v", err, mk)
	}

	// Channel settings: source documents landed, the runtime cursor did
	// not, and the target-only channel document survived.
	tg, err := tgtChannel.Get(ctx, "telegram")
	if err != nil || string(tg) != `{"enabled":true,"allowedUserIds":["11"]}` {
		t.Fatalf("merged telegram settings = %s err %v", tg, err)
	}
	if _, err := tgtChannel.Get(ctx, "telegram.offset"); err == nil {
		t.Fatal("runtime key telegram.offset was imported")
	}
	if wa, err := tgtChannel.Get(ctx, "whatsapp"); err != nil || string(wa) != `{"enabled":false}` {
		t.Fatalf("merged whatsapp settings = %s err %v", wa, err)
	}
	if dc, err := tgtChannel.Get(ctx, "discord"); err != nil || string(dc) != `{"token":"target-doc"}` {
		t.Fatalf("target-only channel settings lost: %s err %v", dc, err)
	}

	// Memories: same-id overwrite dropped the stale embedding through
	// Save; target-only memory and both sentinels are untouched.
	m1, err := tgtMem.Get(ctx, "mem_s1")
	if err != nil || m1.Body() != "source body" || m1.Name() != "src-memory" {
		t.Fatalf("merged memory mem_s1 = %+v err %v", m1, err)
	}
	emb, err := tgtMem.Embeddings(ctx, "embed-model", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := emb["mem_s1"]; ok {
		t.Fatal("stale embedding survived a memory text merge")
	}
	if _, err := tgtMem.Get(ctx, "mem_s2"); err != nil {
		t.Fatalf("project-scoped memory not merged: %v", err)
	}
	if _, err := tgtMem.Get(ctx, "mem_keep"); err != nil {
		t.Fatalf("target-only memory lost: %v", err)
	}
	if n := countRows(t, tgtDB, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'sentinel-hash'`); n != 1 {
		t.Fatalf("session sentinel rows = %d, want 1", n)
	}
	if n := countRows(t, tgtDB, `SELECT COUNT(*) FROM memory_proposals WHERE id = 'prop_sentinel'`); n != 1 {
		t.Fatalf("proposal sentinel rows = %d, want 1", n)
	}
	if l, err := tgtChannel.Find(ctx, chatRef); err != nil || l.ConversationID() != "conv_link" {
		t.Fatalf("channel link sentinel lost: %v %+v", err, l)
	}
}

// TestMergeDomainsScopedDocuments exercises the SourceDB-nil path: the
// staged domains/*.json documents are decoded strictly and hydrated
// through the aggregates.
func TestMergeDomainsScopedDocuments(t *testing.T) {
	ctx := context.Background()
	tgtDB := openAppDB(t)
	targetSecrets := openVault(t)
	dir := t.TempDir()

	created := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)
	updated := created.Add(2 * time.Hour)
	nextRun := updated.Add(24 * time.Hour)
	expires := updated.Add(365 * 24 * time.Hour)

	memoryGlobalOff, memoryProjectOn, localOnlyOn := false, true, true
	projectsDoc := map[string]any{"projects": []valueobject.ExportedProject{
		{
			ID: "p_d1", Name: "doc project", Folders: []string{"/doc/p_d1"}, Instructions: "doc instructions",
			Pinned: true, CreatedAt: created, UpdatedAt: updated,
		},
		{
			ID: "p_d2", Name: "doc gated project", Folders: []string{"/doc/p_d2"}, Instructions: "doc instructions",
			Pinned: false, MemoryGlobalEnabled: &memoryGlobalOff, MemoryProjectEnabled: &memoryProjectOn,
			LocalModelsOnly: &localOnlyOn,
			CreatedAt:       created, UpdatedAt: updated,
		},
	}}
	automationsDoc := map[string]any{"automations": []valueobject.ExportedAutomation{{
		ID: "au_d1", Name: "doc auto", Prompt: "doc prompt",
		ProviderID: "prov-d", ModelID: "model-d",
		Schedule: valueobject.ExportedSchedule{Kind: "cron", Cron: "30 8 * * 1-5", Zone: "Asia/Jakarta"},
		Thread:   "new", ProjectID: "p_d1", Next: "au_d2", Gate: "changed", Quiet: true, Enabled: true,
		ExpiresAt: &expires, NextRunAt: &nextRun,
		CreatedAt: created, UpdatedAt: updated, Version: 7,
	}}}
	mcpDoc := map[string]any{"mcp_servers": []valueobject.ExportedMCPServer{
		{
			ID: "mcp_d1", Name: "docserver", Transport: "stdio", Command: "doc-cmd", Args: []string{"--flag"},
			Enabled: true, Env: map[string]string{"DOC_TOKEN": "doc-secret-value"},
			CreatedAt: created, UpdatedAt: updated,
		},
		{
			// envKeys without values: credentials selected or not, the
			// target vault for this server must stay untouched.
			ID: "mcp_d2", Name: "keysonly", Transport: "stdio", Command: "keysonly-cmd",
			Enabled: true, EnvKeys: []string{"A", "B"}, HeaderKeys: []string{"X-Key"},
			CreatedAt: created, UpdatedAt: updated,
		},
	}}
	channelDoc := map[string]any{"channel_settings": []valueobject.ExportedChannelSettings{
		{Channel: "telegram", Document: json.RawMessage(`{"enabled":true,"groupPolicy":"mention"}`)},
		{Channel: "telegram.offset", Document: json.RawMessage(`999`)},
	}}
	memoriesDoc := map[string]any{"memories": []valueobject.ExportedMemory{{
		ID: "mem_d1", Scope: "global", Type: "project", Name: "doc-memory",
		Description: "doc description", Body: "doc body", Source: "owner",
		Status: "stale", Reason: "found doubtful", Recalls: 3,
		CreatedAt: created, UpdatedAt: updated, VerifiedAt: &created, RecalledAt: &updated,
	}}}
	for file, doc := range map[string]any{
		"projects.json":         projectsDoc,
		"automations.json":      automationsDoc,
		"mcp_servers.json":      mcpDoc,
		"channel_settings.json": channelDoc,
		"memories.json":         memoriesDoc,
	} {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A target vault entry for the keys-only server proves settings-only
	// writes never clear values.
	tgtMCP := repomcpserver.New(tgtDB, targetSecrets)
	kept, err := aggregate.NewMCPServer("mcp_d2", "keysonly", created)
	if err != nil {
		t.Fatal(err)
	}
	if err := kept.SetStdio("old-cmd", nil, map[string]string{"A": "target-secret-a"}); err != nil {
		t.Fatal(err)
	}
	if err := tgtMCP.Create(ctx, kept); err != nil {
		t.Fatal(err)
	}

	counts, err := MergeDomains(ctx, ExtendDomainInput{
		DocumentsDir: dir, TargetDB: tgtDB, TargetSecrets: targetSecrets,
		Settings: true, Memory: true, Credentials: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCounts := map[string]int{
		"projects": 2, "automations": 1, "mcp_servers": 2, "channel_settings": 1, "memories": 1,
	}
	for k, want := range wantCounts {
		if counts[k] != want {
			t.Fatalf("counts[%q] = %d, want %d (all: %v)", k, counts[k], want, counts)
		}
	}

	// Project and automation hydrated with their stored fields.
	gotProjects := repoproject.New(tgtDB)
	p, err := gotProjects.Get(ctx, "p_d1")
	if err != nil || p.Name() != "doc project" || !p.Pinned() || p.Instructions() != "doc instructions" {
		t.Fatalf("doc project = %+v err %v", p, err)
	}
	if !p.MemoryGlobalEnabled() || !p.MemoryProjectEnabled() {
		t.Fatalf("old project document memory gates = %v/%v, want both on", p.MemoryGlobalEnabled(), p.MemoryProjectEnabled())
	}
	if p.LocalModelsOnly() {
		t.Fatal("old project document without localModelsOnly restored as on, want off")
	}
	p2, err := gotProjects.Get(ctx, "p_d2")
	if err != nil || p2.MemoryGlobalEnabled() || !p2.MemoryProjectEnabled() || !p2.LocalModelsOnly() {
		t.Fatalf("new project document gates = mem %v/%v localOnly %v, err %v",
			p2.MemoryGlobalEnabled(), p2.MemoryProjectEnabled(), p2.LocalModelsOnly(), err)
	}
	gotAuto := repoautomation.New(tgtDB)
	a, err := gotAuto.Get(ctx, "au_d1")
	if err != nil {
		t.Fatal(err)
	}
	if a.Prompt() != "doc prompt" || a.Version() != 7 || a.Next() != "au_d2" || !a.Quiet() || a.Gate().When() != valueobject.GateChanged {
		t.Fatalf("doc automation = prompt %q version %d next %q quiet %v gate %v",
			a.Prompt(), a.Version(), a.Next(), a.Quiet(), a.Gate().When())
	}
	if a.Schedule().Kind() != valueobject.ScheduleCron || a.Schedule().Zone() != "Asia/Jakarta" {
		t.Fatalf("doc automation schedule = %v %v", a.Schedule().Kind(), a.Schedule().Zone())
	}
	if !a.NextRunAt().Equal(nextRun) || !a.ExpiresAt().Equal(expires) {
		t.Fatalf("doc automation times = next %v expires %v", a.NextRunAt(), a.ExpiresAt())
	}

	// The credential-carrying server persisted its values through the
	// owning repository into the target vault; the keys-only server kept
	// the target's vault entry.
	gotMCP := repomcpserver.New(tgtDB, targetSecrets)
	d1, err := gotMCP.Get(ctx, "mcp_d1")
	if err != nil {
		t.Fatal(err)
	}
	if d1.Env()["DOC_TOKEN"] != "doc-secret-value" {
		t.Fatalf("doc MCP env not persisted: %v", d1.Env())
	}
	d2, err := gotMCP.Get(ctx, "mcp_d2")
	if err != nil {
		t.Fatal(err)
	}
	if d2.Command() != "keysonly-cmd" || d2.Env()["A"] != "target-secret-a" {
		t.Fatalf("keys-only server lost target vault values: cmd %q env %v", d2.Command(), d2.Env())
	}

	// Channel document landed; the runtime key was skipped.
	gotChannel := repochannel.New(tgtDB)
	if doc, err := gotChannel.Get(ctx, "telegram"); err != nil || string(doc) != `{"enabled":true,"groupPolicy":"mention"}` {
		t.Fatalf("doc channel settings = %s err %v", doc, err)
	}
	if _, err := gotChannel.Get(ctx, "telegram.offset"); err == nil {
		t.Fatal("runtime key telegram.offset was imported from the document")
	}

	// Memory hydrated with lifecycle fields.
	gotMem := repomemory.New(tgtDB)
	m, err := gotMem.Get(ctx, "mem_d1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name() != "doc-memory" || m.Status() != enum.MemoryStatusStale || m.Reason() != "found doubtful" || m.Recalls() != 3 {
		t.Fatalf("doc memory = name %q status %q reason %q recalls %d", m.Name(), m.Status(), m.Reason(), m.Recalls())
	}
}

// TestMergeDomainsSettingsOnlyNeverTouchesVault: without Credentials a
// document's env/header values are ignored entirely — even when present.
func TestMergeDomainsSettingsOnlyNeverTouchesVault(t *testing.T) {
	ctx := context.Background()
	tgtDB := openAppDB(t)
	targetSecrets := openVault(t)
	dir := t.TempDir()

	created := time.Now()
	doc := map[string]any{
		"projects.json":         map[string]any{"projects": []any{}},
		"automations.json":      map[string]any{"automations": []any{}},
		"channel_settings.json": map[string]any{"channel_settings": []any{}},
		"mcp_servers.json": map[string]any{"mcp_servers": []valueobject.ExportedMCPServer{{
			ID: "mcp_s", Name: "settingsonly", Transport: "stdio", Command: "cmd",
			Enabled: true, Env: map[string]string{"LEAKED": "should-not-land"}, Headers: map[string]string{"X": "no"},
			CreatedAt: created, UpdatedAt: created,
		}}},
	}
	for file, env := range doc {
		raw, _ := json.Marshal(env)
		if err := os.WriteFile(filepath.Join(dir, file), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A crafted archive could carry values without credentials selected;
	// the merge must ignore them, not persist them.
	if _, err := MergeDomains(ctx, ExtendDomainInput{
		DocumentsDir: dir, TargetDB: tgtDB, TargetSecrets: targetSecrets,
		Settings: true,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := repomcpserver.New(tgtDB, targetSecrets).Get(ctx, "mcp_s")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Env()) != 0 || len(got.Headers()) != 0 {
		t.Fatalf("settings-only merge persisted values: env %v headers %v", got.Env(), got.Headers())
	}
	if _, err := targetSecrets.Get(ctx, "mcp/mcp_s"); err == nil {
		t.Fatal("settings-only merge wrote a vault entry for a new server")
	}
}

// TestMergeDomainsMalformedDocuments: wrong envelopes, bad JSON, and
// missing files fail before any write, and errors never carry document
// content or secret values.
func TestMergeDomainsMalformedDocuments(t *testing.T) {
	ctx := context.Background()

	write := func(t *testing.T, dir, file, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	validEmpty := func(key string) string {
		raw, _ := json.Marshal(map[string]any{key: []any{}})
		return string(raw)
	}

	t.Run("wrong envelope key", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "projects.json", `{"wrong_key":[]}`)
		write(t, dir, "automations.json", validEmpty("automations"))
		write(t, dir, "mcp_servers.json", validEmpty("mcp_servers"))
		write(t, dir, "channel_settings.json", validEmpty("channel_settings"))
		_, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir: dir, TargetDB: openAppDB(t), Settings: true,
		})
		if err == nil || !strings.Contains(err.Error(), "projects.json") {
			t.Fatalf("err = %v, want a projects.json envelope failure", err)
		}
	})

	t.Run("bare array is not an envelope", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "projects.json", `[]`)
		_, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir: dir, TargetDB: openAppDB(t), Settings: true,
		})
		if err == nil {
			t.Fatal("bare array accepted as a domain document")
		}
	})

	t.Run("unknown record field rejected without leaking content", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "projects.json", `{"projects":[{"id":"p_x","name":"n","folders":["/a"],"createdAt":"2024-01-01T00:00:00Z","updatedAt":"2024-01-01T00:00:00Z","leaked":"topsecret-value-123"}]}`)
		write(t, dir, "automations.json", validEmpty("automations"))
		write(t, dir, "mcp_servers.json", validEmpty("mcp_servers"))
		write(t, dir, "channel_settings.json", validEmpty("channel_settings"))
		_, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir: dir, TargetDB: openAppDB(t), Settings: true,
		})
		if err == nil {
			t.Fatal("record with an unknown field accepted")
		}
		if strings.Contains(err.Error(), "topsecret-value-123") {
			t.Fatalf("error leaked document content: %v", err)
		}
	})

	t.Run("missing selected document fails", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "projects.json", validEmpty("projects"))
		write(t, dir, "automations.json", validEmpty("automations"))
		write(t, dir, "mcp_servers.json", validEmpty("mcp_servers"))
		write(t, dir, "channel_settings.json", validEmpty("channel_settings"))
		// memories.json absent while Memory is selected.
		_, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir: dir, TargetDB: openAppDB(t), Memory: true,
		})
		if err == nil || !strings.Contains(err.Error(), "memories.json") {
			t.Fatalf("err = %v, want a memories.json failure", err)
		}
	})

	t.Run("invalid record fails hydration", func(t *testing.T) {
		dir := t.TempDir()
		// A project whose folder is not absolute cannot hydrate.
		write(t, dir, "projects.json", `{"projects":[{"id":"p_bad","name":"n","folders":["relative/path"],"createdAt":"2024-01-01T00:00:00Z","updatedAt":"2024-01-01T00:00:00Z"}]}`)
		write(t, dir, "automations.json", validEmpty("automations"))
		write(t, dir, "mcp_servers.json", validEmpty("mcp_servers"))
		write(t, dir, "channel_settings.json", validEmpty("channel_settings"))
		_, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir: dir, TargetDB: openAppDB(t), Settings: true,
		})
		if err == nil {
			t.Fatal("project with a relative folder hydrated")
		}
	})
}

// TestMergeDomainsNameConflictFailsClean: an MCP name held by a
// different id, or a live memory name held by a different id, fails the
// merge before any row is written — identity is never guessed.
func TestMergeDomainsNameConflictFailsClean(t *testing.T) {
	ctx := context.Background()

	t.Run("mcp name on a different id", func(t *testing.T) {
		srcDB := openAppDB(t)
		tgtDB := openAppDB(t)
		v := openVault(t)
		srcMCP := repomcpserver.New(srcDB, openVault(t))
		mustMCPServer(t, srcMCP, "mcp_src", "sharedname", nil)
		mustProject(t, repoproject.New(srcDB), "p_src", "src project", false)
		tgtMCP := repomcpserver.New(tgtDB, v)
		mustMCPServer(t, tgtMCP, "mcp_tgt", "sharedname", nil)
		before := countRows(t, tgtDB, `SELECT COUNT(*) FROM projects`)

		_, err := MergeDomains(ctx, ExtendDomainInput{
			SourceDB: srcDB, TargetDB: tgtDB, TargetSecrets: v, Settings: true,
		})
		if err == nil || !strings.Contains(err.Error(), "sharedname") {
			t.Fatalf("err = %v, want a name-conflict failure", err)
		}
		if after := countRows(t, tgtDB, `SELECT COUNT(*) FROM projects`); after != before {
			t.Fatalf("preflight wrote %d projects despite the conflict", after-before)
		}
		if _, err := tgtMCP.Get(ctx, "mcp_src"); err == nil {
			t.Fatal("conflicting source server was inserted anyway")
		}
	})

	t.Run("live memory name on a different id", func(t *testing.T) {
		srcDB := openAppDB(t)
		tgtDB := openAppDB(t)
		mustMemory(t, repomemory.New(srcDB), "mem_src", "global", "", "taken-name", "src desc", "src body")
		mustMemory(t, repomemory.New(tgtDB), "mem_tgt", "global", "", "taken-name", "tgt desc", "tgt body")

		_, err := MergeDomains(ctx, ExtendDomainInput{
			SourceDB: srcDB, TargetDB: tgtDB, Memory: true,
		})
		if err == nil || !strings.Contains(err.Error(), "taken-name") {
			t.Fatalf("err = %v, want a memory name-conflict failure", err)
		}
		if n := countRows(t, tgtDB, `SELECT COUNT(*) FROM memories`); n != 1 {
			t.Fatalf("memories rows = %d, want the untouched target row only", n)
		}
	})
}

// TestMergeDomainsNothingSelected: no settings and no memory means no
// documents are required and nothing is written.
func TestMergeDomainsNothingSelected(t *testing.T) {
	ctx := context.Background()
	counts, err := MergeDomains(ctx, ExtendDomainInput{
		DocumentsDir: filepath.Join(t.TempDir(), "missing"),
		TargetDB:     openAppDB(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"projects", "automations", "mcp_servers", "channel_settings", "memories"} {
		if counts[k] != 0 {
			t.Fatalf("counts[%q] = %d with nothing selected", k, counts[k])
		}
	}
}

var _ drepo.SecretStore = emptySecrets{}

// TestMergeDomainsAutomationCheck: a document carrying `check` restores the
// definition with a fresh "new" state; an old document without the field
// restores as no check.
func TestMergeDomainsAutomationCheck(t *testing.T) {
	ctx := context.Background()
	tgtDB := openAppDB(t)
	dir := t.TempDir()
	created := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)

	automationsDoc := map[string]any{"automations": []valueobject.ExportedAutomation{
		{
			ID: "au_check", Name: "checked", Prompt: "look first",
			ProviderID: "prov-d", ModelID: "model-d",
			Schedule: valueobject.ExportedSchedule{Kind: "cron", Cron: "*/15 * * * *", Zone: "UTC"},
			Thread:   "new", Enabled: true,
			Check:     &valueobject.ExportedAutomationCheck{Kind: "url", Target: "https://example.com/feed", When: "change"},
			CreatedAt: created, UpdatedAt: created, Version: 1,
		},
		{
			// The pre-#393 document shape: no check key at all.
			ID: "au_old", Name: "old", Prompt: "run always",
			ProviderID: "prov-d", ModelID: "model-d",
			Schedule: valueobject.ExportedSchedule{Kind: "cron", Cron: "0 9 * * *", Zone: "UTC"},
			Thread:   "new", Enabled: true,
			CreatedAt: created, UpdatedAt: created, Version: 1,
		},
	}}
	raw, err := json.Marshal(automationsDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "automations.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The settings selection reads every domain document; the others are
	// present but empty.
	for file, doc := range map[string]string{
		"projects.json":         `{"projects":[]}`,
		"mcp_servers.json":      `{"mcp_servers":[]}`,
		"channel_settings.json": `{"channel_settings":[]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	counts, err := MergeDomains(ctx, ExtendDomainInput{
		DocumentsDir: dir, TargetDB: tgtDB, TargetSecrets: openVault(t),
		Settings: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if counts["automations"] != 2 {
		t.Fatalf("counts = %v", counts)
	}
	repo := repoautomation.New(tgtDB)

	a, err := repo.Get(ctx, "au_check")
	if err != nil {
		t.Fatal(err)
	}
	c := a.Check()
	if c.IsZero() || c.Kind != enum.WatchURL || c.Target != "https://example.com/feed" || c.When != enum.WatchOnChange {
		t.Fatalf("restored check = %+v", c)
	}
	st, err := repo.CheckState(ctx, "au_check", c.Key())
	if err != nil || st.Status != enum.AutomationCheckNew {
		t.Fatalf("a restored check starts as new: %+v, %v", st, err)
	}

	old, err := repo.Get(ctx, "au_old")
	if err != nil {
		t.Fatal(err)
	}
	if !old.Check().IsZero() {
		t.Fatalf("old document gained a check: %+v", old.Check())
	}
}

package repobackup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
)

// seedDomains writes one record into every DB-backed domain through the
// real repositories, plus an owner password, a session, and a memory
// proposal — the secrets a partial archive must never carry.
func seedDomains(t *testing.T, l *testLayout) {
	t.Helper()
	ctx := l.ctx
	now := time.Now().UTC().Truncate(time.Millisecond)

	p, err := aggregate.NewProject("", "Backup Project", []string{"/tmp/ws"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetInstructions("project instructions"); err != nil {
		t.Fatal(err)
	}
	p.SetMemoryGlobalEnabled(false)
	p.SetMemoryProjectEnabled(true)
	if err := repoproject.New(l.appDB).Create(ctx, p); err != nil {
		t.Fatal(err)
	}

	a, err := aggregate.NewAutomation("", "Nightly tidy", "summarize the day", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	sched, err := valueobject.NewCronSchedule("0 3 * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(sched, now); err != nil {
		t.Fatal(err)
	}
	if err := repoautomation.New(l.appDB).Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	run, err := entity.NewAutomationRun(a.ID(), now, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repoautomation.New(l.appDB).SaveRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	stdio, err := aggregate.NewMCPServer("", "fs", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := stdio.SetStdio("npx", []string{"-y", "server"}, map[string]string{"API_KEY": "s3cr3t-env-value"}); err != nil {
		t.Fatal(err)
	}
	if err := repomcpserver.New(l.appDB, l.secrets).Create(ctx, stdio); err != nil {
		t.Fatal(err)
	}
	remote, err := aggregate.NewMCPServer("", "remote", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.SetRemote(enum.MCPHTTP, "https://mcp.example.com", map[string]string{"Authorization": "Bearer s3cr3t-header"}); err != nil {
		t.Fatal(err)
	}
	if err := repomcpserver.New(l.appDB, l.secrets).Create(ctx, remote); err != nil {
		t.Fatal(err)
	}

	if err := repochannel.New(l.appDB).Put(ctx, "whatsapp", []byte(`{"enabled":true,"groupPolicy":"mention"}`)); err != nil {
		t.Fatal(err)
	}

	memRepo := repomemory.New(l.appDB)
	live, err := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), valueobject.SharedMemoryMachine(), enum.MemoryTypeUser,
		"pref-dark", "UI preference", "prefers dark mode", enum.MemorySourceOwner, "owner", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := memRepo.Save(ctx, live); err != nil {
		t.Fatal(err)
	}
	archived, err := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), valueobject.SharedMemoryMachine(), enum.MemoryTypeFeedback,
		"old-note", "stale", "no longer true", enum.MemorySourceAgent, "c_1", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := archived.Archive("superseded", now); err != nil {
		t.Fatal(err)
	}
	if err := memRepo.Save(ctx, archived); err != nil {
		t.Fatal(err)
	}
	if err := memRepo.SetEmbedding(ctx, live.ID(), "embed-model", []float32{0.1, 0.2}); err != nil {
		t.Fatal(err)
	}

	proposal, err := aggregate.NewMemoryProposal("", aggregate.MemoryProposalInput{
		ConversationID: "c_1", MessageID: "m_1", Op: enum.MemoryProposalAdd,
		Scope: valueobject.GlobalMemoryScope(), Machine: valueobject.SharedMemoryMachine(), Type: enum.MemoryTypeUser,
		Name: "maybe-fact", Description: "d", Body: "b", Evidence: "remember this fact",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repomemory.NewProposals(l.appDB).Add(ctx, proposal); err != nil {
		t.Fatal(err)
	}

	auth := repoauth.New(l.appDB)
	if err := auth.SetOwnerPasswordHash(ctx, "scrypt$TESTSECRET$deadbeef"); err != nil {
		t.Fatal(err)
	}
	sess, err := valueobject.NewSession("session-token-hash-TESTSECRET", "csrf", now, now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
}

// archiveSelection snapshots every unit of a selection through the real
// archive and returns the zip bytes and manifest.
func archiveSelection(t *testing.T, src *Source, ctx context.Context, cats []valueobject.BackupCategory, whole bool) ([]byte, valueobject.BackupManifest) {
	t.Helper()
	var buf bytes.Buffer
	arch := NewArchive(&buf)
	units, err := src.Units(ctx, sel(cats, whole))
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for _, u := range units {
		if _, err := src.Snapshot(ctx, u, arch.Add); err != nil {
			t.Fatalf("Snapshot(%s): %v", u.ID, err)
		}
	}
	manifest, err := arch.Finish(valueobject.BackupManifest{
		AppVersion: "test", MigrationNumber: 1, CreatedAt: time.Now().UTC(),
		Categories: cats,
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), manifest
}

func zipEntries(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = b
	}
	return out
}

func hasEntry(entries map[string][]byte, name string) bool {
	_, ok := entries[name]
	return ok
}

func TestPartialSettingsArchive(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	seedDomains(t, l)

	data, manifest := archiveSelection(t, l.source, l.ctx,
		[]valueobject.BackupCategory{valueobject.BackupSettings}, false)
	entries := zipEntries(t, data)

	for _, want := range []string{
		"config.json",
		"storage/providers/p_openrouter.json",
		"storage/agents/a_claude.json",
		"domains/projects.json",
		"domains/automations.json",
		"domains/mcp_servers.json",
		"domains/channel_settings.json",
	} {
		if !hasEntry(entries, want) {
			t.Fatalf("missing entry %q (have %v)", want, entries)
		}
	}
	for _, absent := range []string{
		"storage/nusashell.db", "domains/memories.json",
		"storage/conversations/c_room1/meta.json", "storage/uploads/u_1/blob.bin",
	} {
		if hasEntry(entries, absent) {
			t.Fatalf("unexpected entry %q", absent)
		}
	}
	if manifest.HasOwnerPassword {
		t.Fatal("partial backup reports HasOwnerPassword")
	}

	// The MCP document names env/header keys but carries no values.
	var mcpDoc struct {
		MCPServers []struct {
			Name       string            `json:"name"`
			Env        map[string]string `json:"env"`
			Headers    map[string]string `json:"headers"`
			EnvKeys    []string          `json:"envKeys"`
			HeaderKeys []string          `json:"headerKeys"`
		} `json:"mcp_servers"`
	}
	if err := json.Unmarshal(entries["domains/mcp_servers.json"], &mcpDoc); err != nil {
		t.Fatal(err)
	}
	if len(mcpDoc.MCPServers) != 2 {
		t.Fatalf("mcp_servers = %+v", mcpDoc.MCPServers)
	}
	for _, s := range mcpDoc.MCPServers {
		if len(s.Env) != 0 || len(s.Headers) != 0 {
			t.Fatalf("server %q leaked secret values without credentials: %+v", s.Name, s)
		}
	}
	var sawKeys bool
	for _, s := range mcpDoc.MCPServers {
		if s.Name == "fs" && len(s.EnvKeys) == 1 && s.EnvKeys[0] == "API_KEY" {
			sawKeys = true
		}
		if s.Name == "remote" && len(s.HeaderKeys) == 1 && s.HeaderKeys[0] == "Authorization" {
			sawKeys = true
		}
	}
	if !sawKeys {
		t.Fatalf("key names missing: %+v", mcpDoc.MCPServers)
	}

	// The owner hash and session token appear nowhere in the archive.
	var all strings.Builder
	for name, body := range entries {
		all.WriteString(name)
		all.Write(body)
	}
	for _, secret := range []string{"scrypt$TESTSECRET", "session-token-hash-TESTSECRET", "s3cr3t-env-value", "s3cr3t-header"} {
		if strings.Contains(all.String(), secret) {
			t.Fatalf("archive leaks %q", secret)
		}
	}
}

func TestPartialCredentialsCarrySecretValues(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	seedDomains(t, l)

	data, _ := archiveSelection(t, l.source, l.ctx,
		[]valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupCredentials}, false)
	entries := zipEntries(t, data)

	for _, want := range []string{"domains/mcp_servers.json", "storage/secrets.db", "storage/secrets.key"} {
		if !hasEntry(entries, want) {
			t.Fatalf("missing entry %q", want)
		}
	}
	var mcpDoc struct {
		MCPServers []struct {
			Name    string            `json:"name"`
			Env     map[string]string `json:"env"`
			Headers map[string]string `json:"headers"`
		} `json:"mcp_servers"`
	}
	if err := json.Unmarshal(entries["domains/mcp_servers.json"], &mcpDoc); err != nil {
		t.Fatal(err)
	}
	var sawEnv, sawHeader bool
	for _, s := range mcpDoc.MCPServers {
		if s.Name == "fs" && s.Env["API_KEY"] == "s3cr3t-env-value" {
			sawEnv = true
		}
		if s.Name == "remote" && s.Headers["Authorization"] == "Bearer s3cr3t-header" {
			sawHeader = true
		}
	}
	if !sawEnv || !sawHeader {
		t.Fatalf("secret values missing: %+v", mcpDoc.MCPServers)
	}
}

func TestPartialMemoryArchive(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	seedDomains(t, l)

	data, manifest := archiveSelection(t, l.source, l.ctx,
		[]valueobject.BackupCategory{valueobject.BackupMemory}, false)
	entries := zipEntries(t, data)

	if len(entries) != 2 || !hasEntry(entries, "domains/memories.json") || !hasEntry(entries, "manifest.json") {
		t.Fatalf("memory archive entries = %v", entries)
	}
	var doc struct {
		Memories []struct {
			Name      string `json:"name"`
			Status    string `json:"status"`
			Scope     string `json:"scope"`
			Body      string `json:"body"`
			Embedding []byte `json:"embedding"`
			Proposals []any  `json:"proposals"`
		} `json:"memories"`
	}
	if err := json.Unmarshal(entries["domains/memories.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Memories) != 2 {
		t.Fatalf("memories = %+v", doc.Memories)
	}
	var sawLive, sawArchived bool
	for _, m := range doc.Memories {
		if m.Name == "pref-dark" && m.Status == "active" && m.Scope == "global" && m.Body == "prefers dark mode" {
			sawLive = true
		}
		if m.Name == "old-note" && m.Status == "archived" {
			sawArchived = true
		}
		if m.Embedding != nil || m.Proposals != nil {
			t.Fatalf("memory %q carries embedding/proposals", m.Name)
		}
	}
	if !sawLive || !sawArchived {
		t.Fatalf("memories = %+v", doc.Memories)
	}
	// Proposals are a separate table — the document must not mention them.
	if strings.Contains(string(entries["domains/memories.json"]), "mprop") {
		t.Fatal("memories document leaks a proposal id")
	}
	if manifest.HasOwnerPassword {
		t.Fatal("partial memory backup reports HasOwnerPassword")
	}
}

func TestWholeBackupHasNoDomainDocs(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	seedDomains(t, l)

	data, _ := archiveSelection(t, l.source, l.ctx, allCats, true)
	entries := zipEntries(t, data)

	if !hasEntry(entries, "storage/nusashell.db") {
		t.Fatal("whole backup missing nusashell.db")
	}
	for name := range entries {
		if strings.HasPrefix(name, "domains/") {
			t.Fatalf("whole backup carries domain doc %q", name)
		}
	}
}

// TestDomainDocRoundTrip decodes every document back into its DTO and
// checks the seeded values survive — the shape restore will read.
func TestDomainDocRoundTrip(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	seedDomains(t, l)

	data, _ := archiveSelection(t, l.source, l.ctx,
		[]valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupMemory}, false)
	entries := zipEntries(t, data)

	var projects struct {
		Projects []valueobject.ExportedProject `json:"projects"`
	}
	if err := json.Unmarshal(entries["domains/projects.json"], &projects); err != nil {
		t.Fatal(err)
	}
	if len(projects.Projects) != 1 {
		t.Fatalf("projects = %+v", projects.Projects)
	}
	pr := projects.Projects[0]
	if pr.Name != "Backup Project" || pr.Instructions != "project instructions" || len(pr.Folders) != 1 || pr.Folders[0] != "/tmp/ws" {
		t.Fatalf("project = %+v", pr)
	}
	if pr.MemoryGlobalEnabled == nil || *pr.MemoryGlobalEnabled || pr.MemoryProjectEnabled == nil || !*pr.MemoryProjectEnabled {
		t.Fatalf("project memory gates = %+v/%+v, want false/true", pr.MemoryGlobalEnabled, pr.MemoryProjectEnabled)
	}
	if pr.CreatedAt.Location() != time.UTC || pr.UpdatedAt.IsZero() {
		t.Fatalf("project times = %+v", pr)
	}

	var automations struct {
		Automations []valueobject.ExportedAutomation `json:"automations"`
	}
	if err := json.Unmarshal(entries["domains/automations.json"], &automations); err != nil {
		t.Fatal(err)
	}
	if len(automations.Automations) != 1 {
		t.Fatalf("automations = %+v", automations.Automations)
	}
	ar := automations.Automations[0]
	if ar.Name != "Nightly tidy" || ar.Prompt != "summarize the day" || !ar.Enabled {
		t.Fatalf("automation = %+v", ar)
	}
	if ar.Schedule.Kind != "cron" || ar.Schedule.Cron != "0 3 * * *" || ar.Schedule.Zone != "UTC" {
		t.Fatalf("schedule = %+v", ar.Schedule)
	}
	// The document is the definition only: no run history keys anywhere.
	var raw struct {
		Automations []map[string]json.RawMessage `json:"automations"`
	}
	if err := json.Unmarshal(entries["domains/automations.json"], &raw); err != nil {
		t.Fatal(err)
	}
	for _, rec := range raw.Automations {
		for k := range rec {
			if k == "runs" || strings.HasPrefix(k, "run") {
				t.Fatalf("automation record carries run-history key %q", k)
			}
		}
	}

	var channels struct {
		ChannelSettings []valueobject.ExportedChannelSettings `json:"channel_settings"`
	}
	if err := json.Unmarshal(entries["domains/channel_settings.json"], &channels); err != nil {
		t.Fatal(err)
	}
	if len(channels.ChannelSettings) != 1 || channels.ChannelSettings[0].Channel != "whatsapp" ||
		!strings.Contains(string(channels.ChannelSettings[0].Document), `"enabled":true`) {
		t.Fatalf("channel settings = %+v", channels.ChannelSettings)
	}

	var memories struct {
		Memories []valueobject.ExportedMemory `json:"memories"`
	}
	if err := json.Unmarshal(entries["domains/memories.json"], &memories); err != nil {
		t.Fatal(err)
	}
	if len(memories.Memories) != 2 {
		t.Fatalf("memories = %+v", memories.Memories)
	}
}

// TestDomainUnitsNilSources: a partial selection needing a document
// errors in Units when the domain ports are not wired; selections that
// need none are unaffected.
func TestDomainUnitsNilSources(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()

	bare := NewSource(SourceConfig{StorageDir: l.storage, ConfigPath: l.config, Rooms: l.rooms})
	for _, cats := range [][]valueobject.BackupCategory{
		{valueobject.BackupSettings},
		{valueobject.BackupMemory},
		{valueobject.BackupSettings, valueobject.BackupMemory},
	} {
		if _, err := bare.Units(l.ctx, sel(cats, false)); err == nil {
			t.Fatalf("Units(%v) without Domains succeeded", cats)
		}
	}
	// Whole backups and file-only partials never need the domain ports.
	if _, err := bare.Units(l.ctx, sel(allCats, true)); err != nil {
		t.Fatalf("whole Units without Domains: %v", err)
	}
	if _, err := bare.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupUploads}, false)); err != nil {
		t.Fatalf("uploads-only Units without Domains: %v", err)
	}

	// A partially wired DomainSources errors on the missing port only.
	partial := NewSource(SourceConfig{
		StorageDir: l.storage, ConfigPath: l.config, Rooms: l.rooms,
		Domains: &DomainSources{Projects: repoproject.New(l.appDB)},
	})
	_, err := partial.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupSettings}, false))
	if err == nil || !strings.Contains(err.Error(), "automations") {
		t.Fatalf("partially wired Units = %v", err)
	}
}

// TestDomainSnapshotRepoError: a repository failure fails the unit —
// never a silently empty document.
func TestDomainSnapshotRepoError(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	l.appDB.Close() // every repo call now fails

	units, err := l.source.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupSettings}, false))
	if err != nil {
		t.Fatal(err)
	}
	var docUnit *drepo.BackupUnit
	for i := range units {
		if units[i].ID == "domain:projects" {
			docUnit = &units[i]
		}
	}
	if docUnit == nil {
		t.Fatal("domain:projects unit missing")
	}
	if _, err := l.source.Snapshot(l.ctx, *docUnit, discardAdd); err == nil {
		t.Fatal("Snapshot on a closed database succeeded")
	}
}

// TestExportAutomationsCarriesTheCheck: the pre-run check exports as the
// definition's `check`; an automation without one omits the field, which is
// also the shape an old document has.
func TestExportAutomationsCarriesTheCheck(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	ctx := l.ctx
	now := time.Now().UTC().Truncate(time.Millisecond)
	repo := repoautomation.New(l.appDB)

	checked, err := aggregate.NewAutomation("", "Feed watch", "summarize", now)
	if err != nil {
		t.Fatal(err)
	}
	sched, err := valueobject.NewCronSchedule("*/15 * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := checked.SetSchedule(sched, now); err != nil {
		t.Fatal(err)
	}
	if err := checked.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	if err := checked.SetCheck(aggregate.AutomationCheck{Kind: enum.WatchURL, Target: "https://example.com/feed", When: enum.WatchOnChange}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, checked); err != nil {
		t.Fatal(err)
	}
	plain, err := aggregate.NewAutomation("", "Plain", "run", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.SetSchedule(sched, now); err != nil {
		t.Fatal(err)
	}
	if err := plain.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, plain); err != nil {
		t.Fatal(err)
	}

	_, doc, err := exportAutomations(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	recs := doc.(automationsDocument).Automations
	if len(recs) != 2 {
		t.Fatalf("records = %+v", recs)
	}
	var withCheck, without *valueobject.ExportedAutomation
	for i := range recs {
		if recs[i].Check != nil {
			withCheck = &recs[i]
		} else {
			without = &recs[i]
		}
	}
	if withCheck == nil || without == nil {
		t.Fatalf("records = %+v", recs)
	}
	c := withCheck.Check
	if c.Kind != "url" || c.Target != "https://example.com/feed" || c.When != "change" || c.Pattern != "" {
		t.Fatalf("check = %+v", c)
	}
	raw, err := json.Marshal(without)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"check"`) {
		t.Fatalf("an automation without a check must omit the field: %s", raw)
	}
}

package target

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	rootmigration "github.com/jahrulnr/nusashell/migration"
)

type writerTestLease struct{ *storagelease.Lease }

func (l writerTestLease) Identity() domain.StorageIdentity {
	identity := l.Lease.Identity()
	return domain.StorageIdentity{Path: identity.Path, Volume: identity.Volume, File: identity.File}
}

func domainMarker(marker domain.MigrationMarker) storagelease.Marker {
	return storagelease.Marker{
		FormatVersion: marker.FormatVersion, MigrationID: marker.MigrationID,
		Target:    storagelease.Identity{Path: marker.Target.Path, Volume: marker.Target.Volume, File: marker.Target.File},
		StartedAt: marker.StartedAt, Status: marker.Status,
	}
}

func (l writerTestLease) WriteMarker(marker domain.MigrationMarker) error {
	return l.Lease.WriteMarker(domainMarker(marker))
}

func (l writerTestLease) CloseMarker(marker domain.MigrationMarker) error {
	return l.Lease.CloseMarker(domainMarker(marker))
}

func reposecretForTest(root string) (*reposecret.Store, error) {
	return reposecret.New(filepath.Join(root, "secrets.db"))
}

func acquireWriterLease(t *testing.T, root string) writerTestLease {
	t.Helper()
	lease, err := storagelease.Acquire(root, storagelease.Exclusive, storagelease.Options{Role: storagelease.RoleMigrator, Command: "test", Version: "test"})
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	t.Cleanup(func() { _ = lease.Close() })
	return writerTestLease{lease}
}

func writerRunStart(t *testing.T, lease writerTestLease, root string) domain.RunStart {
	t.Helper()
	identity := lease.Identity()
	return domain.RunStart{
		Source: domain.SourceDescriptor{
			Kind:          domain.SourceKind,
			Root:          filepath.Join(root, "source"),
			SchemaVersion: 14,
		},
		Target: domain.TargetDescriptor{
			Identity:       identity,
			StorageRoot:    root,
			WorkspaceRoot:  filepath.Join(root, "workspace"),
			WorkspaceChild: filepath.Join(root, "workspace", "source"),
		},
		Selection: domain.Selection{
			Requested: []domain.SurfaceID{domain.SurfaceProjects},
			Effective: []domain.SurfaceID{domain.SurfaceProjects},
		},
		PlanDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Fingerprint: domain.SourceFingerprint{
			DBSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ManifestSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", SecretKeyPresent: false, SecretKeyHMAC: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SchemaVersion: 14,
		},
		SchemaVersion: 14,
		Lease:         lease,
	}
}

func projectRecord(id, name string, paths []string, created, updated int64) domain.ProjectRecord {
	return domain.ProjectRecord{
		Source:      domain.SourceRef{Kind: "project", IDParts: []string{id}},
		Name:        name,
		RootPaths:   paths,
		CreatedAtMs: created,
		UpdatedAtMs: updated,
	}
}

func projectTargetIDFor(t *testing.T, sourceID string) string {
	t.Helper()
	canonical, err := domain.SourceRef{Kind: "project", IDParts: []string{sourceID}}.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return domain.DeterministicID(domain.TargetPrefix("project"), append([]byte(string(domain.SurfaceProjects)+"|"), canonical...))
}

// legacyProjectDigestForTest reproduces the released project import digest:
// it ends at instructions because the memory-gate columns did not exist yet.
func legacyProjectDigestForTest(t *testing.T, record domain.ProjectRecord, targetID string) string {
	t.Helper()
	foldersJSON, err := json.Marshal(record.RootPaths)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeString := func(value string) {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(value)))
		out.Write(size[:])
		out.WriteString(value)
	}
	writeString(targetID)
	writeString(record.Name)
	writeString(string(foldersJSON))
	out.WriteByte(0) // imported projects start unpinned
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], uint64(time.UnixMilli(record.CreatedAtMs).UTC().UnixNano()))
	out.Write(number[:])
	binary.BigEndian.PutUint64(number[:], uint64(time.UnixMilli(record.UpdatedAtMs).UTC().UnixNano()))
	out.Write(number[:])
	writeString("")
	sum := sha256.Sum256(out.Bytes())
	return hex.EncodeToString(sum[:])
}

func TestWriterImportsProjectsAndClosesLifecycle(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	state, err := writer.StartRun(ctx, input)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if state.MigrationID == "" {
		t.Fatal("migration ID is empty")
	}
	if state.Receipt.Status != domain.ReceiptInProgress {
		t.Fatalf("receipt status = %q", state.Receipt.Status)
	}
	if _, err := os.Stat(filepath.Join(root, "migrations", "in-progress.json")); err != nil {
		t.Fatalf("marker missing: %v", err)
	}

	records := []domain.ProjectRecord{
		projectRecord("p1", "Alpha", []string{filepath.Join(input.Source.Root, "workspace", "alpha")}, 1700000000001, 1700000000101),
		projectRecord("p2", "Beta", []string{"/elsewhere/beta"}, 1700000000002, 1700000000102),
	}
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: records}})
	if err != nil {
		t.Fatalf("ImportSurface: %v", err)
	}
	if outcome.Counts.Imported != 2 || len(outcome.Objects) != 2 {
		t.Fatalf("outcome = %+v", outcome.Counts)
	}

	db, err := repostore.Open(ctx, filepath.Join(root, "nusashell.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects := repoproject.New(db)
	id1 := projectTargetIDFor(t, "p1")
	got, err := projects.Get(ctx, id1)
	if err != nil {
		t.Fatalf("imported project missing: %v", err)
	}
	if got.Name() != "Alpha" {
		t.Fatalf("name = %q", got.Name())
	}
	folders := got.Folders()
	wantFolder := filepath.Join(input.Target.WorkspaceChild, "alpha")
	if len(folders) != 1 || folders[0] != wantFolder {
		t.Fatalf("folders = %v, want %v", folders, wantFolder)
	}
	if !got.CreatedAt().Equal(time.UnixMilli(1700000000001).UTC()) {
		t.Fatalf("created = %v", got.CreatedAt())
	}
	if !got.UpdatedAt().Equal(time.UnixMilli(1700000000101).UTC()) {
		t.Fatalf("updated = %v", got.UpdatedAt())
	}
	if !got.MemoryGlobalEnabled() || !got.MemoryProjectEnabled() {
		t.Fatalf("imported project memory gates = %v/%v, want both on", got.MemoryGlobalEnabled(), got.MemoryProjectEnabled())
	}
	id2 := projectTargetIDFor(t, "p2")
	got2, err := projects.Get(ctx, id2)
	if err != nil || len(got2.Folders()) != 1 || got2.Folders()[0] != "/elsewhere/beta" {
		t.Fatalf("non-workspace path mapping = %v err %v", got2.Folders(), err)
	}
	if !got2.MemoryGlobalEnabled() || !got2.MemoryProjectEnabled() {
		t.Fatalf("second imported project memory gates = %v/%v, want both on", got2.MemoryGlobalEnabled(), got2.MemoryProjectEnabled())
	}

	store := control.NewStore(root)
	ledger, exists, err := store.ReadLedger()
	if err != nil || !exists {
		t.Fatalf("ledger: %v exists=%v", err, exists)
	}
	if len(ledger) != 4 {
		t.Fatalf("ledger lines = %d, want 4 reserve+commit pairs", len(ledger))
	}
	for i, entry := range ledger {
		wantOp := domain.OperationReserve
		if i%2 == 1 {
			wantOp = domain.OperationCommit
		}
		if entry.Operation != wantOp || entry.Seq != int64(i+1) {
			t.Fatalf("entry %d = %s seq %d", i, entry.Operation, entry.Seq)
		}
	}
	idMap, exists, err := store.ReadIDMap()
	if err != nil || !exists {
		t.Fatalf("idmap: %v", err)
	}
	if len(idMap.Bindings) != 2 {
		t.Fatalf("bindings = %d", len(idMap.Bindings))
	}
	for _, binding := range idMap.Bindings {
		if binding.Status != domain.BindingCommitted || binding.ObjectDigest == "" {
			t.Fatalf("binding not committed: %+v", binding)
		}
	}

	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceProjects] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 2, Imported: 2}, Issues: []domain.Issue{}}
	if err := writer.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptComplete, Surfaces: surfaces, Warnings: []string{}}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "migrations", "in-progress.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker should be closed, stat err = %v", err)
	}
	receipt, exists, err := store.ReadReceipt()
	if err != nil || !exists {
		t.Fatalf("receipt: %v", err)
	}
	if receipt.Status != domain.ReceiptComplete {
		t.Fatalf("receipt status = %q", receipt.Status)
	}
	if receipt.Verify.Status != domain.VerifyPass || len(receipt.Verify.Checks) != 2 {
		t.Fatalf("verify = %+v", receipt.Verify)
	}
	if receipt.FinishedAt == nil {
		t.Fatal("finishedAt missing")
	}
}

func TestWriterResumeReconcilesReservedPresentObject(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	first := projectRecord("p1", "Alpha", []string{"/x/alpha"}, 1700000000001, 1700000000101)
	second := projectRecord("p2", "Beta", []string{"/x/beta"}, 1700000000002, 1700000000102)
	if _, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{first}}}); err != nil {
		t.Fatalf("first import: %v", err)
	}

	// Simulate a crash between reserve and commit for p2: the reserved ledger
	// line and binding exist and the object row was written, but no commit.
	store := control.NewStore(root)
	idMap, _, err := store.ReadIDMap()
	if err != nil {
		t.Fatal(err)
	}
	receipt, _, err := store.ReadReceipt()
	if err != nil {
		t.Fatal(err)
	}
	target1 := domain.TargetRef{Kind: "project", ID: projectTargetIDFor(t, "p1")}
	target2 := domain.TargetRef{Kind: "project", ID: projectTargetIDFor(t, "p2")}
	// A receipt written by the released importer carries the released project
	// digest, which ended before the memory-gate columns existed. The default
	// enabled gates are the same object state, so resume must not conflict.
	legacyDigest := legacyProjectDigestForTest(t, first, target1.ID)
	rewritten := false
	for i := range idMap.Bindings {
		if idMap.Bindings[i].Target == target1 {
			idMap.Bindings[i].ObjectDigest = legacyDigest
			rewritten = true
		}
	}
	if !rewritten {
		t.Fatal("first project binding missing; released-digest resume is not being tested")
	}
	// The ledger is authoritative on resume, so the released-format fixture
	// rewrites its commit digest too — not only the materialized ID map.
	ledgerEntries, _, err := store.ReadLedger()
	if err != nil {
		t.Fatal(err)
	}
	rewritten = false
	for i := range ledgerEntries {
		if ledgerEntries[i].Target == target1 && ledgerEntries[i].Operation == domain.OperationCommit {
			ledgerEntries[i].ObjectDigest = legacyDigest
			rewritten = true
		}
	}
	if !rewritten {
		t.Fatal("first project commit missing; released-digest resume is not being tested")
	}
	var rawLedger bytes.Buffer
	for _, entry := range ledgerEntries {
		line, err := control.MarshalLedgerLine(control.ControlLedgerEntry(entry))
		if err != nil {
			t.Fatal(err)
		}
		rawLedger.Write(line)
	}
	if err := os.WriteFile(filepath.Join(root, "migrations", "nusamation", "ledger.jsonl"), rawLedger.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	seq := int64(3)
	if err := store.AppendLedger(domain.LedgerEntry{
		FormatVersion: domain.FormatVersion, MigrationID: receipt.MigrationID, Seq: seq, At: time.Now().UTC(),
		Surface: string(domain.SurfaceProjects), Source: second.Source, Target: target2,
		Operation: domain.OperationReserve, State: domain.LedgerReserved, PlanDigest: receipt.PlanDigest,
	}); err != nil {
		t.Fatalf("append reserve: %v", err)
	}
	idMap.Bindings = append(idMap.Bindings, domain.IDBinding{Source: second.Source, Target: target2, Status: domain.BindingReserved})
	if err := store.WriteIDMap(idMap); err != nil {
		t.Fatal(err)
	}
	db, err := repostore.Open(ctx, filepath.Join(root, "nusashell.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	created := time.UnixMilli(second.CreatedAtMs).UTC()
	project, err := aggregate.NewProject(target2.ID, second.Name, []string{"/x/beta"}, created)
	if err != nil {
		t.Fatal(err)
	}
	if err := repoproject.New(db).Import(ctx, project, created, time.UnixMilli(second.UpdatedAtMs).UTC()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// Abandon writer without FinishRun: the marker and in-progress receipt stay.

	resume := NewRepository()
	state, err := resume.StartRun(ctx, input)
	if err != nil {
		t.Fatalf("resume StartRun: %v", err)
	}
	if state.MigrationID != receipt.MigrationID {
		t.Fatalf("resume migration ID = %q, want %q", state.MigrationID, receipt.MigrationID)
	}
	outcome, err := resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{first, second}}})
	if err != nil {
		t.Fatalf("resume import: %v", err)
	}
	if len(outcome.Objects) != 2 {
		t.Fatalf("objects = %d", len(outcome.Objects))
	}
	if outcome.Objects[0].State != domain.LedgerSkipped {
		t.Fatalf("first object state = %q, want skipped", outcome.Objects[0].State)
	}
	if outcome.Objects[1].State != domain.LedgerCommitted {
		t.Fatalf("second object state = %q, want committed", outcome.Objects[1].State)
	}
	ledger, _, err := store.ReadLedger()
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger) != 4 {
		t.Fatalf("ledger lines = %d, want reserve+commit p1, reserve+commit p2", len(ledger))
	}
	if ledger[3].Operation != domain.OperationCommit {
		t.Fatalf("last ledger op = %q", ledger[3].Operation)
	}
	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceProjects] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 2, Imported: 2}, Issues: []domain.Issue{}}
	if err := resume.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptComplete, Surfaces: surfaces, Warnings: []string{}}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	verify, err := NewRepository().VerifyRun(ctx, root)
	if err != nil {
		t.Fatalf("read-only VerifyRun with a released project digest: %v", err)
	}
	if verify.Status != domain.VerifyPass {
		t.Fatalf("read-only verify status = %q, want pass: %+v", verify.Status, verify)
	}
}

func TestVerifyRunAcceptsReleasedBrowserRecordingBinding(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	id := strings.Repeat("1", 32)
	plan := strings.Repeat("a", 64)
	digest := strings.Repeat("f", 64)
	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceBrowserRecordings] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 1, Imported: 1}, Issues: []domain.Issue{}}
	finished := now
	receipt := domain.Receipt{
		FormatVersion: domain.FormatVersion, MigrationID: id, Revision: 1, Status: domain.ReceiptComplete,
		Source: domain.SourceDescriptor{Kind: domain.SourceKind, Root: filepath.Join(root, "source"), SchemaVersion: 14,
			Fingerprint: domain.SourceFingerprint{DBSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64), SecretKeyHMAC: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SchemaVersion: 14}},
		Target:     domain.TargetDescriptor{Identity: domain.StorageIdentity{Path: root, Volume: "dev", File: "inode"}, StorageRoot: root, WorkspaceRoot: filepath.Join(root, "workspace"), WorkspaceChild: filepath.Join(root, "workspace", "source")},
		Selection:  domain.Selection{Requested: []domain.SurfaceID{domain.SurfaceBrowserRecordings}, Effective: []domain.SurfaceID{domain.SurfaceBrowserRecordings}},
		PlanDigest: plan, StartedAt: now.Add(-time.Second), UpdatedAt: now, FinishedAt: &finished,
		Surfaces: surfaces, Verify: domain.VerifyResult{Status: domain.VerifyPass, Checks: []domain.VerifyCheck{}},
	}
	source := domain.SourceRef{Kind: "browser_recording", IDParts: []string{"rec1"}}
	target := domain.TargetRef{Kind: "browser-recording", ID: "rec1"}
	idMap := domain.IDMap{FormatVersion: domain.FormatVersion, MigrationID: id, PlanDigest: plan, UpdatedAt: now,
		Bindings: []domain.IDBinding{{Source: source, Target: target, Status: domain.BindingCommitted, ObjectDigest: digest}}}
	ledger := []domain.LedgerEntry{
		{FormatVersion: domain.FormatVersion, MigrationID: id, Seq: 1, At: now, Surface: string(domain.SurfaceBrowserRecordings), Source: source, Target: target, Operation: domain.OperationReserve, State: domain.LedgerReserved, PlanDigest: plan, ObjectDigest: digest},
		{FormatVersion: domain.FormatVersion, MigrationID: id, Seq: 2, At: now, Surface: string(domain.SurfaceBrowserRecordings), Source: source, Target: target, Operation: domain.OperationCommit, State: domain.LedgerCommitted, PlanDigest: plan, ObjectDigest: digest},
	}
	store := control.NewStore(root)
	if err := store.WriteReceipt(receipt); err != nil {
		t.Fatalf("write old receipt: %v", err)
	}
	if err := store.WriteIDMap(idMap); err != nil {
		t.Fatalf("write old ID map: %v", err)
	}
	if err := store.CreateLedger(); err != nil {
		t.Fatalf("create old ledger: %v", err)
	}
	for _, entry := range ledger {
		if err := store.AppendLedger(entry); err != nil {
			t.Fatalf("append old ledger: %v", err)
		}
	}
	verify, err := NewRepository().VerifyRun(t.Context(), root)
	if err != nil {
		t.Fatalf("VerifyRun rejected old recording binding: %v", err)
	}
	if verify.Status != domain.VerifyPass {
		t.Fatalf("VerifyRun status = %s; checks=%+v", verify.Status, verify.Checks)
	}
}

func TestWriterResumeRefusesDigestConflict(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	record := projectRecord("p1", "Alpha", []string{"/x/alpha"}, 1700000000001, 1700000000101)
	store := control.NewStore(root)
	receipt, _, err := store.ReadReceipt()
	if err != nil {
		t.Fatal(err)
	}
	idMap, _, err := store.ReadIDMap()
	if err != nil {
		t.Fatal(err)
	}
	target := domain.TargetRef{Kind: "project", ID: projectTargetIDFor(t, "p1")}
	if err := store.AppendLedger(domain.LedgerEntry{
		FormatVersion: domain.FormatVersion, MigrationID: receipt.MigrationID, Seq: 1, At: time.Now().UTC(),
		Surface: string(domain.SurfaceProjects), Source: record.Source, Target: target,
		Operation: domain.OperationReserve, State: domain.LedgerReserved, PlanDigest: receipt.PlanDigest,
	}); err != nil {
		t.Fatal(err)
	}
	idMap.Bindings = append(idMap.Bindings, domain.IDBinding{Source: record.Source, Target: target, Status: domain.BindingReserved})
	if err := store.WriteIDMap(idMap); err != nil {
		t.Fatal(err)
	}
	db, err := repostore.Open(ctx, filepath.Join(root, "nusashell.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	created := time.UnixMilli(record.CreatedAtMs).UTC()
	// Different content under the reserved deterministic ID: reconciliation must refuse.
	project, err := aggregate.NewProject(target.ID, "Tampered", []string{"/x/alpha"}, created)
	if err != nil {
		t.Fatal(err)
	}
	if err := repoproject.New(db).Import(ctx, project, created, time.UnixMilli(record.UpdatedAtMs).UTC()); err != nil {
		t.Fatal(err)
	}
	db.Close()

	resume := NewRepository()
	if _, err := resume.StartRun(ctx, input); err != nil {
		t.Fatalf("resume StartRun: %v", err)
	}
	_, err = resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{record}}})
	if !errors.Is(err, domain.ErrTargetObjectConflict) {
		t.Fatalf("err = %v, want TARGET_OBJECT_CONFLICT", err)
	}
}

func TestWriterItemFailureDoesNotAbortSurface(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	good := projectRecord("p1", "Alpha", []string{"/x/alpha"}, 1700000000001, 1700000000101)
	bad := projectRecord("bad", "Broken", nil, 1700000000002, 1700000000102)
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{good, bad}}})
	if err != nil {
		t.Fatalf("item failure must not abort the surface: %v", err)
	}
	if outcome.Counts.Failed != 1 || outcome.Counts.Imported != 1 {
		t.Fatalf("outcome counts = %+v", outcome.Counts)
	}
	if len(outcome.Objects) != 2 || outcome.Objects[0].State != domain.LedgerCommitted || outcome.Objects[1].State != domain.LedgerFailed {
		t.Fatalf("objects = %+v", outcome.Objects)
	}

	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceProjects] = domain.SurfaceResult{State: domain.SurfacePartial, Counts: domain.Counts{Source: 2, Imported: 1, Failed: 1}, Issues: []domain.Issue{}}
	if err := writer.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptPartial, Surfaces: surfaces, Warnings: []string{}}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	store := control.NewStore(root)
	ledger, _, err := store.ReadLedger()
	if err != nil {
		t.Fatal(err)
	}
	var failLines int
	for _, entry := range ledger {
		if entry.Operation == domain.OperationFail && entry.State == domain.LedgerFailed {
			failLines++
			if entry.Code != "UNSUPPORTED_FIELD" {
				t.Fatalf("fail code = %q", entry.Code)
			}
		}
	}
	if failLines != 1 {
		t.Fatalf("fail lines = %d", failLines)
	}
	receipt, _, err := store.ReadReceipt()
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Status != domain.ReceiptPartial {
		t.Fatalf("receipt status = %q", receipt.Status)
	}
	// Resume: the failed object retries through a fresh reservation.
	resume := NewRepository()
	if _, err := resume.StartRun(ctx, input); err != nil {
		t.Fatalf("resume StartRun: %v", err)
	}
	outcome, err = resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{good, bad}}})
	if err != nil {
		t.Fatalf("resume import: %v", err)
	}
	if outcome.Counts.Failed != 1 {
		t.Fatalf("resume failed count = %d", outcome.Counts.Failed)
	}
	ledger, _, _ = store.ReadLedger()
	var reserves int
	for _, entry := range ledger {
		if entry.Operation == domain.OperationReserve {
			reserves++
		}
	}
	if reserves != 3 {
		t.Fatalf("reserves = %d, want initial pair plus one retry reservation", reserves)
	}
}

func TestWriterInProgressReceiptWithoutMarkerConflicts(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	// Simulate the corrupt state: in-progress receipt but the marker is gone.
	if err := os.Remove(filepath.Join(root, "migrations", "in-progress.json")); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(root, "migrations", "nusamation", "receipt.json"))

	resume := NewRepository()
	_, err := resume.StartRun(ctx, input)
	if !errors.Is(err, domain.ErrStateConflict) {
		t.Fatalf("err = %v, want MIGRATION_STATE_CONFLICT", err)
	}
	after, _ := os.ReadFile(filepath.Join(root, "migrations", "nusamation", "receipt.json"))
	if string(before) != string(after) {
		t.Fatal("receipt changed despite conflict refusal")
	}
	if _, statErr := os.Stat(filepath.Join(root, "migrations", "in-progress.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("marker must not be written for a conflicting state: %v", statErr)
	}
}

func TestWriterFinishRunVerifyFailureWritesFailedReceipt(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	record := projectRecord("p1", "Alpha", []string{"/x/alpha"}, 1700000000001, 1700000000101)
	if _, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceProjects, Payload: domain.SurfacePayload{Projects: []domain.ProjectRecord{record}}}); err != nil {
		t.Fatalf("import: %v", err)
	}
	// Tamper with the committed object before the run finishes: the internal
	// verify must fail, the terminal receipt must be failed, the marker stays.
	targetID := projectTargetIDFor(t, "p1")
	if _, err := writer.db.ExecContext(ctx, `UPDATE projects SET name='Tampered' WHERE id=?`, targetID); err != nil {
		t.Fatal(err)
	}
	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceProjects] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 1, Imported: 1}, Issues: []domain.Issue{}}
	err := writer.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptComplete, Surfaces: surfaces, Warnings: []string{}})
	if !errors.Is(err, domain.ErrVerifyFailed) {
		t.Fatalf("err = %v, want VERIFY_FAILED", err)
	}
	store := control.NewStore(root)
	receipt, _, err := store.ReadReceipt()
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Status != domain.ReceiptFailed {
		t.Fatalf("receipt status = %q, want failed", receipt.Status)
	}
	if receipt.Verify.Status != domain.VerifyFail {
		t.Fatalf("verify status = %q", receipt.Verify.Status)
	}
	failedCheck := false
	for _, check := range receipt.Verify.Checks {
		if check.Status == domain.CheckFail {
			failedCheck = true
		}
	}
	if !failedCheck {
		t.Fatal("receipt verify checks must contain the failing check")
	}
	if _, err := os.Stat(filepath.Join(root, "migrations", "in-progress.json")); err != nil {
		t.Fatalf("marker must remain after verify failure: %v", err)
	}
}

func agentRecordFor(id, name, command, policy string, enabled, autoStart bool, env []domain.NamedSecret) domain.AgentRecord {
	return domain.AgentRecord{
		Source: domain.SourceRef{Kind: "agent", IDParts: []string{id}},
		Name:   name, Command: command, ApprovalPolicy: policy,
		Enabled: enabled, AutoStart: autoStart, Env: env,
		CreatedAtMs: 1700000000001, UpdatedAtMs: 1700000000101,
	}
}

func writerRunStartMulti(t *testing.T, lease writerTestLease, root string) domain.RunStart {
	t.Helper()
	input := writerRunStart(t, lease, root)
	input.Selection = domain.Selection{
		Requested: []domain.SurfaceID{domain.SurfaceAgents, domain.SurfaceMCP, domain.SurfaceWorkspace, domain.SurfaceUploads, domain.SurfaceConversations, domain.SurfaceSecrets},
		Effective: []domain.SurfaceID{domain.SurfaceAgents, domain.SurfaceMCP, domain.SurfaceWorkspace, domain.SurfaceUploads, domain.SurfaceConversations, domain.SurfaceSecrets, domain.SurfaceMessages, domain.SurfaceLabels},
	}
	return input
}

func TestWriterImportsAgentsAndMCPWithSecrets(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStartMulti(t, lease, root)

	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	agents := []domain.AgentRecord{
		agentRecordFor("ag1", "Alpha", "alpha-cli", "ask", true, true, []domain.NamedSecret{
			{Name: "TOKEN", Value: domain.NewSecretPayload([]byte("canary-one")), HasValue: true},
			{Name: "SECOND", Value: domain.NewSecretPayload([]byte("canary-two")), HasValue: true},
		}),
		agentRecordFor("ag2", "Beta", "beta-cli", "auto_safe", false, true, nil),
	}
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceAgents, Payload: domain.SurfacePayload{Agents: agents}})
	if err != nil {
		t.Fatalf("agents import: %v", err)
	}
	if outcome.Counts.Imported != 2 || outcome.Secrets != 2 {
		t.Fatalf("outcome = %+v secrets %d", outcome.Counts, outcome.Secrets)
	}
	enabledIssue := false
	portableIssue := false
	for _, issue := range outcome.Issues {
		if issue.Code == "AGENT_ENABLED_UNSUPPORTED" {
			enabledIssue = true
		}
		if issue.Code == "FIELD_NOT_PORTABLE" {
			portableIssue = true
		}
	}
	if !enabledIssue || !portableIssue {
		t.Fatalf("issues = %+v", outcome.Issues)
	}
	if outcome.Counts.Unsupported != 1 {
		t.Fatalf("unsupported = %d; AGENT_ENABLED_UNSUPPORTED must count as unsupported", outcome.Counts.Unsupported)
	}

	// Agent file holds refs, never plaintext.
	agentID := ""
	for _, object := range outcome.Objects {
		if object.Source.IDParts[0] == "ag1" {
			agentID = object.Target.ID
		}
	}
	if agentID == "" {
		t.Fatal("agent object missing")
	}
	raw, err := os.ReadFile(filepath.Join(root, "agents", agentID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "canary-one") || strings.Contains(text, "canary-two") {
		t.Fatalf("plaintext secret in agent file: %s", text)
	}
	if !strings.Contains(text, "secret:agent/"+agentID+"/env/TOKEN") {
		t.Fatalf("missing secret ref: %s", text)
	}
	// Secrets are in the vault under the canonical keys.
	secretStore, err := reposecretForTest(root)
	if err != nil {
		t.Fatal(err)
	}
	defer secretStore.Close()
	value, err := secretStore.Get(ctx, "agent/"+agentID+"/env/TOKEN")
	if err != nil || value != "canary-one" {
		t.Fatalf("vault value = %q err %v", value, err)
	}

	mcpRecords := []domain.MCPServerRecord{{
		Source: domain.SourceRef{Kind: "mcp", IDParts: []string{"m1"}}, Name: "server", Transport: "stdio",
		Command: "npx", Args: []string{"serve"}, Enabled: true,
		Env:         []domain.NamedSecret{{Name: "KEY", Value: domain.NewSecretPayload([]byte("mcp-canary")), HasValue: true}},
		CreatedAtMs: 1700000000001, UpdatedAtMs: 1700000000101,
	}}
	mcpOutcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceMCP, Payload: domain.SurfacePayload{MCPServers: mcpRecords}})
	if err != nil {
		t.Fatalf("mcp import: %v", err)
	}
	if mcpOutcome.Counts.Imported != 1 || mcpOutcome.Secrets != 1 {
		t.Fatalf("mcp outcome = %+v secrets %d", mcpOutcome.Counts, mcpOutcome.Secrets)
	}
	mcpID := mcpOutcome.Objects[0].Target.ID
	stored, err := secretStore.Get(ctx, "mcp/"+mcpID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored, "mcp-canary") {
		t.Fatalf("mcp values missing from vault: %q", stored)
	}

	// Abandon the run before FinishRun (simulated crash): the in-progress
	// receipt and marker stay, and a resume re-imports committed objects as
	// skips without new ledger lines.
	store := control.NewStore(root)
	ledgerBefore, _, _ := store.ReadLedger()
	resume := NewRepository()
	if _, err := resume.StartRun(ctx, input); err != nil {
		t.Fatalf("resume StartRun: %v", err)
	}
	agents2 := []domain.AgentRecord{
		agentRecordFor("ag1", "Alpha", "alpha-cli", "ask", true, true, []domain.NamedSecret{
			{Name: "TOKEN", Value: domain.NewSecretPayload([]byte("canary-one")), HasValue: true},
			{Name: "SECOND", Value: domain.NewSecretPayload([]byte("canary-two")), HasValue: true},
		}),
		agentRecordFor("ag2", "Beta", "beta-cli", "auto_safe", false, true, nil),
	}
	outcome2, err := resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceAgents, Payload: domain.SurfacePayload{Agents: agents2}})
	if err != nil {
		t.Fatalf("resume agents: %v", err)
	}
	for _, object := range outcome2.Objects {
		if object.State != domain.LedgerSkipped {
			t.Fatalf("object state = %q, want skipped", object.State)
		}
	}
	ledgerAfter, _, _ := store.ReadLedger()
	if len(ledgerAfter) != len(ledgerBefore) {
		t.Fatalf("ledger grew on idempotent re-import: before %d after %d", len(ledgerBefore), len(ledgerAfter))
	}
}

func conversationRecordFor(id, agentSrc, label string, messages ...domain.MessageRecord) domain.ConversationRecord {
	return domain.ConversationRecord{
		Source: domain.SourceRef{Kind: "conversation", IDParts: []string{id}},
		Title:  "Room " + id, Label: label, Agent: agentSrc,
		ConfigOptions: []byte("[]"), Routing: []byte("{}"), Plan: []byte("[]"),
		Usage: []byte(`{"inputTokens":10,"outputTokens":4}`), Metadata: []byte("{}"),
		CreatedAtMs: 1700000000001, UpdatedAtMs: 1700000000101,
		Messages: messages,
	}
}

func messageRecordFor(convID, id string, seq int64, role, kind, text string) domain.MessageRecord {
	return domain.MessageRecord{
		Source:       domain.SourceRef{Kind: "message", IDParts: []string{convID, id}},
		Conversation: domain.SourceRef{Kind: "conversation", IDParts: []string{convID}},
		Seq:          seq, Role: role, Kind: kind, Text: text,
		Content: []byte("{}"), Metadata: []byte("{}"),
		CreatedAtMs: 1700000000001 + seq,
	}
}

func importOneAgentForRooms(t *testing.T, ctx context.Context, writer *Repository) {
	t.Helper()
	agents := []domain.AgentRecord{agentRecordFor("ag1", "Alpha", "alpha-cli", "ask", true, true, nil)}
	if _, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceAgents, Payload: domain.SurfacePayload{Agents: agents}}); err != nil {
		t.Fatalf("agents import: %v", err)
	}
}

func TestWriterConversationsLabelsAndMessageKinds(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStartMulti(t, lease, root)
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	importOneAgentForRooms(t, ctx, writer)

	records := []domain.ConversationRecord{
		conversationRecordFor("cv1", "ag1", "fox",
			messageRecordFor("cv1", "mm1", 1, "user", "text", "hello"),
			messageRecordFor("cv1", "mm2", 2, "assistant", "thought", "thinking"),
			messageRecordFor("cv1", "mm3", 3, "assistant", "tool", ""),
			messageRecordFor("cv1", "mm4", 4, "assistant", "bogus", "x"),
		),
		conversationRecordFor("cv2", "ag1", "fox"), // duplicate label → renamed
		conversationRecordFor("cv3", "ag1", ""),    // empty label → minted
	}
	// tool payload in mm3
	toolPayload := []byte(`{"toolCallId":"tc1","name":"read","rawInput":{"path":"x"},"rawOutput":{"bytes":3},"status":"completed"}`)
	records[0].Messages[2].Content = toolPayload

	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceConversations, Payload: domain.SurfacePayload{Conversations: records}})
	if err != nil {
		t.Fatalf("conversations import: %v", err)
	}
	if outcome.Counts.Imported != 3 {
		t.Fatalf("imported = %+v", outcome.Counts)
	}
	// Label expectations: every room is a label object and ends with a label;
	// only the renamed duplicate is unsupported. The minted room is complete.
	derived := outcome.Derived[domain.SurfaceLabels]
	if derived.Source != 3 || derived.Imported != 3 || derived.Unsupported != 1 {
		t.Fatalf("labels derived = %+v", derived)
	}
	codes := map[string]bool{}
	for _, issue := range outcome.Issues {
		codes[issue.Code] = true
	}
	if !codes["LABEL_RENAMED"] || !codes["FIELD_NOT_PORTABLE"] {
		t.Fatalf("missing label issues: %+v", outcome.Issues)
	}
	// Messages: mm4 unknown kind blocks only itself.
	messages := outcome.Derived[domain.SurfaceMessages]
	if messages.Source != 4 || messages.Imported != 3 || messages.Blocked != 1 {
		t.Fatalf("messages derived = %+v", messages)
	}

	// Verify room content through the repository's own reader.
	convs := openConversationsForTest(root)
	room1ID := ""
	for _, object := range outcome.Objects {
		if object.Source.IDParts[0] == "cv1" {
			room1ID = object.Target.ID
		}
	}
	if room1ID == "" {
		t.Fatal("cv1 object missing")
	}
	loaded, err := convs.Load(ctx, room1ID)
	if err != nil {
		t.Fatal(err)
	}
	history := loaded.Messages()
	if len(history) != 3 {
		t.Fatalf("room messages = %d", len(history))
	}
	if loaded.Label() != "fox" {
		t.Fatalf("label = %q", loaded.Label())
	}
	// thought became a reasoning part with empty content; tool has a delegated call.
	thought := history[1]
	if thought.Content() != "" {
		t.Fatalf("thought content should be empty, got %q", thought.Content())
	}
	foundReasoning := false
	for _, part := range thought.Parts() {
		if part.Kind == "reasoning" && part.Text == "thinking" {
			foundReasoning = true
		}
	}
	if !foundReasoning {
		t.Fatalf("reasoning part missing: %+v", thought.Parts())
	}
	toolMsg := history[2]
	if len(toolMsg.ToolCalls()) != 1 || toolMsg.ToolCalls()[0].Name() != "read" {
		t.Fatalf("tool call missing: %+v", toolMsg.ToolCalls())
	}

	// Labels on the other rooms: cv2 renamed fox-2, cv3 minted room-XXXXXX.
	room2ID, room3ID := "", ""
	for _, object := range outcome.Objects {
		if object.Source.IDParts[0] == "cv2" {
			room2ID = object.Target.ID
		}
		if object.Source.IDParts[0] == "cv3" {
			room3ID = object.Target.ID
		}
	}
	loaded2, err := convs.Load(ctx, room2ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded2.Label() != "fox-2" {
		t.Fatalf("cv2 label = %q", loaded2.Label())
	}
	loaded3, err := convs.Load(ctx, room3ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loaded3.Label(), "room-") {
		t.Fatalf("cv3 label = %q", loaded3.Label())
	}
}

func TestWriterConversationResumeKeepsIDs(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStartMulti(t, lease, root)
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	importOneAgentForRooms(t, ctx, writer)
	records := []domain.ConversationRecord{
		conversationRecordFor("cv1", "ag1", "fox", messageRecordFor("cv1", "mm1", 1, "user", "text", "hi")),
	}
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceConversations, Payload: domain.SurfacePayload{Conversations: records}})
	if err != nil {
		t.Fatal(err)
	}
	firstIDs := map[string]string{}
	for _, object := range outcome.Objects {
		firstIDs[object.Source.IDParts[0]] = object.Target.ID
	}
	// Abandon (no FinishRun) and resume with a fresh writer: same ids, no duplicates.
	resume := NewRepository()
	if _, err := resume.StartRun(ctx, input); err != nil {
		t.Fatalf("resume: %v", err)
	}
	agents := []domain.AgentRecord{agentRecordFor("ag1", "Alpha", "alpha-cli", "ask", true, true, nil)}
	if _, err := resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceAgents, Payload: domain.SurfacePayload{Agents: agents}}); err != nil {
		t.Fatal(err)
	}
	outcome2, err := resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceConversations, Payload: domain.SurfacePayload{Conversations: records}})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range outcome2.Objects {
		if firstIDs[object.Source.IDParts[0]] != object.Target.ID {
			t.Fatalf("id changed across resume: %q vs %q", firstIDs[object.Source.IDParts[0]], object.Target.ID)
		}
		if object.State != domain.LedgerSkipped {
			t.Fatalf("resume state = %q", object.State)
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	roomDirs := 0
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasSuffix(entry.Name(), ".import-staging") {
			roomDirs++
		}
	}
	if roomDirs != 1 {
		t.Fatalf("room dirs = %d, want exactly 1 (no duplicates)", roomDirs)
	}
}

func openConversationsForTest(root string) *repoconversation.ConversationRepository {
	return repoconversation.NewConversationRepository(filepath.Join(root, "conversations"))
}

func TestWriterConversationUnresolvableAgentBlocks(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStartMulti(t, lease, root)
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	// No agents imported: the conversation's owner cannot resolve.
	records := []domain.ConversationRecord{
		conversationRecordFor("cv1", "ag-missing", "fox", messageRecordFor("cv1", "mm1", 1, "user", "text", "hi")),
		conversationRecordFor("cv2", "", "otter", messageRecordFor("cv2", "mm2", 1, "user", "text", "hi")),
	}
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceConversations, Payload: domain.SurfacePayload{Conversations: records}})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if outcome.Counts.Failed != 1 || outcome.Counts.Imported != 1 {
		t.Fatalf("counts = %+v", outcome.Counts)
	}
	found := false
	for _, issue := range outcome.Issues {
		if issue.Code == "DEPENDENCY_MISSING" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing DEPENDENCY_MISSING: %+v", outcome.Issues)
	}
	// The blocked room's messages count as blocked, never imported.
	messages := outcome.Derived[domain.SurfaceMessages]
	if messages.Blocked != 1 || messages.Imported != 1 {
		t.Fatalf("messages derived = %+v", messages)
	}
}

func channelHistoryRecordFor(i int) domain.ChannelHistoryRecord {
	return domain.ChannelHistoryRecord{
		Source:  domain.SourceRef{Kind: "channel-message", IDParts: []string{fmt.Sprintf("chat@g.us/msg-%d", i)}},
		Channel: "whatsapp", ChatID: "chat@g.us", Sender: "sender@g.us",
		AtMs: 1700000000000 + int64(i), Group: true, Text: fmt.Sprintf("scale %d", i),
		Raw: []byte("{}"), Live: false, Receipt: "",
	}
}

func TestWriterCrashWindowResumeReplaysLedger(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)
	input.Selection = domain.Selection{
		Requested: []domain.SurfaceID{domain.SurfaceChannelHistory},
		Effective: []domain.SurfaceID{domain.SurfaceChannelHistory},
	}

	// Drive 300 objects through the shared object lifecycle, then abandon the
	// run mid-surface: the snapshot stopped at the 250-object flush and the
	// trailing 50 objects exist only in the ledger. This is the crash window
	// the batching introduces and only the replay can recover it.
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	importOne := func(w *Repository, i int) (domain.ImportedObject, error) {
		record := channelHistoryRecordFor(i)
		canonical := strings.Join(record.Source.IDParts, "|")
		target := domain.TargetRef{Kind: "channel-message", ID: record.Channel + "/" + canonical}
		write := func() error {
			parts := strings.Split(canonical, "/")
			if len(parts) != 2 {
				return fmt.Errorf("%w: bad canonical ref", errItemFailure)
			}
			return repochatindex.New(w.db).Save(ctx, drepo.ChatMessage{
				Channel: record.Channel, Chat: record.ChatID, ID: parts[1],
				Sender: record.Sender, At: msTime(record.AtMs), Group: true,
				Text: record.Text, Raw: record.Raw,
			})
		}
		return w.importObject(ctx, domain.SurfaceChannelHistory, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return w.chatMessageDigest(ctx, record)
		})
	}
	for i := range 300 {
		if _, err := importOne(writer, i); err != nil {
			t.Fatalf("object %d: %v", i, err)
		}
	}
	// Abandon: no surface boundary, no FinishRun.
	store := control.NewStore(root)
	idMapBefore, _, _ := store.ReadIDMap()
	ledgerBefore, _, _ := store.ReadLedger()
	t.Logf("abandoned: snapshot has %d bindings, ledger has %d entries", len(idMapBefore.Bindings), len(ledgerBefore))
	if len(idMapBefore.Bindings) >= 300 {
		t.Fatalf("snapshot is not stale — the crash window is untested: %d bindings", len(idMapBefore.Bindings))
	}

	resume := NewRepository()
	if _, err := resume.StartRun(ctx, input); err != nil {
		t.Fatalf("resume StartRun: %v", err)
	}
	if got := resume.committedKindCount("channel-message"); got != 300 {
		t.Fatalf("replayed committed count = %d, want 300", got)
	}
	// Re-present the first 300 plus 200 new through the real surface path.
	all := make([]domain.ChannelHistoryRecord, 500)
	for i := range all {
		all[i] = channelHistoryRecordFor(i)
	}
	outcome, err := resume.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceChannelHistory, Payload: domain.SurfacePayload{ChannelHistory: all}})
	if err != nil {
		t.Fatalf("resume import: %v", err)
	}
	skipped := 0
	committed := 0
	for _, object := range outcome.Objects {
		switch object.State {
		case domain.LedgerSkipped:
			skipped++
		case domain.LedgerCommitted:
			committed++
		}
	}
	if skipped != 300 || committed != 200 {
		t.Fatalf("skipped = %d committed = %d, want 300/200", skipped, committed)
	}
	if outcome.Counts.Imported != 500 {
		t.Fatalf("imported = %d, want 500", outcome.Counts.Imported)
	}
	// Zero duplicate bindings: exactly 500 unique keys.
	idMapAfter, _, _ := store.ReadIDMap()
	seen := map[string]bool{}
	for _, binding := range idMapAfter.Bindings {
		key, _ := binding.Source.Key()
		if seen[key] {
			t.Fatalf("duplicate binding for %s", key)
		}
		seen[key] = true
	}
	if len(idMapAfter.Bindings) != 500 {
		t.Fatalf("bindings = %d, want 500", len(idMapAfter.Bindings))
	}
	// No duplicate target rows.
	var rows int64
	if err := resume.db.QueryRow(`SELECT count(*) FROM chat_messages`).Scan(&rows); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rows != 500 {
		t.Fatalf("chat_messages rows = %d, want 500", rows)
	}
	// The bundle validates after the terminal receipt.
	if err := resume.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptComplete, Surfaces: resume.run.receipt.Surfaces, Verify: domain.VerifyResult{Status: domain.VerifyNotRun, Checks: []domain.VerifyCheck{}}, Warnings: []string{}}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	receipt, _, _ := store.ReadReceipt()
	finalMap, _, _ := store.ReadIDMap()
	finalLedger, _, _ := store.ReadLedger()
	if err := domain.ValidateBundle(receipt, finalMap, finalLedger); err != nil {
		t.Fatalf("final bundle invalid: %v", err)
	}
}

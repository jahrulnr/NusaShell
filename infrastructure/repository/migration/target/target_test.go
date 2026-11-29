package target

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
)

func scratchDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "bl34-target-test-")
	if err != nil {
		t.Skipf("synthetic /var/tmp is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestPlanWorkspacePathsUsesTargetCaseFold(t *testing.T) {
	root := filepath.Join(scratchDir(t), "workspace", "source")
	windowsOrdinal := func(a, b string) int {
		return strings.Compare(strings.ToUpper(a), strings.ToUpper(b))
	}
	paths, err := PlanWorkspacePaths(root, []string{"Alpha.txt", "nested/beta.txt"}, windowsOrdinal)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || !strings.HasPrefix(paths[0], root+string(filepath.Separator)) {
		t.Fatalf("planned paths = %v", paths)
	}
	if _, err := PlanWorkspacePaths(root, []string{"Alpha.txt", "alpha.txt"}, windowsOrdinal); !errors.Is(err, domain.ErrPathCaseCollision) {
		t.Fatalf("case collision error = %v", err)
	}
	if _, err := PlanWorkspacePaths(root, []string{"../escape"}, windowsOrdinal); !errors.Is(err, domain.ErrSourcePathEscape) {
		t.Fatalf("escape error = %v", err)
	}
}

func TestResolveConfigMatchesCanonicalStorageAndRejectsUnsafeSourceName(t *testing.T) {
	base := scratchDir(t)
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	targetRoot := filepath.Join(base, "storage")
	workspaceRoot := filepath.Join(home, "nusashell", "workspace")
	configPath := filepath.Join(base, "config.json")
	raw := `{"storage":{"dir":"` + filepath.ToSlash(targetRoot) + `"},"boss":{"workspace":"` + filepath.ToSlash(workspaceRoot) + `"}}`
	if err := os.WriteFile(configPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := NewRepository().ResolveConfig(context.Background(), targetRoot, configPath, "safe-source")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.StorageRoot != targetRoot || resolved.WorkspaceRoot != workspaceRoot || resolved.WorkspaceChild != filepath.Join(workspaceRoot, "safe-source") {
		t.Fatalf("resolved config = %+v", resolved)
	}
	if _, err := NewRepository().ResolveConfig(context.Background(), targetRoot, configPath, "CON"); !errors.Is(err, domain.ErrWorkspaceNameInvalid) {
		t.Fatalf("unsafe name error = %v", err)
	}
	if _, err := NewRepository().ResolveConfig(context.Background(), filepath.Join(base, "other"), configPath, "safe-source"); !errors.Is(err, domain.ErrTargetConfigInvalid) {
		t.Fatalf("storage mismatch error = %v", err)
	}
}

func TestResolveConfigMissingFileTreatsIntoAsAuthoritative(t *testing.T) {
	base := scratchDir(t)
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	targetRoot := filepath.Join(base, "storage")
	resolved, err := NewRepository().ResolveConfig(context.Background(), targetRoot, filepath.Join(base, "missing.json"), "source")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ConfigExists || resolved.StorageRoot != targetRoot || resolved.WorkspaceRoot != filepath.Join(home, "nusashell", "workspace") {
		t.Fatalf("resolved config = %+v", resolved)
	}
}

func TestInspectReportsCorruptMarkerBeforePopulatedTarget(t *testing.T) {
	root := scratchDir(t)
	markerDir := filepath.Join(root, "migrations")
	if err := os.Mkdir(markerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(markerDir, "in-progress.json"), []byte(`{"formatVersion":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sentinel"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewRepository().Inspect(context.Background(), root, domain.StorageIdentity{Path: root, Volume: "dev", File: "inode"})
	if !errors.Is(err, domain.ErrMarkerCorrupt) {
		t.Fatalf("marker error = %v", err)
	}
}

func TestInspectPopulatedTargetWithoutReceiptIsNotEmpty(t *testing.T) {
	root := scratchDir(t)
	if err := os.WriteFile(filepath.Join(root, "sentinel"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	inspection, err := NewRepository().Inspect(context.Background(), root, domain.StorageIdentity{Path: root, Volume: "dev", File: "inode"})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Empty || inspection.Receipt != nil {
		t.Fatalf("inspection = %+v", inspection)
	}
}

func TestInspectRejectsSymlinkedMigrationsParent(t *testing.T) {
	base := scratchDir(t)
	targetRoot := filepath.Join(base, "target")
	outside := filepath.Join(base, "outside-controls")
	if err := os.MkdirAll(targetRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	identity := control.Identity{Path: targetRoot, Volume: "dev", File: "inode"}
	writeEmptyReceiptBundle(t, outside, identity, targetRoot, filepath.Join(base, "workspace"), filepath.Join(base, "workspace", "source"))
	if err := os.Symlink(outside, filepath.Join(targetRoot, "migrations")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err := NewRepository().Inspect(context.Background(), targetRoot, domain.StorageIdentity{Path: targetRoot, Volume: "dev", File: "inode"})
	if !errors.Is(err, domain.ErrMarkerCorrupt) {
		t.Fatalf("symlinked control parent error = %v", err)
	}
}

func TestInspectAcceptsCaseAliasWithSameVolumeAndFileIdentity(t *testing.T) {
	root := scratchDir(t)
	alias := strings.ToUpper(root)
	identity := control.Identity{Path: alias, Volume: "dev", File: "inode"}
	writeEmptyReceiptBundle(t, root, identity, root, filepath.Join(root, "workspace"), filepath.Join(root, "workspace", "source"))
	inspection, err := NewRepository().Inspect(context.Background(), root, domain.StorageIdentity{Path: root, Volume: "dev", File: "inode"})
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Receipt == nil {
		t.Fatal("case-alias receipt was not admitted")
	}
}

func TestInspectRejectsZeroObjectReceiptWithNonControlContent(t *testing.T) {
	root := scratchDir(t)
	identity := control.Identity{Path: root, Volume: "dev", File: "inode"}
	writeEmptyReceiptBundle(t, root, identity, root, filepath.Join(root, "workspace"), filepath.Join(root, "workspace", "source"))
	if err := os.WriteFile(filepath.Join(root, "unexplained-sentinel"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewRepository().Inspect(context.Background(), root, domain.StorageIdentity{Path: root, Volume: "dev", File: "inode"})
	if !errors.Is(err, domain.ErrStateConflict) {
		t.Fatalf("non-control content error = %v", err)
	}
}

func writeEmptyReceiptBundle(t *testing.T, root string, identity control.Identity, storageRoot, workspaceRoot, workspaceChild string) {
	t.Helper()
	now := time.Now().UTC()
	started := now.Add(-time.Minute)
	surfaces := control.NewSurfaceResults()
	for _, surface := range []control.SurfaceID{control.SurfaceAgents, control.SurfaceSecrets} {
		surfaces[surface] = control.SurfaceResult{State: control.SurfaceComplete, Issues: []control.Issue{}}
	}
	for _, surface := range control.ExcludedSurfaces() {
		surfaces[surface] = control.SurfaceResult{State: control.SurfaceExcluded, Issues: []control.Issue{}}
	}
	receipt := control.Receipt{
		FormatVersion: control.FormatVersion, MigrationID: strings.Repeat("a", 32), Revision: 1, Status: control.ReceiptComplete,
		Source: control.SourceDescriptor{Kind: control.SourceKind, Root: filepath.Join(root, "source"), SchemaVersion: 14, Fingerprint: control.SourceFingerprint{
			DBSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64),
			SecretKeyHMAC: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SecretKeyPresent: false, SchemaVersion: 14,
		}},
		Target:     control.TargetDescriptor{Identity: identity, StorageRoot: storageRoot, WorkspaceRoot: workspaceRoot, WorkspaceChild: workspaceChild},
		Selection:  control.Selection{Requested: []control.SurfaceID{control.SurfaceAgents}, Effective: []control.SurfaceID{control.SurfaceAgents, control.SurfaceSecrets}},
		PlanDigest: strings.Repeat("d", 64), StartedAt: started, UpdatedAt: now, FinishedAt: &now,
		Surfaces: surfaces, Verify: control.VerifyResult{Status: control.VerifyPass, Checks: []control.VerifyCheck{}},
		Artifacts: control.Artifacts{Receipt: control.ReceiptPath, IDMap: control.IDMapPath, Ledger: control.LedgerPath, PreviousReceipts: []string{}},
	}
	receiptRaw, err := control.MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	idMap := control.IDMap{FormatVersion: control.FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: now, Bindings: []control.IDBinding{}}
	idMapRaw, err := control.MarshalIDMap(idMap)
	if err != nil {
		t.Fatal(err)
	}
	controlDir := filepath.Join(root, "migrations", "nusamation")
	if err := os.MkdirAll(controlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, raw := range map[string][]byte{
		filepath.Join(controlDir, "receipt.json"): append(receiptRaw, '\n'),
		filepath.Join(controlDir, "id-map.json"):  append(idMapRaw, '\n'),
		filepath.Join(controlDir, "ledger.jsonl"): {},
	} {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

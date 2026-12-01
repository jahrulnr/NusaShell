package nusamation

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func TestProjectsExtractsRowsInSourceOrder(t *testing.T) {
	root := scratchDir(t)
	projects := []nusamationtest.Project{
		{ID: "src-b", Name: "Beta", RootPaths: []string{"/var/tmp/beta", "/var/tmp/beta-extra"}, Pinned: true, CreatedAtMs: 1712345678901, UpdatedAtMs: 1712345679999},
		{ID: "src-a", Name: "Alpha", RootPaths: []string{"/var/tmp/alpha"}, CreatedAtMs: 1, UpdatedAtMs: 2},
	}
	if err := nusamationtest.Write(root, projects); err != nil {
		t.Fatal(err)
	}
	records, issues, err := NewReader().Projects(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("valid projects produced issues: %+v", issues)
	}
	if len(records) != 2 {
		t.Fatalf("len(records) = %d, want 2: %+v", len(records), records)
	}
	for i, want := range projects {
		got := records[i]
		if got.Source.Kind != "project" || len(got.Source.IDParts) != 1 || got.Source.IDParts[0] != want.ID ||
			got.Name != want.Name || got.Pinned != want.Pinned || got.CreatedAtMs != want.CreatedAtMs || got.UpdatedAtMs != want.UpdatedAtMs {
			t.Fatalf("record[%d] = %+v, want project %+v", i, got, want)
		}
		if len(got.RootPaths) != len(want.RootPaths) {
			t.Fatalf("record[%d] paths = %v", i, got.RootPaths)
		}
		for j := range want.RootPaths {
			if got.RootPaths[j] != want.RootPaths[j] {
				t.Fatalf("record[%d] path[%d] = %q, want %q", i, j, got.RootPaths[j], want.RootPaths[j])
			}
		}
	}
}

func TestProjectsRejectsInvalidRowsAsUnsupportedSnapshotItems(t *testing.T) {
	root := scratchDir(t)
	if err := nusamationtest.Write(root, []nusamationtest.Project{{ID: "valid", Name: "Valid", RootPaths: []string{"/var/tmp/valid"}, CreatedAtMs: 1, UpdatedAtMs: 2}}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, paths string }{
		{"bad-json", `not-json`},
		{"relative", `["relative/path"]`},
		{"empty", `[]`},
	} {
		if _, err := db.Exec(`INSERT INTO projects(id,name,root_paths,pinned,created_at,updated_at) VALUES(?,?,?,?,?,?)`, row.id, row.id, row.paths, 0, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	records, issues, err := NewReader().Projects(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 3 {
		t.Fatalf("reader issues = %+v, want three unsupported rows", issues)
	}
	for _, issue := range issues {
		if issue.Code != "UNSUPPORTED_FIELD" || issue.Field != "root_paths" || issue.Source == nil {
			t.Fatalf("reader issue = %+v", issue)
		}
	}
	if len(records) != 1 || records[0].Source.IDParts[0] != "valid" {
		t.Fatalf("invalid rows leaked into extraction: %+v", records)
	}
	snapshot, err := NewReader().Read(t.Context(), root, []domain.SurfaceID{domain.SurfaceProjects})
	if err != nil {
		t.Fatal(err)
	}
	counts := snapshot.Counts[domain.SurfaceProjects]
	if counts.Source != 4 || counts.Unsupported != 3 || counts.Imported != 1 {
		t.Fatalf("project counts = %+v, want 4 source/3 unsupported/1 importable", counts)
	}
	snapshotIssues := snapshot.Issues[domain.SurfaceProjects]
	if len(snapshotIssues) != 3 {
		t.Fatalf("project issues = %+v", snapshotIssues)
	}
	for _, issue := range snapshotIssues {
		if issue.Code != "UNSUPPORTED_FIELD" || issue.Field != "root_paths" || issue.Source == nil {
			t.Fatalf("project issue = %+v", issue)
		}
	}
}

func TestProjectsRefusesUncleanSnapshot(t *testing.T) {
	root := scratchDir(t)
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nusamation.db-wal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewReader().Projects(t.Context(), root); !errors.Is(err, domain.ErrSourceSnapshotNotClean) {
		t.Fatalf("WAL error = %v", err)
	}
}

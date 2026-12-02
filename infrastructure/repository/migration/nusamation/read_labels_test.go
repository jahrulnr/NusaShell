package nusamation

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// The labels surface counts conversations, not labelled conversations. The
// writer mints a label for an empty source label, so the dry-run must count
// the unlabelled room as well, or it disagrees with the import.
func TestReadCountsEveryRoomAsLabelObject(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversations(id,agent_id,label) VALUES('cv1','ag1','fox'),('cv2','ag1','')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewReader().Read(context.Background(), root, portableSelection())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	labels := snapshot.Counts[domain.SurfaceLabels]
	if labels.Source != 2 || labels.Imported != 2 || labels.Unsupported != 0 {
		t.Fatalf("labels counts = %+v, want source 2, imported 2, unsupported 0", labels)
	}
}

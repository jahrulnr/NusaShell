package repomemorymaintenance

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) (*Repository, func()) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	return New(db), func() { db.Close() }
}

func TestLoadSaveRoundTrip(t *testing.T) {
	ctx := t.Context()
	r, done := open(t)
	defer done()

	// The migration seeds the row: a fresh load is a never-ran pass.
	m, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status() != enum.MaintenanceNever || m.AttemptedDay() != "" || !m.LastOKAt().IsZero() {
		t.Fatalf("fresh load %+v", m)
	}

	attempted := time.Date(2026, 3, 10, 3, 0, 0, 0, time.UTC)
	m.Attempt(attempted)
	m.Finish(attempted.Add(time.Minute), enum.MaintenanceOK, nil)
	if err := r.Save(ctx, m); err != nil {
		t.Fatal(err)
	}

	got, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.MaintenanceOK || got.AttemptedDay() != "2026-03-10" ||
		!got.AttemptedAt().Equal(attempted) || !got.LastOKAt().Equal(attempted.Add(time.Minute)) ||
		got.LastError() != "" {
		t.Fatalf("round trip %+v", got)
	}

	got.Finish(attempted.Add(2*time.Minute), enum.MaintenanceFailed, nil)
	if err := r.Save(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status() != enum.MaintenanceFailed || !again.LastOKAt().Equal(attempted.Add(time.Minute)) {
		t.Fatalf("failed round trip %+v", again)
	}
}

package repoexecsession

import (
	"path/filepath"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// What a server recorded is what the next one reads, and an ended session
// leaves nothing. Two rooms may hold the same session id.
func TestRecordsOutliveTheServer(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	at := time.UnixMilli(1_798_800_000_123)
	local := drepo.ExecSession{ConversationID: "c_1", SessionID: 1234, Label: "Run the server", Wake: true, PID: 42, ProcessStart: "boot/99", StartedAt: at}
	remote := drepo.ExecSession{ConversationID: "c_2", SessionID: 1234, Label: "make", Remote: true, StartedAt: at.Add(time.Second)}
	ended := drepo.ExecSession{ConversationID: "c_1", SessionID: 5678, Label: "true", StartedAt: at}
	r := New(db)
	for _, s := range []drepo.ExecSession{remote, ended, local} {
		if err := r.Put(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // forgetting one that is gone is no error
		if err := r.Delete(ctx, "c_1", 5678); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := New(db).List(ctx)
	if err != nil || len(got) != 2 || got[0] != local || got[1] != remote {
		t.Fatalf("list = %+v, %v", got, err)
	}
}

package admin

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMigrateChannelHistoryScale imports 5,000 channel-history rows, verifies,
// and re-runs as an idempotent no-op. The wall time is logged; the bound is
// generous on purpose so only a re-introduced per-object rewrite or scan
// fails it.
func TestMigrateChannelHistoryScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	fixture := newMigrationFixture(t)
	writeE2ESecretKey(t, fixture.source)
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO whatsapp_messages(chat_jid,message_id,sender_jid,timestamp_ms,from_me,is_group,text,raw_json) VALUES('chat@g.us',?,'',?,0,1,?, '{}')`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5000; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("msg-%d", i), 1700000000000+int64(i), fmt.Sprintf("scale message %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db.Close()

	start := time.Now()
	code, stdout, stderr := migrateArgv(fixture, "--only", "channel-history")
	elapsed := time.Since(start)
	t.Logf("5000-object channel-history import wall time: %s", elapsed)
	if code != 0 {
		t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "channel-history: complete (imported 5000") {
		t.Fatalf("stdout missing 5000 imported:\n%s", stdout)
	}
	if elapsed > 120*time.Second {
		t.Fatalf("import took %s — per-object rewrite or scan regression", elapsed)
	}

	code, stdout, stderr = migrateArgv(fixture, "--only", "channel-history", "--verify")
	if code != 0 {
		t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	start = time.Now()
	code, stdout, stderr = migrateArgv(fixture, "--only", "channel-history")
	t.Logf("idempotent re-run wall time: %s", time.Since(start))
	if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
		t.Fatalf("second run code=%d stdout tail=%s stderr=%s", code, tailOf(stdout), stderr)
	}
}

func tailOf(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

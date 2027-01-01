package migration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repoboardvector "github.com/jahrulnr/nusashell/infrastructure/repository/boardvector"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	repofilevector "github.com/jahrulnr/nusashell/infrastructure/repository/filevector"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repothreadvector "github.com/jahrulnr/nusashell/infrastructure/repository/threadvector"
	"github.com/jahrulnr/nusashell/migration"
)

// fsUpTo rebuilds the migration set without the files numbered above
// limit, so a database can be opened exactly at that schema version.
func fsUpTo(t *testing.T, limit int) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		num, _, _ := strings.Cut(e.Name(), "_")
		v := 0
		for _, ch := range num {
			v = v*10 + int(ch-'0')
		}
		if v > limit {
			continue
		}
		body, err := fs.ReadFile(migration.Files, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = &fstest.MapFile{Data: body}
	}
	return out
}

func columnNames(t *testing.T, migrations fs.FS, path, table string) []string {
	t.Helper()
	db, err := store.Open(context.Background(), path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, name)
	}
	return cols
}

// Migration 0031 applies cleanly on a database already at 0030 (the
// owner's live database, which applied 0028–0030 before this change
// existed): the brief and model columns land on both contact tables
// with their defaults.
// releasedRecordingInput mirrors the relevant 0.2.0 InputDoc wire shape:
// Annotations and Attachments were omitempty slices, and Recording was a
// pointer with omitempty. Nil slices therefore disappear from a recording-only
// accepted payload rather than becoming JSON null or empty arrays.
type releasedRecordingInput struct {
	Kind        string            `json:"kind"`
	Origin      string            `json:"origin"`
	Annotations []json.RawMessage `json:"annotations,omitempty"`
	Recording   *struct {
		ID      string
		Status  string
		Summary string
	} `json:"recording,omitempty"`
	Attachments []json.RawMessage `json:"attachments,omitempty"`
}

func recordingPayload(t *testing.T, recording struct{ ID, Status, Summary string }, attachments, annotations []json.RawMessage) string {
	t.Helper()
	body, err := json.Marshal(releasedRecordingInput{Kind: "send", Origin: "owner", Recording: &struct {
		ID      string
		Status  string
		Summary string
	}{recording.ID, recording.Status, recording.Summary}, Attachments: attachments, Annotations: annotations})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func migrateFrom66(t *testing.T, seed func(*sql.DB)) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "migration-0067.db")
	db, err := store.Open(t.Context(), path, fsUpTo(t, 66))
	if err != nil {
		t.Fatal(err)
	}
	seed(db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func omitRecordingPayloadField(t *testing.T, payload, field string) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		t.Fatal(err)
	}
	recording, ok := doc["recording"].(map[string]any)
	if !ok {
		t.Fatalf("recording payload = %s", payload)
	}
	delete(recording, field)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func insertQueue(t *testing.T, db *sql.DB, id, text, payload string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO input_queue(input_id,room_id,room_generation,origin,room_seq,text,payload,payload_hash,accepted_at,status) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, "room", "gen", "app", 1, text, payload, "hash-"+id, 1, "waiting"); err != nil {
		t.Fatal(err)
	}
}

func TestMigration0067BrowserRecordingTakeoutThreadViews(t *testing.T) {
	db := migrateFrom66(t, func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO thread_views(key,document,updated_at) VALUES('has','{"recording":{"id":"r"},"text":"draft","nested":{"keep":true}}',1),('plain','{"text":"plain","nested":{"keep":true}}',2)`); err != nil {
			t.Fatal(err)
		}
	})
	var has, plain string
	if err := db.QueryRow(`SELECT document FROM thread_views WHERE key='has'`).Scan(&has); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT document FROM thread_views WHERE key='plain'`).Scan(&plain); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(has), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["recording"]; ok || doc["text"] != "draft" || doc["nested"].(map[string]any)["keep"] != true {
		t.Fatalf("converted document = %s", has)
	}
	if plain != `{"text":"plain","nested":{"keep":true}}` {
		t.Fatalf("unchanged document = %s", plain)
	}
}

func TestMigration0067BrowserRecordingTakeoutQueueTextAndRecordingOnly(t *testing.T) {
	db := migrateFrom66(t, func(db *sql.DB) {
		insertQueue(t, db, "text", "keep this", recordingPayload(t, struct{ ID, Status, Summary string }{"r1", "done", "sum"}, nil, nil))
		for _, tc := range []struct {
			id   string
			rec  struct{ ID, Status, Summary string }
			omit string
		}{
			{"full", struct{ ID, Status, Summary string }{"r2", "stopped", "summary"}, ""},
			{"no-summary", struct{ ID, Status, Summary string }{"r3", "done", ""}, "Summary"},
			{"no-status", struct{ ID, Status, Summary string }{"r4", "", ""}, "Status"},
		} {
			payload := recordingPayload(t, tc.rec, nil, nil)
			if tc.omit != "" {
				payload = omitRecordingPayloadField(t, payload, tc.omit)
			}
			if strings.Contains(payload, `"attachments"`) || strings.Contains(payload, `"annotations"`) {
				t.Fatalf("released nil slices unexpectedly serialized: %s", payload)
			}
			insertQueue(t, db, tc.id, "", payload)
		}
		insertQueue(t, db, "attachments", "", recordingPayload(t, struct{ ID, Status, Summary string }{"r5", "done", ""}, []json.RawMessage{json.RawMessage(`{"uri":"u"}`)}, nil))
		insertQueue(t, db, "annotations", "", recordingPayload(t, struct{ ID, Status, Summary string }{"r6", "done", ""}, nil, []json.RawMessage{json.RawMessage(`{"pickId":"p"}`)}))
	})
	rows, err := db.Query(`SELECT input_id,text,payload FROM input_queue ORDER BY input_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]struct{ text, payload string }{}
	for rows.Next() {
		var id string
		var v struct{ text, payload string }
		if err := rows.Scan(&id, &v.text, &v.payload); err != nil {
			t.Fatal(err)
		}
		got[id] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got["text"].text != "keep this" {
		t.Fatalf("text with recording changed: %#v", got["text"])
	}
	for id, want := range map[string]string{"full": "Browser recording r2 (stopped)\n\nsummary", "no-summary": "Browser recording r3 (done)", "no-status": "Browser recording r4", "attachments": "", "annotations": ""} {
		if got[id].text != want {
			t.Errorf("%s text = %q want %q", id, got[id].text, want)
		}
		if strings.Contains(got[id].payload, `"recording"`) {
			t.Errorf("%s payload retains recording: %s", id, got[id].payload)
		}
	}
	if strings.Contains(got["text"].payload, `"recording"`) {
		t.Fatalf("recording key remains: %s", got["text"].payload)
	}
}

func TestMigration0067BrowserRecordingTakeoutInvalidAndEmptyDocuments(t *testing.T) {
	db := migrateFrom66(t, func(db *sql.DB) {
		for i, doc := range []string{"{invalid", ""} {
			id := []string{"invalid", "empty"}[i]
			if _, err := db.Exec(`INSERT INTO thread_views(key,document,updated_at) VALUES(?,?,?)`, id, doc, i); err != nil {
				t.Fatal(err)
			}
			insertQueue(t, db, id, "", doc)
		}
	})
	for _, tc := range []struct{ table, keyCol, id string }{{"thread_views", "key", "invalid"}, {"thread_views", "key", "empty"}, {"input_queue", "input_id", "invalid"}, {"input_queue", "input_id", "empty"}} {
		var got string
		if err := db.QueryRow(`SELECT CASE WHEN ? = 'thread_views' THEN (SELECT document FROM thread_views WHERE key=?) ELSE (SELECT payload FROM input_queue WHERE input_id=?) END`, tc.table, tc.id, tc.id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := "{invalid"
		if tc.id == "empty" {
			want = ""
		}
		if got != want {
			t.Errorf("%s/%s = %q want %q", tc.table, tc.id, got, want)
		}
	}
}

func TestMigration0067BrowserRecordingTakeoutPreservesNullableDocuments(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE thread_views(key TEXT, document TEXT, updated_at INTEGER); CREATE TABLE input_queue(text TEXT, payload TEXT); INSERT INTO thread_views VALUES('null',NULL,1),('empty','',2),('invalid','{invalid',3); INSERT INTO input_queue VALUES('',NULL),('',''),('','{invalid');`); err != nil {
		t.Fatal(err)
	}
	script, err := fs.ReadFile(migration.Files, "0067_browser_recording_takeout.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatalf("nullable document migration: %v", err)
	}
	for _, tc := range []struct {
		table, column, keyColumn, key string
		want                          sql.NullString
	}{
		{"thread_views", "document", "key", "null", sql.NullString{}},
		{"thread_views", "document", "key", "empty", sql.NullString{String: "", Valid: true}},
		{"thread_views", "document", "key", "invalid", sql.NullString{String: "{invalid", Valid: true}},
		{"input_queue", "payload", "rowid", "1", sql.NullString{}},
		{"input_queue", "payload", "rowid", "2", sql.NullString{String: "", Valid: true}},
		{"input_queue", "payload", "rowid", "3", sql.NullString{String: "{invalid", Valid: true}},
	} {
		var got sql.NullString
		query := `SELECT ` + tc.column + ` FROM ` + tc.table + ` WHERE ` + tc.keyColumn + `=?`
		if err := db.QueryRow(query, tc.key).Scan(&got); err != nil {
			t.Fatalf("%s row %s: %v", tc.table, tc.key, err)
		}
		if got != tc.want {
			t.Errorf("%s row %s = %#v, want %#v", tc.table, tc.key, got, tc.want)
		}
	}
}

func TestMigration0031AppliesOn0030(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 30))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `INSERT INTO contacts(id,name,notes,policy,created_at,updated_at) VALUES('c1','Ana','','trusted',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for table, _ := range map[string]bool{"contacts": true, "contact_groups": true} {
		found := false
		for _, col := range columnNames(t, fsUpTo(t, 31), path, table) {
			if col == "brief" || col == "model" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s lacks brief/model after upgrade", table)
		}
		// Reopen once per table check; the second open must stay a no-op.
	}
	// The pre-existing row reads back with the defaults.
	db2, err := store.Open(context.Background(), path, fsUpTo(t, 31))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var brief, model string
	if err := db2.QueryRowContext(context.Background(), `SELECT brief, model FROM contacts WHERE id='c1'`).Scan(&brief, &model); err != nil {
		t.Fatal(err)
	}
	if brief != "" || model != "{}" {
		t.Fatalf("defaults: brief %q model %q", brief, model)
	}
	var version int
	if err := db2.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 31 {
		t.Fatalf("user_version = %d, want 31", version)
	}
}

// Migration 0032 applies on a database at 0031: a stored custom policy
// without a guard block gains all checkpoints on, a policy that already
// has one keeps it, groups gain the default guard column, and the audit
// table lands.
func TestMigration0032AppliesOn0031(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 31))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO access_policies(id,rules) VALUES('noguard','{"tools":[],"runtimes":["harness"]}')`,
		`INSERT INTO access_policies(id,rules) VALUES('hasguard','{"guard":{"input":true,"prompt":"keep me"}}')`,
		`INSERT INTO contact_groups(channel,chat_id,name,ceiling,member_default,created_at) VALUES('telegram','-1','Team','trusted','refuse',1)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var guard string
	if err := db2.QueryRowContext(ctx, `SELECT json_extract(rules,'$.guard') FROM access_policies WHERE id='noguard'`).Scan(&guard); err != nil {
		t.Fatal(err)
	}
	if guard != `{"input":true,"tool":true,"reply":true}` {
		t.Fatalf("backfilled guard = %s", guard)
	}
	if err := db2.QueryRowContext(ctx, `SELECT json_extract(rules,'$.guard.prompt') FROM access_policies WHERE id='hasguard'`).Scan(&guard); err != nil {
		t.Fatal(err)
	}
	if guard != "keep me" {
		t.Fatalf("existing guard overwritten: %q", guard)
	}
	if err := db2.QueryRowContext(ctx, `SELECT guard FROM contact_groups WHERE channel='telegram' AND chat_id='-1'`).Scan(&guard); err != nil {
		t.Fatal(err)
	}
	if guard != `{"input":true,"tool":true,"reply":true}` {
		t.Fatalf("group guard = %s", guard)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 32 {
		t.Fatalf("user_version = %d, want 32", version)
	}
}

// Migration 0033 applies on a database at 0032: contact_requests gains
// chat_name (default ”), at version 33.
func TestMigration0033AppliesOn0032(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_requests(channel,external_id,chat_id,name,is_group,first_at,last_at,count) VALUES('telegram','9','-1','Ana',1,1,1,2)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 33))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var chatName string
	if err := db2.QueryRowContext(ctx, `SELECT chat_name FROM contact_requests WHERE external_id='9'`).Scan(&chatName); err != nil {
		t.Fatal(err)
	}
	if chatName != "" {
		t.Fatalf("default chat_name = %q", chatName)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 33 {
		t.Fatalf("user_version = %d, want 33", version)
	}
}

// Migration 0034 applies on a database at 0033: the model_calls ledger
// lands with its columns and indexes, at version 34, and a second open
// is a no-op.
func TestMigration0034AppliesOn0033(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 33))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(context.Background(), path, fsUpTo(t, 34))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	want := []string{
		"id", "at_ms", "conversation_id", "runtime", "runtime_id", "model", "purpose",
		"stream", "failed", "status_code", "error_kind", "error", "finish_reason",
		"input", "cache_read", "cache_write", "output", "cost_usd", "duration_ms",
		"ttft_ms", "request_bytes", "messages", "tools", "tool_schema_bytes",
	}
	cols := columnNames(t, fsUpTo(t, 34), path, "model_calls")
	if len(cols) != len(want) {
		t.Fatalf("model_calls columns = %v, want %v", cols, want)
	}
	for i, w := range want {
		if cols[i] != w {
			t.Fatalf("column %d = %q, want %q (all: %v)", i, cols[i], w, cols)
		}
	}
	var version int
	if err := db2.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 34 {
		t.Fatalf("user_version = %d, want 34", version)
	}
	// The runtime/purpose vocabulary is enforced by the schema itself.
	if _, err := db2.ExecContext(context.Background(), `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(1,'studio','x','turn')`); err == nil {
		t.Fatal("runtime CHECK accepted 'studio'; studio calls are never recorded")
	}
	if _, err := db2.ExecContext(context.Background(), `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(1,'harness','x','bogus')`); err == nil {
		t.Fatal("purpose CHECK accepted 'bogus'")
	}
}

// Migration 0035 applies on a database at 0034: guard_decisions gains
// the decision's confidence column, at version 35, and rows written
// before it read 0.
func TestMigration0035AppliesOn0034(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 34))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO guard_decisions(id,at_ms,conversation_id,channel,contact_id,contact_name,checkpoint,decision,reason,failed,latency_ms,input_tokens,output_tokens,model,resolution) VALUES('g1',1,'c1','telegram','ct1','Ana','input','allow','ok',0,5,1,1,'m','')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 35))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var conf float64
	if err := db2.QueryRowContext(ctx, `SELECT confidence FROM guard_decisions WHERE id='g1'`).Scan(&conf); err != nil {
		t.Fatal(err)
	}
	if conf != 0 {
		t.Fatalf("pre-existing row confidence = %v, want 0", conf)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 35 {
		t.Fatalf("user_version = %d, want 35", version)
	}
}

// 0036 closes every proposal still pending — nothing waits for the owner once
// the loop applies its changes — as a retirement that holds no name, and
// leaves decided rows as they were.
func TestMigration0036ClosesPendingSkillProposals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 35))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, row := range []struct{ id, status, reason string }{
		{"sprop_pending", "pending", ""},
		{"sprop_dismissed", "dismissed", "not useful"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO skill_proposals (id, op, kind, name, evidence, evidence_kind, status, dismiss_reason, created_at, decided_at)
			VALUES (?, 'create', 'method', ?, 'e', 'quote', ?, ?, 1, ?)`, row.id, row.id, row.status, row.reason, map[bool]int{true: 0, false: 5}[row.status == "pending"]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 36))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var status, reason string
	var open, decided int
	if err := db2.QueryRowContext(ctx, `SELECT status, dismiss_reason, decided_open, decided_at FROM skill_proposals WHERE id = 'sprop_pending'`).Scan(&status, &reason, &open, &decided); err != nil {
		t.Fatal(err)
	}
	if status != "dismissed" || !strings.HasPrefix(reason, "superseded: ") || open != 0 || decided == 0 {
		t.Fatalf("pending row became %s %q open=%d decided=%d", status, reason, open, decided)
	}
	if err := db2.QueryRowContext(ctx, `SELECT status, dismiss_reason FROM skill_proposals WHERE id = 'sprop_dismissed'`).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "dismissed" || reason != "not useful" {
		t.Fatalf("a decided row moved: %s %q", status, reason)
	}
	var previous string
	var reverted int
	if err := db2.QueryRowContext(ctx, `SELECT previous_file, reverted_at FROM skill_proposals WHERE id = 'sprop_dismissed'`).Scan(&previous, &reverted); err != nil {
		t.Fatal(err)
	}
	if previous != "" || reverted != 0 {
		t.Fatalf("new columns default to %q and %d", previous, reverted)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 36 {
		t.Fatalf("user_version = %d, want 36", version)
	}
}

// 0037 makes the guard binary: a decision written as escalate reads deny,
// and the owner-resolution column is gone.
func TestMigration0037MakesGuardBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 36))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, row := range []struct{ id, decision, resolution string }{
		{"g_escalated", "escalate", "allowed"},
		{"g_denied", "deny", ""},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO guard_decisions(id,at_ms,conversation_id,channel,contact_id,contact_name,checkpoint,decision,reason,failed,latency_ms,input_tokens,output_tokens,model,resolution) VALUES(?,1,'c1','telegram','ct1','Ana','input',?,'ok',0,5,1,1,'m',?)`, row.id, row.decision, row.resolution); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 37))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	for id, want := range map[string]string{"g_escalated": "deny", "g_denied": "deny"} {
		var decision string
		if err := db2.QueryRowContext(ctx, `SELECT decision FROM guard_decisions WHERE id=?`, id).Scan(&decision); err != nil {
			t.Fatal(err)
		}
		if decision != want {
			t.Fatalf("%s decision = %q, want %q", id, decision, want)
		}
	}
	for _, col := range columnNames(t, fsUpTo(t, 37), path, "guard_decisions") {
		if col == "resolution" {
			t.Fatal("guard_decisions kept its resolution column")
		}
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 37 {
		t.Fatalf("user_version = %d, want 37", version)
	}
}

// 0038 adds the per-channel chat intake rule (ADR-0015 §7): every existing
// channel row reads queue, and only the two modes are storable.
func TestMigration0038AddsChannelIntake(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 37))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender) VALUES('whatsapp','guest')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var intake, rule string
	if err := db2.QueryRowContext(ctx, `SELECT intake, unknown_sender FROM contact_channel_rules WHERE channel='whatsapp'`).Scan(&intake, &rule); err != nil {
		t.Fatal(err)
	}
	if intake != "queue" || rule != "guest" {
		t.Fatalf("existing row = %q/%q, want queue/guest", intake, rule)
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender,intake) VALUES('telegram','refuse','fast')`); err == nil {
		t.Fatal("the intake CHECK accepted an unknown mode")
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	// Every migration file runs in order, so the schema ends at the newest
	// version this build carries.
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// 0069 adds the per-channel replies rule (ADR-0015 §9): every existing
// channel row reads final, the other rules on the row are untouched, and
// only the two modes are storable.
func TestMigration0069AddsChannelReplies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 68))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender,intake) VALUES('whatsapp','guest','steer')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var replies, intake, rule string
	if err := db2.QueryRowContext(ctx, `SELECT replies, intake, unknown_sender FROM contact_channel_rules WHERE channel='whatsapp'`).Scan(&replies, &intake, &rule); err != nil {
		t.Fatal(err)
	}
	if replies != "final" || intake != "steer" || rule != "guest" {
		t.Fatalf("existing row = %q/%q/%q, want final/steer/guest", replies, intake, rule)
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender,intake,replies) VALUES('telegram','refuse','queue','fast')`); err == nil {
		t.Fatal("the replies CHECK accepted an unknown mode")
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	// Every migration file runs in order, so the schema ends at the newest
	// version this build carries.
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// newestVersion is the highest migration number the build embeds.
func newestVersion(t *testing.T) int {
	t.Helper()
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	newest := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		num, _, _ := strings.Cut(e.Name(), "_")
		v := 0
		for _, ch := range num {
			v = v*10 + int(ch-'0')
		}
		if v > newest {
			newest = v
		}
	}
	return newest
}

// 0039 gives contacts and groups an Off switch (ADR-0015 §1) without losing
// what an existing install already holds: every stored record stays enabled,
// and a group's updated_at starts at its created_at.
func TestMigration0039AddsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 38))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,brief,model,policy,access_override,created_at,updated_at)
		VALUES('contact_a','Budi','','','{}','trusted','{}',100,150)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_groups(channel,chat_id,name,ceiling,member_default,created_at)
		VALUES('whatsapp','120363@g.us','Old','trusted','guest',200)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var cEnabled int
	var ua int64
	if err := db2.QueryRowContext(ctx, `SELECT enabled, updated_at FROM contacts WHERE id='contact_a'`).Scan(&cEnabled, &ua); err != nil {
		t.Fatal(err)
	}
	if cEnabled != 1 || ua != 150 {
		t.Fatalf("migrated contact enabled=%d updated=%d, want 1/150", cEnabled, ua)
	}
	var gEnabled int64
	var gCreated, gUpdated int64
	if err := db2.QueryRowContext(ctx, `SELECT enabled, created_at, updated_at FROM contact_groups WHERE chat_id='120363@g.us'`).Scan(&gEnabled, &gCreated, &gUpdated); err != nil {
		t.Fatal(err)
	}
	if gEnabled != 1 || gCreated != 200 || gUpdated != 200 {
		t.Fatalf("migrated group enabled=%d created=%d updated=%d, want 1/200/200", gEnabled, gCreated, gUpdated)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// 0040 adds project instructions (#58): a database migrated from 0039 keeps
// its project rows — every other column unchanged — and gains an empty
// instructions column.
func TestMigration0040AddsProjectInstructions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 39))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,folders,pinned,created_at,updated_at)
		VALUES('p_old','Old','["/work/old"]',1,100,200)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var name, folders, instructions string
	var pinned int
	var created, updated int64
	if err := db2.QueryRowContext(ctx, `SELECT name, folders, instructions, pinned, created_at, updated_at FROM projects WHERE id='p_old'`).
		Scan(&name, &folders, &instructions, &pinned, &created, &updated); err != nil {
		t.Fatal(err)
	}
	if name != "Old" || folders != `["/work/old"]` || pinned != 1 || created != 100 || updated != 200 {
		t.Fatalf("migrated project name=%q folders=%q pinned=%d created=%d updated=%d", name, folders, pinned, created, updated)
	}
	if instructions != "" {
		t.Fatalf("migrated project instructions = %q, want empty", instructions)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0041 applies on a database at 0040: model_calls gains the output
// estimate marker and measured output span, appended after the 0034 columns,
// and rows written before it read zero for both.
func TestMigration0041AddsModelCallEstimates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 40))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose,output) VALUES(1,'agent','claude','turn',5)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, fsUpTo(t, 41))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	want := []string{
		"id", "at_ms", "conversation_id", "runtime", "runtime_id", "model", "purpose",
		"stream", "failed", "status_code", "error_kind", "error", "finish_reason",
		"input", "cache_read", "cache_write", "output", "cost_usd", "duration_ms",
		"ttft_ms", "request_bytes", "messages", "tools", "tool_schema_bytes",
		"output_estimated", "output_span_ms",
	}
	cols := columnNames(t, fsUpTo(t, 41), path, "model_calls")
	if len(cols) != len(want) {
		t.Fatalf("model_calls columns = %v, want %v", cols, want)
	}
	for i, w := range want {
		if cols[i] != w {
			t.Fatalf("column %d = %q, want %q (all: %v)", i, cols[i], w, cols)
		}
	}
	var outputEstimated, outputSpanMS int
	if err := db2.QueryRowContext(ctx, `SELECT output_estimated, output_span_ms FROM model_calls WHERE runtime_id='claude'`).Scan(&outputEstimated, &outputSpanMS); err != nil {
		t.Fatal(err)
	}
	if outputEstimated != 0 || outputSpanMS != 0 {
		t.Fatalf("pre-existing row estimate columns = %d/%d, want 0/0", outputEstimated, outputSpanMS)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 41 {
		t.Fatalf("user_version = %d, want 41", version)
	}
}

// Migration 0042 applies on a database at 0041: skill_proposals gains the
// manifest columns, and a single-file proposal written by the released
// version still reads intact in the new model. The pre-image the old row
// carries is its previous_file; files and previous_files stay empty, which
// the code of that release read as the SKILL.md-only skill it was. The
// table itself is dropped by 0087 with the loop it served.
func TestMigration0042KeepsReleasedSkillProposalIntact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 41))
	if err != nil {
		t.Fatal(err)
	}
	// The shape a released build wrote: an accepted patch whose revert
	// pre-image is the exact SKILL.md it replaced.
	previous := "---\nname: release-notes\ndescription: Use when writing release notes\n---\n\n## Steps\n1. read the log\n2. group by area\n"
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_proposals
		(id, op, kind, name, description, body, reason, evidence, evidence_kind,
		 target_name, target_digest, target_level, status, accepted_path, accepted_level,
		 previous_file, created_at, decided_at, decided_open)
		VALUES('sprop_released','patch','method','release-notes','Use when writing release notes',
		 '## Steps
1. read the log
2. group by area and week','revert test',
		 'write release notes like the last one','quote',
		 'release-notes','abc123','agent','accepted','nusashell/release-notes/SKILL.md','agent',
		 ?, 1700000000, 1700000001, 1)`, previous); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	cols := columnNames(t, fsUpTo(t, 42), path, "skill_proposals")
	var hasFiles, hasPrevious bool
	for _, c := range cols {
		hasFiles = hasFiles || c == "files"
		hasPrevious = hasPrevious || c == "previous_files"
	}
	if !hasFiles || !hasPrevious {
		t.Fatalf("skill_proposals columns = %v, want files and previous_files", cols)
	}

	// The database is carried through every later migration before the
	// takeout — 0051's sources column among them — and the released row is
	// read back at the last schema that still has the table: 0087 drops it
	// with the loop it served.
	db2, err := store.Open(ctx, path, fsUpTo(t, 86))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	var files, previousFiles, previousFile, status, op string
	if err := db2.QueryRowContext(ctx, `SELECT files, previous_files, previous_file, status, op
		FROM skill_proposals WHERE id = 'sprop_released'`).
		Scan(&files, &previousFiles, &previousFile, &status, &op); err != nil {
		t.Fatalf("reading the released row: %v", err)
	}
	if files != "" || previousFiles != "" {
		t.Fatalf("released row manifests = %q / %q, want empty", files, previousFiles)
	}
	if previousFile != previous {
		t.Fatalf("previous_file = %q, want the stored pre-image", previousFile)
	}
	if status != "accepted" || op != "patch" {
		t.Fatalf("row = %s/%s, want the accepted patch it was", status, op)
	}
}

// Migration 0046 repairs the one stored shape the current draft rule
// refuses: a patch whose body still opens with the frontmatter the writer
// rendered from the row's own name and description. The strip fires only on
// a byte-for-byte duplicate of that block — a row whose embedded description
// drifted from the column keeps its body untouched.
func TestMigration0046StripsStoredBodyFrontmatter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 45))
	if err != nil {
		t.Fatal(err)
	}
	name, desc := "release-notes", "Use when writing release notes"
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n## Steps\n1. read the log\n2. group by area and week"
	previous := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n## Steps\n1. read the log\n2. group by area\n"
	insert := `INSERT INTO skill_proposals
		(id, op, kind, name, description, body, reason, evidence, evidence_kind,
		 target_name, target_digest, target_level, status, accepted_path, accepted_level,
		 previous_file, created_at, decided_at, decided_open)
		VALUES(?, 'patch', 'method', ?, ?, ?, 'revert test',
		 'write release notes like the last one', 'quote',
		 ?, 'abc123', 'agent', 'accepted', 'nusashell/' || ? || '/SKILL.md', 'agent',
		 ?, 1700000000, 1700000001, 1)`
	if _, err := db.ExecContext(ctx, insert, "sprop_embedded", name, desc, body, name, name, previous); err != nil {
		t.Fatal(err)
	}
	// A second row whose embedded description differs from the column is not
	// the duplicated block: the guard must leave it alone.
	drifted := "---\nname: drifted-skill\ndescription: Use when writing drifted notes\n---\n\n## Steps\n1. read the log\n2. group by area"
	if _, err := db.ExecContext(ctx, insert, "sprop_drifted", "drifted-skill", "Use when writing drifted skill notes", drifted, "drifted-skill", "drifted-skill", previous); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// The row is read at the last schema that still has the table: 0087
	// drops it with the loop it served.
	db2, err := store.Open(ctx, path, fsUpTo(t, 86))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var got, gotName, gotDesc, gotStatus, gotEvidenceKind, gotPrevious string
	if err := db2.QueryRowContext(ctx, `SELECT body, name, description, status, evidence_kind, previous_file FROM skill_proposals WHERE id = 'sprop_embedded'`).
		Scan(&got, &gotName, &gotDesc, &gotStatus, &gotEvidenceKind, &gotPrevious); err != nil {
		t.Fatal(err)
	}
	if got != "## Steps\n1. read the log\n2. group by area and week" {
		t.Fatalf("body = %q, want the frontmatter block stripped", got)
	}
	if !strings.HasPrefix(got, "## Steps") {
		t.Fatalf("body does not start at ## Steps: %q", got)
	}
	if gotName != name || gotDesc != desc || gotStatus != "accepted" || gotEvidenceKind != "quote" || gotPrevious != previous {
		t.Fatalf("row drifted: name=%q desc=%q status=%q evidence=%q previous=%q", gotName, gotDesc, gotStatus, gotEvidenceKind, gotPrevious)
	}
	var drift string
	if err := db2.QueryRowContext(ctx, `SELECT body FROM skill_proposals WHERE id = 'sprop_drifted'`).Scan(&drift); err != nil {
		t.Fatal(err)
	}
	if drift != drifted {
		t.Fatalf("a non-duplicating body was rewritten: %q", drift)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 86 {
		t.Fatalf("user_version = %d, want 86", version)
	}
}

// Migration 0048 applies on a database at 0047 (#97): the scope row's
// iterations column is dropped — live rows carry 0, so nothing is lost —
// while every other scope field survives, and the per-room counters land in
// their own table.
func TestMigration0048DropsScopeIterations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 47))
	if err != nil {
		t.Fatal(err)
	}
	// A row as 0043–0047 wrote it, with a nonzero count so the drop proves it
	// discards only that column.
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_review_state
		(scope, label, iterations, last_pass_at, last_result, last_reason,
		 last_change_id, room_id, in_flight_until, last_calls, last_input_tokens, last_output_tokens)
		VALUES ('p1', 'Alpha', 9, 1700000000, 'applied', '', 'sprop_1', 'c_review', 0, 12, 172596, 2604)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// The row is read at the last schema that still has the table: 0087
	// drops it with the loop it served.
	db2, err := store.Open(ctx, path, fsUpTo(t, 86))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	for _, col := range columnNames(t, fsUpTo(t, 86), path, "skill_review_state") {
		if col == "iterations" {
			t.Fatal("skill_review_state still carries iterations")
		}
	}
	var scope, label, result, roomID string
	var calls, input, output int
	if err := db2.QueryRowContext(ctx,
		`SELECT scope, label, last_result, room_id, last_calls, last_input_tokens, last_output_tokens
		 FROM skill_review_state WHERE scope = 'p1'`).
		Scan(&scope, &label, &result, &roomID, &calls, &input, &output); err != nil {
		t.Fatalf("the scope row did not survive the drop: %v", err)
	}
	if scope != "p1" || label != "Alpha" || result != "applied" || roomID != "c_review" ||
		calls != 12 || input != 172596 || output != 2604 {
		t.Fatalf("scope row drifted: %q %q %q %q %d %d %d", scope, label, result, roomID, calls, input, output)
	}
	var table string
	if err := db2.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'skill_review_room_iterations'`).Scan(&table); err != nil {
		t.Fatalf("the per-room table is missing: %v", err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 86 {
		t.Fatalf("user_version = %d, want 86", version)
	}
}

// Migration 0050 applies on a database at 0049 (#129): automations gain
// fusion_id with an empty default — a pre-existing automation and its run
// history carry over untouched, and the row still scans through the
// repository.
func TestMigration0050AddsAutomationFusion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 49))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO automations
		(id, name, prompt, agent_id, provider_id, model_id, schedule_kind, cron, run_at, timezone, events, thread,
		 conversation_id, project_id, notify_channel, notify_chat, notify_thread, next_id, gate_when, quiet,
		 expires_at, enabled, next_run_at, created_at, updated_at, version)
		VALUES ('au_1', 'Nightly', 'Summarize', 'claude', '', '', 'cron', '0 9 * * *', 0, 'UTC', '', 'same',
		 'c_kept', '', '', '', '', '', '', 0, 0, 1, 1700000000000000000, 1700000000000000000, 1700000000000000000, 3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO automation_runs
		(id, automation_id, scheduled_at, started_at, ended_at, conversation_id, event, status, note,
		 quiet, skipped, final_hash, cause_run_id, next_run_id)
		VALUES ('run_1', 'au_1', 1700000000000000000, 1700000000000000000, 1700000001000000000, 'c_kept', '', 'completed', '',
		 0, 0, '', '', '')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var fusion string
	if err := db2.QueryRowContext(ctx, `SELECT fusion_id FROM automations WHERE id = 'au_1'`).Scan(&fusion); err != nil {
		t.Fatalf("fusion_id missing after 0050: %v", err)
	}
	if fusion != "" {
		t.Fatalf("pre-existing automation fusion_id = %q, want empty", fusion)
	}
	var conv, status string
	if err := db2.QueryRowContext(ctx, `SELECT conversation_id, status FROM automation_runs WHERE id = 'run_1'`).
		Scan(&conv, &status); err != nil {
		t.Fatalf("run history did not survive: %v", err)
	}
	if conv != "c_kept" || status != "completed" {
		t.Fatalf("run row drifted: %q %q", conv, status)
	}
	// The repository reads the migrated row: agent runtime, kept thread.
	repo := repoautomation.New(db2)
	au, err := repo.Get(ctx, "au_1")
	if err != nil {
		t.Fatalf("repository cannot read the migrated automation: %v", err)
	}
	if au.AgentID() != "claude" || au.FusionID() != "" || au.ConversationID() != "c_kept" || au.Version() != 3 {
		t.Fatalf("migrated automation = agent %q fusion %q conv %q version %d",
			au.AgentID(), au.FusionID(), au.ConversationID(), au.Version())
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

func TestMigration0052AddsTicketBlockers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 51))
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range []struct{ id, title string }{{"tk_a", "A"}, {"tk_b", "B"}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO board_tickets
			(id, project_id, number, title, body, kind, status, priority, labels, files,
			 reporter_kind, reporter_id, reporter_name, created_at, updated_at)
			VALUES (?, 'p_1', ?, ?, '', 'task', 'todo', 'medium', '[]', '[]', 'owner', '', 'Owner', 1, 1)`,
			row.id, i+1, row.title); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	want := []string{"blocked_ticket_id", "blocker_ticket_id", "created_by_kind", "created_by_id", "created_by_name", "created_at"}
	got := columnNames(t, migration.Files, path, "board_ticket_blockers")
	for _, col := range want {
		found := false
		for _, g := range got {
			found = found || g == col
		}
		if !found {
			t.Fatalf("board_ticket_blockers missing column %q (have %v)", col, got)
		}
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO board_ticket_blockers
		(blocked_ticket_id, blocker_ticket_id, created_by_kind, created_by_id, created_by_name, created_at)
		VALUES ('tk_b', 'tk_a', 'thread', 'c_1', 'fox', 1)`); err != nil {
		t.Fatalf("link insert: %v", err)
	}
	// The FK refuses a link to a missing ticket and a self-link.
	if _, err := db2.ExecContext(ctx, `INSERT INTO board_ticket_blockers (blocked_ticket_id, blocker_ticket_id, created_at) VALUES ('tk_b', 'tk_ghost', 1)`); err == nil {
		t.Fatal("FK accepted a missing blocker")
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO board_ticket_blockers (blocked_ticket_id, blocker_ticket_id, created_at) VALUES ('tk_a', 'tk_a', 1)`); err == nil {
		t.Fatal("CHECK accepted a self-link")
	}
	var n int
	if err := db2.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_ticket_blockers`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("links = %d err=%v, want 1", n, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0056 applies on a database at 0055 (#243): fusions gain the
// wait settings — a five-minute target and progress-unlimited waits — and
// a row written before it keeps every field it had.
func TestMigration0056AddsFusionWaitSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 55))
	if err != nil {
		t.Fatal(err)
	}
	// The shape a released build wrote: an agent lead with session options
	// and a provider sidekick with an effort.
	if _, err := db.ExecContext(ctx, `INSERT INTO fusions
		(id, name, description, lead_agent_id, lead_agent_model, lead_provider_id, lead_model_id,
		 lead_effort, lead_options, sidekick_agent_id, sidekick_agent_model, sidekick_provider_id,
		 sidekick_model_id, sidekick_effort, sidekick_options, created_at, updated_at)
		VALUES ('fusion_old', 'Old Pair', 'kept summary', 'claude', 'opus', '', '',
		 '', '[{"id":"mode","value":"plan"}]', '', '', 'gw', 'm1', 'high', '', 100, 200)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var target int
	var unlimited int
	if err := db2.QueryRowContext(ctx, `SELECT wait_target_minutes, wait_unlimited_with_progress FROM fusions WHERE id = 'fusion_old'`).
		Scan(&target, &unlimited); err != nil {
		t.Fatalf("wait columns missing after 0056: %v", err)
	}
	if target != 5 || unlimited != 1 {
		t.Fatalf("migrated wait settings = %d/%d, want 5/1", target, unlimited)
	}
	var name, desc, leadAgent, leadModel, leadOptions, sideProvider, sideModel, sideEffort string
	var created, updated int64
	if err := db2.QueryRowContext(ctx, `SELECT name, description, lead_agent_id, lead_agent_model, lead_options,
		sidekick_provider_id, sidekick_model_id, sidekick_effort, created_at, updated_at
		FROM fusions WHERE id = 'fusion_old'`).
		Scan(&name, &desc, &leadAgent, &leadModel, &leadOptions, &sideProvider, &sideModel, &sideEffort, &created, &updated); err != nil {
		t.Fatal(err)
	}
	if name != "Old Pair" || desc != "kept summary" || leadAgent != "claude" || leadModel != "opus" ||
		leadOptions != `[{"id":"mode","value":"plan"}]` || sideProvider != "gw" || sideModel != "m1" ||
		sideEffort != "high" || created != 100 || updated != 200 {
		t.Fatalf("migrated row drifted: %q %q %q %q %q %q %q %q %d %d",
			name, desc, leadAgent, leadModel, leadOptions, sideProvider, sideModel, sideEffort, created, updated)
	}
	// The repository hydrates the migrated row with the defaults.
	f, err := repofusion.New(db2).Get(ctx, "fusion_old")
	if err != nil {
		t.Fatalf("repository cannot read the migrated fusion: %v", err)
	}
	if f.WaitTargetMinutes() != 5 || !f.WaitUnlimitedWithProgress() {
		t.Fatalf("hydrated wait settings = %d/%v, want 5/true", f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress())
	}
	if f.Name() != "Old Pair" || len(f.Lead().Options()) != 1 || f.Sidekick().Effort() != "high" {
		t.Fatalf("hydrated fusion drifted: %+v", f)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0057 applies on a database at 0056 (#256): chat_messages keeps
// every row it had — the media columns are VIRTUAL, so nothing is
// backfilled — and the generated projection answers through the repository.
func TestMigration0057AddsChatMedia(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 56))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, text, raw string }{
		{"M1", "[Image]", `{"imageMessage":{"mimetype":"image/jpeg"}}`},
		{"M2", "lihat", `{"extendedTextMessage":{"text":"lihat","contextInfo":{"stanzaID":"Q1","quotedMessage":{"imageMessage":{"mimetype":"image/png"}}}}}`},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO chat_messages
			(channel, chat_id, message_id, at_ms, text, raw, is_live)
			VALUES ('whatsapp', '1@s.whatsapp.net', ?, 1700000000000, ?, ?, 1)`,
			row.id, row.text, row.raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var n int
	if err := db2.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows after 0057 = %d, %v; want 2", n, err)
	}
	ix := repochatindex.New(db2)
	m1, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "M1")
	if err != nil {
		t.Fatal(err)
	}
	if m1.Text != "[Image]" || len(m1.Media) != 1 || m1.Media[0].Kind != "image" || m1.Media[0].MediaType != "image/jpeg" || m1.Media[0].Quoted {
		t.Fatalf("M1 = %+v", m1)
	}
	m2, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "M2")
	if err != nil {
		t.Fatal(err)
	}
	if len(m2.Media) != 1 || m2.Media[0].ID != "Q1" || m2.Media[0].Kind != "image" || !m2.Media[0].Quoted {
		t.Fatalf("M2 media = %+v", m2.Media)
	}
	page, err := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Kind: "image", Limit: 10})
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("kind image page = %+v, %v", page, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0059 applies on a database at 0058 (#271): thread_message_vectors
// starts empty and answers through the repository — upsert by
// (conversation_id, seq), window-ordered reads, and the model sweep.
func TestMigration0059AddsThreadMessageVectors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 58))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	vecs := repothreadvector.New(db2)
	at := time.UnixMilli(1700000000000)
	if err := vecs.PutThreadVectors(ctx, []drepo.ThreadVector{
		{ConversationID: "c1", Seq: 0, Model: "prov/m1", Vector: []float32{1, 0}, CreatedAt: at},
		{ConversationID: "c1", Seq: 1, Model: "prov/m1", Vector: []float32{0, 1}, CreatedAt: at.Add(time.Second)},
		{ConversationID: "", Seq: -1, Model: "prov/m1", Vector: []float32{}, CreatedAt: at.Add(-time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := vecs.ThreadVectors(ctx, "prov/m1", []string{"c1"}, 10)
	if err != nil || len(rows) != 2 || rows[0].Seq != 1 {
		t.Fatalf("window rows = %+v, %v; want seq 1 first", rows, err)
	}
	all, err := vecs.ThreadVectors(ctx, "prov/m1", nil, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("all-conversations rows = %+v, %v; want the sentinel excluded", all, err)
	}
	floor, ok, err := vecs.ThreadVectorFloor(ctx, "prov/m1")
	if err != nil || !ok || !floor.Equal(at.Add(-time.Hour)) {
		t.Fatalf("floor = %v, %v, %v; want the sentinel's created_at", floor, ok, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0061 applies on a database at 0060 (#272): board_ticket_vectors
// starts empty and answers through the repository — upsert by ticket_id and
// model-scoped reads.
func TestMigration0061AddsBoardTicketVectors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 60))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	vecs := repoboardvector.New(db2)
	at := time.UnixMilli(1700000000000)
	if err := vecs.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m1", Vector: []float32{1, 0}, UpdatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	row, ok, err := vecs.BoardTicketVector(ctx, "t1")
	if err != nil || !ok || row.Model != "prov/m1" || len(row.Vector) != 2 {
		t.Fatalf("row = %+v, %v, %v", row, ok, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

func TestMigration0062AddsFileSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 61))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	vecs := repofilevector.New(db2)
	if err := vecs.SetFileConsent(ctx, "/w", true); err != nil {
		t.Fatal(err)
	}
	if on, err := vecs.FileConsent(ctx, "/w"); err != nil || !on {
		t.Fatalf("consent = %v, %v", on, err)
	}
	if err := vecs.PutFileChunks(ctx, []drepo.FileChunkVector{
		{Root: "/w", Path: "a.txt", StartLine: 1, EndLine: 2, FileHash: "h", Model: "m", Vector: []float32{1, 0}},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := vecs.FileChunkVectors(ctx, "/w", "m", 10)
	if err != nil || len(rows) != 1 || rows[0].Path != "a.txt" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0063 applies on a database at 0062: model_calls is rebuilt so
// the purpose CHECK also admits the five media kinds. Every row written
// before the rebuild survives unchanged, an old purpose still inserts, and
// a media purpose now does.
func TestMigration0063AdmitsMediaPurposes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 62))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose,input,output,cost_usd) VALUES(1,'harness','prov','m','turn',10,5,0.001)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(2,'agent','claude','m','utility')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var n int
	if err := db2.QueryRowContext(ctx, `SELECT COUNT(*) FROM model_calls`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("model_calls rows after rebuild = %d, want 2", n)
	}
	var cost float64
	if err := db2.QueryRowContext(ctx, `SELECT cost_usd FROM model_calls WHERE purpose='turn'`).Scan(&cost); err != nil || cost != 0.001 {
		t.Fatalf("pre-existing row cost = %v, %v — rows must survive unchanged", cost, err)
	}
	for _, p := range []string{"image", "video", "speech", "transcription", "music"} {
		if _, err := db2.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(3,'harness','prov','m',?)`, p); err != nil {
			t.Fatalf("purpose %q rejected after rebuild: %v", p, err)
		}
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(4,'harness','prov','m','bogus')`); err == nil {
		t.Fatal("purpose CHECK still accepts 'bogus'")
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0064 applies on a database at 0063: it creates memory_learned
// with its kind CHECK, adds personas.learned_style defaulting to 0, and
// sets it to 1 on a stored 'default' persona row — the shipped default
// keeps its learned style. No personas row is seeded by the schema, so
// the UPDATE only reaches rows the owner already saved.
func TestMigration0064AddsMemoryLearned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 63))
	if err != nil {
		t.Fatal(err)
	}
	// A released install may hold owner-saved persona rows; the schema
	// itself seeds none.
	for _, id := range []string{"default", "agent"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO personas (id, name, created_at, updated_at) VALUES (?, ?, 1, 1)`, id, "n-"+id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	// The table exists and its CHECK rejects a bad kind.
	if _, err := db2.ExecContext(ctx, `INSERT INTO memory_learned (id, kind, text, evidence, created_at, updated_at) VALUES ('ll_1', 'about', 't', 'e', 1, 1)`); err != nil {
		t.Fatalf("about insert: %v", err)
	}
	if _, err := db2.ExecContext(ctx, `INSERT INTO memory_learned (id, kind, text, evidence, created_at, updated_at) VALUES ('ll_2', 'bogus', 't', 'e', 1, 1)`); err == nil {
		t.Fatal("kind CHECK accepted 'bogus'")
	}

	// learned_style: the stored 'default' row reads 1, any other 0.
	for id, want := range map[string]int{"default": 1, "agent": 0} {
		var got int
		if err := db2.QueryRowContext(ctx, `SELECT learned_style FROM personas WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("personas[%s].learned_style = %d, want %d", id, got, want)
		}
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0065 applies on a database at 0064: project rows written by a
// released install keep both memory scope gates enabled, and the columns
// are non-null so a project cannot read as an unknown third state.
func TestMigration0065AddsProjectMemoryAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,folders,pinned,created_at,updated_at,instructions)
		VALUES('p_old','Old','["/work/old"]',1,100,200,'')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var memoryGlobal, memoryProject, pinned int
	var instructions string
	if err := db2.QueryRowContext(ctx, `SELECT memory_global_enabled, memory_project_enabled, pinned, instructions FROM projects WHERE id='p_old'`).
		Scan(&memoryGlobal, &memoryProject, &pinned, &instructions); err != nil {
		t.Fatal(err)
	}
	if memoryGlobal != 1 || memoryProject != 1 || pinned != 1 || instructions != "" {
		t.Fatalf("migrated project memory gates = %d/%d pinned=%d instructions=%q, want 1/1 pinned=1 empty", memoryGlobal, memoryProject, pinned, instructions)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0066 renames an owner MCP server still named "media" — the name
// became reserved for the built-in server — and rewrites "media" entries in
// access grants to the new name, keeping array order.
func TestMigration0066ReservesMediaMCPName(t *testing.T) {
	ctx := context.Background()
	openAt0065 := func(t *testing.T) (string, *sql.DB) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "app.db")
		db, err := store.Open(ctx, path, fsUpTo(t, 65))
		if err != nil {
			t.Fatal(err)
		}
		return path, db
	}
	migrate0066 := func(t *testing.T, path string) *sql.DB {
		t.Helper()
		db, err := store.Open(ctx, path, migration.Files)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	insertServer := func(t *testing.T, db *sql.DB, id, name string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO mcp_servers(id,name,transport,command,args,url,enabled,created_at,updated_at)
			VALUES(?,?,'stdio','','[]','',1,100,200)`, id, name); err != nil {
			t.Fatal(err)
		}
	}
	insertContact := func(t *testing.T, db *sql.DB, id, override string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,policy,created_at,updated_at,brief,model,access_override,enabled,configured)
			VALUES(?,?,'','trusted',100,200,'','{}',?,1,1)`, id, id, override); err != nil {
			t.Fatal(err)
		}
	}
	grantNames := func(t *testing.T, db *sql.DB, query, arg string) string {
		t.Helper()
		var raw string
		if err := db.QueryRowContext(ctx, query, arg).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}

	t.Run("renames media and rewrites grants", func(t *testing.T) {
		path, db := openAt0065(t)
		insertServer(t, db, "mcp_MEDIA0000000000000000000000ABCDEF", "media")
		insertServer(t, db, "mcp_GITHUB0000000000000000000GH", "github")
		if _, err := db.ExecContext(ctx, `INSERT INTO access_policies(id,rules) VALUES
			('p1','{"mcpServers":["github","media","*"]}'),
			('p2','{"mcpServers":["media-owner"]}')`); err != nil {
			t.Fatal(err)
		}
		insertContact(t, db, "c_media", `{"mcpServers":["media"]}`)
		insertContact(t, db, "c_plain", `{}`)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		db2 := migrate0066(t, path)
		var name, id string
		if err := db2.QueryRowContext(ctx, `SELECT name,id FROM mcp_servers WHERE id='mcp_MEDIA0000000000000000000000ABCDEF'`).Scan(&name, &id); err != nil {
			t.Fatal(err)
		}
		if name != "media-owner" {
			t.Fatalf("renamed server = %q, want media-owner (id %s unchanged)", name, id)
		}
		if got := grantNames(t, db2, `SELECT json_extract(rules,'$.mcpServers') FROM access_policies WHERE id=?`, "p1"); got != `["github","media-owner","*"]` {
			t.Fatalf("p1 mcpServers = %s, want [\"github\",\"media-owner\",\"*\"]", got)
		}
		if got := grantNames(t, db2, `SELECT json_extract(rules,'$.mcpServers') FROM access_policies WHERE id=?`, "p2"); got != `["media-owner"]` {
			t.Fatalf("p2 mcpServers = %s, want [\"media-owner\"] untouched", got)
		}
		if got := grantNames(t, db2, `SELECT json_extract(access_override,'$.mcpServers') FROM contacts WHERE id=?`, "c_media"); got != `["media-owner"]` {
			t.Fatalf("c_media mcpServers = %s, want [\"media-owner\"]", got)
		}
		var override string
		if err := db2.QueryRowContext(ctx, `SELECT access_override FROM contacts WHERE id='c_plain'`).Scan(&override); err != nil {
			t.Fatal(err)
		}
		if override != "{}" {
			t.Fatalf("c_plain access_override = %s, want {}", override)
		}
	})

	t.Run("media-owner taken falls back to id suffix", func(t *testing.T) {
		path, db := openAt0065(t)
		insertServer(t, db, "mcp_MEDIA0000000000000000000000ABCDEF", "media")
		insertServer(t, db, "mcp_OWNER000000000000000000000OWN", "media-owner")
		if _, err := db.ExecContext(ctx, `INSERT INTO access_policies(id,rules) VALUES('p1','{"mcpServers":["media","media-owner"]}')`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		db2 := migrate0066(t, path)
		var name string
		if err := db2.QueryRowContext(ctx, `SELECT name FROM mcp_servers WHERE id='mcp_MEDIA0000000000000000000000ABCDEF'`).Scan(&name); err != nil {
			t.Fatal(err)
		}
		if name != "media-owner-abcdef" {
			t.Fatalf("renamed server = %q, want media-owner-abcdef", name)
		}
		if got := grantNames(t, db2, `SELECT json_extract(rules,'$.mcpServers') FROM access_policies WHERE id=?`, "p1"); got != `["media-owner-abcdef","media-owner"]` {
			t.Fatalf("p1 mcpServers = %s, want [\"media-owner-abcdef\",\"media-owner\"]", got)
		}
	})

	t.Run("no owner media leaves grants unchanged", func(t *testing.T) {
		path, db := openAt0065(t)
		insertServer(t, db, "mcp_GITHUB0000000000000000000GH", "github")
		if _, err := db.ExecContext(ctx, `INSERT INTO access_policies(id,rules) VALUES('p1','{"mcpServers":["media"]}')`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		db2 := migrate0066(t, path)
		if got := grantNames(t, db2, `SELECT json_extract(rules,'$.mcpServers') FROM access_policies WHERE id=?`, "p1"); got != `["media"]` {
			t.Fatalf("p1 mcpServers = %s, want [\"media\"] unchanged", got)
		}
	})

	t.Run("temp table is dropped", func(t *testing.T) {
		path, db := openAt0065(t)
		insertServer(t, db, "mcp_MEDIA0000000000000000000000ABCDEF", "media")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		db2 := migrate0066(t, path)
		var n int
		if err := db2.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_temp_master WHERE name='media_rename'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatal("media_rename temp table still exists")
		}
	})
}

// Migration 0068 strips the inert stored "browser" tool grant: the browser
// grant now opens a per-chat browser below the owner policy, so an
// owner-defined policy or a contact override may hold one nobody turned on
// knowingly. Owner-policy contacts keep their override; every other field
// of a touched document is unchanged.
func TestMigration0068ChatBrowserGrant(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 67))
	if err != nil {
		t.Fatal(err)
	}
	const customRules = `{"tools":["read_workspace","browser","network_egress"],"mcpServers":["x"],"folders":["/w"],"projects":["p"],"runtimes":["harness"],"memoryScope":"none","turnsPerDay":3}`
	const plainRules = `{"tools":["read_workspace"],"mcpServers":[],"folders":[],"projects":[],"runtimes":[],"memoryScope":"none","turnsPerDay":0}`
	if _, err := db.ExecContext(ctx, `INSERT INTO access_policies(id,rules) VALUES('custom',?),('plain',?)`, customRules, plainRules); err != nil {
		t.Fatal(err)
	}
	insertOverride := func(t *testing.T, id, policy, override string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,policy,created_at,updated_at,brief,model,access_override,enabled,configured)
			VALUES(?,?,'',?,100,200,'','{}',?,1,1)`, id, id, policy, override); err != nil {
			t.Fatal(err)
		}
	}
	insertOverride(t, "c_trusted", "trusted", `{"tools":["read_workspace","browser","network_egress"],"note":"keep"}`)
	insertOverride(t, "c_owner", "owner", `{"tools":["browser","network_egress"]}`)
	insertOverride(t, "c_notools", "trusted", `{"folders":["/tmp"]}`)
	insertOverride(t, "c_only", "guest", `{"tools":["browser"]}`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db2.Close() })

	// canon renders a JSON document with sorted keys so two spellings of
	// the same document compare equal.
	canon := func(t *testing.T, raw string) string {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		out, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	column := func(t *testing.T, query, arg string) string {
		t.Helper()
		var raw string
		if err := db2.QueryRowContext(ctx, query, arg).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}

	if got, want := column(t, `SELECT rules FROM access_policies WHERE id=?`, "custom"),
		canon(t, `{"tools":["read_workspace","network_egress"],"mcpServers":["x"],"folders":["/w"],"projects":["p"],"runtimes":["harness"],"memoryScope":"none","turnsPerDay":3}`); canon(t, got) != want {
		t.Fatalf("custom rules = %s, want browser stripped and every other field kept", got)
	}
	if got := column(t, `SELECT rules FROM access_policies WHERE id=?`, "plain"); got != plainRules {
		t.Fatalf("plain rules = %s, want byte-identical %s", got, plainRules)
	}

	trusted := `{"tools":["read_workspace","network_egress"],"note":"keep"}`
	if got, want := column(t, `SELECT access_override FROM contacts WHERE id=?`, "c_trusted"), canon(t, trusted); canon(t, got) != want {
		t.Fatalf("c_trusted override = %s, want %s", got, trusted)
	}
	if got := column(t, `SELECT access_override FROM contacts WHERE id=?`, "c_owner"); got != `{"tools":["browser","network_egress"]}` {
		t.Fatalf("c_owner override = %s, want the owner contact's browser grant kept", got)
	}
	if got := column(t, `SELECT access_override FROM contacts WHERE id=?`, "c_notools"); got != `{"folders":["/tmp"]}` {
		t.Fatalf("c_notools override = %s, want unchanged", got)
	}
	if got, want := column(t, `SELECT access_override FROM contacts WHERE id=?`, "c_only"), `{"tools":[]}`; canon(t, got) != want {
		t.Fatalf("c_only override = %s, want tools emptied to []", got)
	}
}

// 0070 adds the pre-run check columns and state table (#393): an automation
// row from the previous schema has no check, and its other fields are
// unchanged.
func TestMigration0070AddsAutomationChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 69))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO automations
		(id, name, prompt, schedule_kind, cron, timezone, thread, enabled, next_run_at, created_at, updated_at, version)
		VALUES('a1','Nightly','do it','cron','0 3 * * *','UTC','',1,123,100,200,7)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var name, prompt, cron, kind, target, when, pattern string
	var version int64
	if err := db2.QueryRowContext(ctx, `SELECT name, prompt, cron, check_kind, check_target, check_when, check_pattern, version
		FROM automations WHERE id='a1'`).Scan(&name, &prompt, &cron, &kind, &target, &when, &pattern, &version); err != nil {
		t.Fatal(err)
	}
	if name != "Nightly" || prompt != "do it" || cron != "0 3 * * *" || version != 7 {
		t.Fatalf("existing row changed: %q %q %q v%d", name, prompt, cron, version)
	}
	if kind != "" || target != "" || when != "" || pattern != "" {
		t.Fatalf("check = %q/%q/%q/%q, want all empty", kind, target, when, pattern)
	}
	var n int
	if err := db2.QueryRowContext(ctx, `SELECT COUNT(*) FROM automation_check_state`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	var version2 int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version2); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version2 != want {
		t.Fatalf("user_version = %d, want %d", version2, want)
	}
}

// 0071 adds the local-models-only flag to projects (#394): a project row
// from the previous schema reads as off, and its other fields are
// unchanged — existing projects keep every provider and agent they have.
func TestMigration0071AddsProjectLocalModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 70))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,folders,pinned,instructions,memory_global_enabled,memory_project_enabled,created_at,updated_at)
		VALUES('p_old','Old','["/work/old"]',1,'',1,1,100,200)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var name, folders, instructions string
	var pinned, memoryGlobal, memoryProject, localOnly int
	if err := db2.QueryRowContext(ctx, `SELECT name, folders, pinned, instructions, memory_global_enabled, memory_project_enabled, local_models_only
		FROM projects WHERE id='p_old'`).Scan(&name, &folders, &pinned, &instructions, &memoryGlobal, &memoryProject, &localOnly); err != nil {
		t.Fatal(err)
	}
	if name != "Old" || folders != `["/work/old"]` || pinned != 1 || instructions != "" || memoryGlobal != 1 || memoryProject != 1 {
		t.Fatalf("existing row changed: %q %q pinned=%d %q mem=%d/%d", name, folders, pinned, instructions, memoryGlobal, memoryProject)
	}
	if localOnly != 0 {
		t.Fatalf("local_models_only = %d, want 0 — old projects keep their providers", localOnly)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// 0072 deletes a stored marketplace row named nusashell-recommended: the name
// now belongs to the catalog embedded in the binary, which is never stored.
// Plugins installed from it keep their rows — only the marketplace listing
// goes away.
func TestMigration0072DeletesReservedMarketplaceRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 71))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO plugin_marketplaces(name,source,install_path,revision,added_at,updated_at)
		VALUES('nusashell-recommended','{"kind":"path","path":"/tmp/fake-recommended"}','marketplaces/nusashell-recommended','',100,200),
		      ('local-market','{"kind":"path","path":"/tmp/local"}','marketplaces/local-market','abc',100,200)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO plugins(id,version,source,install_path,enabled,installed_at,updated_at)
		VALUES('demo@nusashell-recommended','1.0.0','{"kind":"builtin","path":"demo"}','plugins/demo@nusashell-recommended',1,100,200)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var n int
	if err := db2.QueryRowContext(ctx, `SELECT COUNT(*) FROM plugin_marketplaces WHERE name='nusashell-recommended'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("reserved marketplace row survived migration: %d", n)
	}
	var installPath, revision string
	if err := db2.QueryRowContext(ctx, `SELECT install_path, revision FROM plugin_marketplaces WHERE name='local-market'`).Scan(&installPath, &revision); err != nil {
		t.Fatalf("unrelated marketplace row lost: %v", err)
	}
	if installPath != "marketplaces/local-market" || revision != "abc" {
		t.Fatalf("unrelated marketplace row changed: %q %q", installPath, revision)
	}
	var pluginSource, pluginPath string
	var enabled int
	if err := db2.QueryRowContext(ctx, `SELECT source, install_path, enabled FROM plugins WHERE id='demo@nusashell-recommended'`).Scan(&pluginSource, &pluginPath, &enabled); err != nil {
		t.Fatalf("plugin installed from the reserved marketplace lost: %v", err)
	}
	if pluginSource != `{"kind":"builtin","path":"demo"}` || pluginPath != "plugins/demo@nusashell-recommended" || enabled != 1 {
		t.Fatalf("plugin row changed: %q %q enabled=%d", pluginSource, pluginPath, enabled)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// 0073 adds cost_estimated to model_calls: a row written at 0072 keeps its
// reported cost and reads the flag 0 — every existing row holds a reported
// cost or none.
func TestMigration0073AddsCostEstimated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()
	db, err := store.Open(ctx, path, fsUpTo(t, 72))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose,input,output,cost_usd)
		VALUES(1,'harness','prov-1','m1','turn',10,5,0.25)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var cost float64
	var estimated int
	if err := db2.QueryRowContext(ctx, `SELECT cost_usd, cost_estimated FROM model_calls`).Scan(&cost, &estimated); err != nil {
		t.Fatal(err)
	}
	if cost != 0.25 || estimated != 0 {
		t.Fatalf("row after 0073 = cost %v estimated %d, want 0.25/0", cost, estimated)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0074 applies on a database at 0064 — the schema 0.2.0
// shipped: automations gains sandboxed defaulting to 0, so every stored
// automation keeps running unconfined (#395).
func TestMigration0074AutomationSandboxed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(context.Background(), path, fsUpTo(t, 64))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO automations(id,name,prompt,schedule_kind,timezone,thread,enabled,created_at,updated_at)
		VALUES('a1','Brief','Summarize','cron','UTC','new',1,1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var sandboxed int
	if err := db2.QueryRowContext(ctx, `SELECT sandboxed FROM automations WHERE id='a1'`).Scan(&sandboxed); err != nil {
		t.Fatal(err)
	}
	if sandboxed != 0 {
		t.Fatalf("migrated sandboxed = %d, want 0", sandboxed)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0075 applies on a database at 0074 — the schema 0.2.1
// shipped: plugin_accounts lands, and a released Email 1.0.0 builtin
// install moves its stored config into a "main" account row that points
// at the existing vault entry. The vault value itself never enters SQL.
func TestMigration0075PluginAccounts(t *testing.T) {
	ctx := context.Background()
	seed := func(db *sql.DB, emailConfig, emailVersion string) {
		t.Helper()
		for _, stmt := range []string{
			`INSERT INTO plugins(id,version,source,install_path,enabled,installed_at,updated_at,config)
				VALUES('email@nusashell-recommended','` + emailVersion + `','{"kind":"builtin","path":"email"}','cache/nusashell-recommended/email/` + emailVersion + `',1,1,1,'` + emailConfig + `')`,
			// Another builtin plugin must not be touched — the move names Email only.
			`INSERT INTO plugins(id,version,source,install_path,enabled,installed_at,updated_at,config)
				VALUES('home-assistant@nusashell-recommended','1.0.0','{"kind":"builtin","path":"home-assistant"}','cache/nusashell-recommended/home-assistant/1.0.0',1,1,1,'{"url":"http://ha.test"}')`,
			// A non-builtin source never takes the builtin account move.
			`INSERT INTO plugins(id,version,source,install_path,enabled,installed_at,updated_at,config)
				VALUES('demo@direct','1.0.0','{"kind":"path","path":"/tmp/demo"}','cache/direct/demo/1.0.0',0,1,1,'{"k":"v"}')`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	open := func(t *testing.T, emailConfig, emailVersion string) *sql.DB {
		t.Helper()
		path := filepath.Join(t.TempDir(), "app.db")
		db, err := store.Open(ctx, path, fsUpTo(t, 74))
		if err != nil {
			t.Fatal(err)
		}
		seed(db, emailConfig, emailVersion)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err = store.Open(ctx, path, migration.Files)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	accountRow := func(t *testing.T, db *sql.DB, pluginID string) (config, ref string, found bool) {
		t.Helper()
		err := db.QueryRowContext(ctx, `SELECT config, password_ref FROM plugin_accounts WHERE plugin_id = ? AND id = 'main'`, pluginID).Scan(&config, &ref)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false
		}
		if err != nil {
			t.Fatal(err)
		}
		return config, ref, true
	}
	pluginConfig := func(t *testing.T, db *sql.DB, id string) string {
		t.Helper()
		var config string
		if err := db.QueryRowContext(ctx, `SELECT config FROM plugins WHERE id = ?`, id).Scan(&config); err != nil {
			t.Fatal(err)
		}
		return config
	}

	// A complete released config moves verbatim into the main account.
	db := open(t, `{"address":"me@gmail.com","imap_server":"imap.gmail.com","allow_write":"true"}`, "1.0.0")
	config, ref, found := accountRow(t, db, "email@nusashell-recommended")
	if !found {
		t.Fatal("the released Email install gained no main account")
	}
	if ref != "plugin/email@nusashell-recommended/password" {
		t.Fatalf("password_ref = %q", ref)
	}
	var moved map[string]string
	if err := json.Unmarshal([]byte(config), &moved); err != nil {
		t.Fatal(err)
	}
	if moved["address"] != "me@gmail.com" || moved["imap_server"] != "imap.gmail.com" || moved["allow_write"] != "true" {
		t.Fatalf("moved config = %s", config)
	}
	if got := pluginConfig(t, db, "email@nusashell-recommended"); got != "{}" {
		t.Fatalf("plugin config after move = %s", got)
	}
	var enabled int
	if err := db.QueryRowContext(ctx, `SELECT enabled FROM plugins WHERE id = 'email@nusashell-recommended'`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 {
		t.Fatal("the move dropped the enabled flag")
	}
	// The vault reference may dangle — resolution is a read-time verdict,
	// so the row lands regardless; other plugins gain nothing.
	if _, _, found := accountRow(t, db, "home-assistant@nusashell-recommended"); found {
		t.Fatal("a different builtin plugin gained an account")
	}
	if _, _, found := accountRow(t, db, "demo@direct"); found {
		t.Fatal("a non-builtin plugin gained an account")
	}
	if got := pluginConfig(t, db, "home-assistant@nusashell-recommended"); got != `{"url":"http://ha.test"}` {
		t.Fatalf("other builtin config changed: %s", got)
	}

	// A partial released config — Configure accepted password-only saves —
	// moves the same way; the account reads needs_setup until completed.
	db = open(t, `{}`, "1.0.0")
	config, ref, found = accountRow(t, db, "email@nusashell-recommended")
	if !found || config != "{}" || ref != "plugin/email@nusashell-recommended/password" {
		t.Fatalf("partial move = found:%v config:%q ref:%q", found, config, ref)
	}
	if got := pluginConfig(t, db, "email@nusashell-recommended"); got != "{}" {
		t.Fatalf("partial plugin config after move = %s", got)
	}

	// A different cached version is not the released 1.0.0 — untouched.
	db = open(t, `{"address":"me@gmail.com"}`, "1.1.0")
	if _, _, found := accountRow(t, db, "email@nusashell-recommended"); found {
		t.Fatal("a non-1.0.0 cache gained an account")
	}
	if got := pluginConfig(t, db, "email@nusashell-recommended"); got != `{"address":"me@gmail.com"}` {
		t.Fatalf("non-1.0.0 config changed: %s", got)
	}
}

// Migration 0077 applies on a database at 0076, over the memory tables
// 0.2.1 shipped: every memory and suggestion survives, who the owner is
// becomes shared, what is known about the work belongs to this computer,
// and one name can then live once per machine.
func TestMigration0077MemoryMachine(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 76))
	if err != nil {
		t.Fatal(err)
	}
	memory := `INSERT INTO memories(id, scope, type, name, description, body, source, created_at, updated_at, verified_at, status, embedding, embedding_model)
		VALUES(?, ?, ?, ?, 'd', 'deploy body', 'agent', 1, 1, 1, ?, x'0000803f', 'e')`
	for _, r := range [][]any{
		{"mem_user", "global", "user", "who", "active"},
		{"mem_feedback", "project:p_1", "feedback", "terse", "stale"},
		{"mem_project", "project:p_1", "project", "stack", "active"},
		{"mem_reference", "global", "reference", "dash", "active"},
		{"mem_old", "project:p_1", "project", "stack", "archived"},
	} {
		if _, err := db.ExecContext(ctx, memory, r...); err != nil {
			t.Fatal(err)
		}
	}
	proposal := `INSERT INTO memory_proposals(id, conversation_id, op, scope, type, name, evidence, target_id, status, created_at)
		VALUES(?, 'c_1', ?, 'project:p_1', ?, 'n', 'e', ?, 'pending', 1)`
	for _, r := range [][]any{
		{"mprop_user", "add", "user", nil},
		{"mprop_project", "add", "project", nil},
		// The suggestion follows its memory, not the type it would write.
		{"mprop_retype", "update", "feedback", "mem_project"},
	} {
		if _, err := db.ExecContext(ctx, proposal, r...); err != nil {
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
	for table, want := range map[string]map[string]string{
		"memories":         {"mem_user": "shared", "mem_feedback": "shared", "mem_project": "local", "mem_reference": "local", "mem_old": "local"},
		"memory_proposals": {"mprop_user": "shared", "mprop_project": "local", "mprop_retype": "local"},
	} {
		rows, err := db.QueryContext(ctx, `SELECT id, machine FROM `+table)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for rows.Next() {
			var id, machine string
			if err := rows.Scan(&id, &machine); err != nil {
				t.Fatal(err)
			}
			got[id] = machine
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, want) {
			t.Fatalf("%s = %v, want %v", table, got, want)
		}
	}
	var found, vectors int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories_fts WHERE memories_fts MATCH 'deploy'`).Scan(&found); err != nil || found != 5 {
		t.Fatalf("full-text rows = %d %v", found, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE embedding IS NOT NULL`).Scan(&vectors); err != nil || vectors != 5 {
		t.Fatalf("vectors = %d %v", vectors, err)
	}
	insert := `INSERT INTO memories(id, scope, machine, type, name, description, body, source, created_at, updated_at, verified_at, status)
		VALUES(?, 'project:p_1', ?, 'project', 'stack', 'd', 'b', 'agent', 1, 1, 1, 'active')`
	if _, err := db.ExecContext(ctx, insert, "mem_remote", "ssh:st_a"); err != nil {
		t.Fatalf("the same name on another machine: %v", err)
	}
	if _, err := db.ExecContext(ctx, insert, "mem_twin", "local"); err == nil {
		t.Fatal("two live memories share a scope, machine, and name")
	}
}

// Migration 0079 adds the channels a contact is Off on (#447). Nobody's
// answer changes: every contact starts with none, and an owner row stored
// Off — which every earlier version read as On — becomes On.
func TestMigration0079ContactOffChannels(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 78))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, policy string
		enabled    int
	}{{"contact_on", "trusted", 1}, {"contact_off", "trusted", 0}, {"contact_owner", "owner", 0}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,brief,model,policy,access_override,enabled,configured,created_at,updated_at)
			VALUES(?,?,'','','{}',?,'{}',?,1,100,150)`, c.id, c.id, c.policy, c.enabled); err != nil {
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
	for id, want := range map[string]int{"contact_on": 1, "contact_off": 0, "contact_owner": 1} {
		var enabled, updated int
		var off string
		if err := db.QueryRowContext(ctx, `SELECT enabled, off_channels, updated_at FROM contacts WHERE id=?`, id).Scan(&enabled, &off, &updated); err != nil {
			t.Fatal(err)
		}
		if enabled != want || off != "[]" || updated != 150 {
			t.Fatalf("%s: enabled=%d off_channels=%q updated_at=%d, want %d [] 150", id, enabled, off, updated, want)
		}
	}
}

// Migration 0080 adds the raw token counters as nullable facts (#452): rows
// written before the runtime distinction existed stay unknown, never zero.
func TestMigration0080ModelCallRawUsageUnknown(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 79))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(100,'harness','prov','turn')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, column := range []string{"raw_input", "raw_cache_read", "raw_cache_write", "raw_cache_creation_input", "raw_output", "raw_total"} {
		var value sql.NullInt64
		if err := db.QueryRowContext(ctx, `SELECT `+column+` FROM model_calls`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		if value.Valid {
			t.Fatalf("%s = %d, want NULL for a pre-0080 row", column, value.Int64)
		}
	}
	var notnull int
	if err := db.QueryRowContext(ctx, `SELECT "notnull" FROM pragma_table_info('model_calls') WHERE name='raw_input'`).Scan(&notnull); err != nil {
		t.Fatal(err)
	}
	if notnull != 0 {
		t.Fatalf("raw_input notnull = %d, want nullable", notnull)
	}
}

// Migration 0081 widens model_calls.purpose to 'keepalive' (#472) by
// rebuilding the table: rows written at 0080 keep every counter — the
// estimated cost and the raw usage facts, NULL and set alike — the new
// purpose inserts, a bogus one is still refused, and both indexes land
// again on the renamed table.
func TestMigration0081ModelCallKeepalive(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 80))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,conversation_id,runtime,runtime_id,model,purpose,input,cache_read,cache_write,output,cost_usd,cost_estimated,raw_input,raw_cache_read,raw_cache_write,raw_cache_creation_input,raw_output,raw_total)
		VALUES(100,'room','harness','gw1','m1','turn',10,20,30,40,0.5,7,11,22,33,44,55,66)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(200,'harness','gw1','compact')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var costEstimated int64
	var rawInput, rawRead, rawWrite, rawCreation, rawOutput, rawTotal sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT cost_estimated, raw_input, raw_cache_read, raw_cache_write, raw_cache_creation_input, raw_output, raw_total FROM model_calls WHERE at_ms=100`).Scan(
		&costEstimated, &rawInput, &rawRead, &rawWrite, &rawCreation, &rawOutput, &rawTotal); err != nil {
		t.Fatal(err)
	}
	if costEstimated != 7 {
		t.Fatalf("cost_estimated = %d, want 7", costEstimated)
	}
	// Compare the raw counters pairwise — a rebuild must not drift one.
	raws := []struct {
		name string
		got  sql.NullInt64
		want int64
	}{
		{"raw_input", rawInput, 11}, {"raw_cache_read", rawRead, 22},
		{"raw_cache_write", rawWrite, 33}, {"raw_cache_creation_input", rawCreation, 44},
		{"raw_output", rawOutput, 55}, {"raw_total", rawTotal, 66},
	}
	for _, r := range raws {
		if !r.got.Valid || r.got.Int64 != r.want {
			t.Fatalf("%s = %+v, want %d", r.name, r.got, r.want)
		}
	}
	// The sparse row keeps its NULLs and default cost.
	var sparseCost int64
	var sparseRaw sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT cost_estimated, raw_total FROM model_calls WHERE at_ms=200`).Scan(&sparseCost, &sparseRaw); err != nil {
		t.Fatal(err)
	}
	if sparseCost != 0 || sparseRaw.Valid {
		t.Fatalf("sparse row: cost_estimated=%d raw_total=%+v, want 0 NULL", sparseCost, sparseRaw)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(300,'harness','gw1','keepalive')`); err != nil {
		t.Fatalf("keepalive purpose refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(400,'harness','gw1','bogus')`); err == nil {
		t.Fatal("purpose CHECK accepted 'bogus'")
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='model_calls'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		indexes[name] = true
	}
	for _, want := range []string{"model_calls_at", "model_calls_conversation"} {
		if !indexes[want] {
			t.Fatalf("index %s missing after the rebuild (have %v)", want, indexes)
		}
	}
}

// Migration 0082 turns the answer-text span into the model time: a harness
// row's is its request, and an agent row's old span measured something else,
// so it reads unmeasured.
func TestMigration0082ModelCallModelMS(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 81))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose,output,duration_ms,output_span_ms)
		VALUES(1,'harness','p','turn',50,2000,0),(2,'agent','claude','turn',60,9000,87)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, fsUpTo(t, 82)); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for at, want := range map[int]int{1: 2000, 2: 0} {
		var got, output int
		if err := db.QueryRowContext(ctx, `SELECT model_ms, output FROM model_calls WHERE at_ms=?`, at).Scan(&got, &output); err != nil {
			t.Fatal(err)
		}
		if got != want || output == 0 {
			t.Errorf("row %d: model_ms = %d output = %d, want model_ms %d and its output kept", at, got, output, want)
		}
	}
}

// Migration 0083 adds skill_build_outcomes: one row per builder room, its
// result limited to installed or refused.
func TestMigration0083SkillBuildOutcomes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	cols := columnNames(t, fsUpTo(t, 83), path, "skill_build_outcomes")
	want := []string{"room_id", "result", "skill", "reason", "change_id", "updated_at"}
	if !slices.Equal(cols, want) {
		t.Fatalf("skill_build_outcomes columns = %v, want %v", cols, want)
	}
	db, err := store.Open(ctx, path, fsUpTo(t, 83))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_build_outcomes(room_id,result,skill,updated_at)
		VALUES('c1','refused','demo',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_build_outcomes(room_id,result,skill,updated_at)
		VALUES('c2','bogus','demo',1)`); err == nil {
		t.Fatal("a result outside installed/refused was accepted")
	}
}

// Migration 0084 gives fusions the critic's six columns: a fusion saved
// before the critic existed reads back with no critic at all.
func TestMigration0084FusionCritic(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 83))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fusions(id,name,lead_provider_id,lead_model_id,sidekick_provider_id,sidekick_model_id,created_at,updated_at)
		VALUES('fusion_old','Old pair','gw','m1','gw','m2',1,2)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cols := columnNames(t, migration.Files, filepath.Join(t.TempDir(), "cols.db"), "fusions")
	for _, want := range []string{"critic_agent_id", "critic_agent_model", "critic_provider_id", "critic_model_id", "critic_effort", "critic_options"} {
		if !slices.Contains(cols, want) {
			t.Fatalf("fusions columns = %v, missing %s", cols, want)
		}
	}
	// The pre-critic row loads through the repository as a fusion without a
	// critic: every new column reads empty, which is how "no critic" is stored.
	fusions := repofusion.New(db)
	f, err := fusions.Get(ctx, "fusion_old")
	if err != nil {
		t.Fatal(err)
	}
	if critic, ok := f.Critic(); ok {
		t.Fatalf("a row written before 0084 read critic=%+v ok=%v", critic, ok)
	}
	var filled int
	if err := db.QueryRowContext(ctx, `SELECT (critic_agent_id != '') + (critic_agent_model != '') + (critic_provider_id != '') + (critic_model_id != '') + (critic_effort != '') + (critic_options != '') FROM fusions WHERE id = 'fusion_old'`).Scan(&filled); err != nil {
		t.Fatal(err)
	}
	if filled != 0 {
		t.Fatalf("pre-0084 fusion has %d non-empty critic columns, want 0", filled)
	}
}

// Migration 0085 widens the model_calls purpose CHECK to critic: an existing
// row crosses the rebuild unchanged, a critic row is accepted, any other
// purpose is still refused, and both indexes are recreated.
func TestMigration0085ModelCallCritic(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 84))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,conversation_id,runtime,runtime_id,model,purpose,input,cache_read,cache_write,output,cost_usd,cost_estimated,duration_ms,model_ms,raw_input,raw_total)
		VALUES(100,'room','harness','gw1','m1','turn',10,20,30,40,0.5,7,1500,1200,11,66)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var model, purpose string
	var input, cacheRead, cacheWrite, output, costEstimated, durationMS, modelMS, rawTotal int64
	var cost float64
	if err := db.QueryRowContext(ctx, `SELECT model,purpose,input,cache_read,cache_write,output,cost_usd,cost_estimated,duration_ms,model_ms,raw_total FROM model_calls WHERE at_ms=100`).Scan(
		&model, &purpose, &input, &cacheRead, &cacheWrite, &output, &cost, &costEstimated, &durationMS, &modelMS, &rawTotal); err != nil {
		t.Fatal(err)
	}
	if model != "m1" || purpose != "turn" || input != 10 || cacheRead != 20 || cacheWrite != 30 || output != 40 ||
		cost != 0.5 || costEstimated != 7 || durationMS != 1500 || modelMS != 1200 || rawTotal != 66 {
		t.Fatalf("row after the rebuild = model %q purpose %q in %d/%d/%d out %d cost %v est %d dur %d modelMS %d rawTotal %d",
			model, purpose, input, cacheRead, cacheWrite, output, cost, costEstimated, durationMS, modelMS, rawTotal)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(300,'harness','gw1','critic')`); err != nil {
		t.Fatalf("critic purpose refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(400,'agent','claude','critic')`); err != nil {
		t.Fatalf("agent critic purpose refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(500,'harness','gw1','bogus')`); err == nil {
		t.Fatal("purpose CHECK accepted 'bogus'")
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='model_calls'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		indexes[name] = true
	}
	for _, want := range []string{"model_calls_at", "model_calls_conversation"} {
		if !indexes[want] {
			t.Fatalf("index %s missing after the rebuild (have %v)", want, indexes)
		}
	}
}

// Migration 0087 drops the skill loop's five tables (#512): a database at
// the 0.2.1 schema carrying rows in all of them comes out the other side
// with the tables gone and everything else untouched.
func TestMigration0087SkillLoopTakeout(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 86))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO skill_proposals(id,op,kind,name,evidence,evidence_kind,status,created_at) VALUES('sprop_1','create','method','demo','e','quote','pending',1)`,
		`INSERT INTO skill_ownership(root,name,level,digest) VALUES('nusashell','demo','user','d1')`,
		`INSERT INTO skill_review_state(scope,label,last_result,room_id) VALUES('p1','Alpha','applied','c_review')`,
		`INSERT INTO skill_review_room_iterations(scope,source_room,iterations) VALUES('p1','c_src',9)`,
		`INSERT INTO skill_build_outcomes(room_id,result,skill,updated_at) VALUES('c_build','installed','demo',1)`,
		`INSERT INTO thread_views(key,document,updated_at) VALUES('k1','{"text":"keep"}',1)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	for _, table := range []string{"skill_proposals", "skill_ownership", "skill_review_state", "skill_review_room_iterations", "skill_build_outcomes"} {
		var name string
		err := db2.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s still exists (name=%q err=%v)", table, name, err)
		}
	}
	var doc string
	if err := db2.QueryRowContext(ctx, `SELECT document FROM thread_views WHERE key='k1'`).Scan(&doc); err != nil || doc != `{"text":"keep"}` {
		t.Fatalf("unrelated row lost: doc=%q err=%v", doc, err)
	}
	var version int
	if err := db2.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if want := newestVersion(t); version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

// Migration 0089 adds model_calls.estimate_eligible and model_calls.service:
// rows written before the columns are unknown — ineligible (0) and service
// 'unknown' — and the NOT NULL DEFAULTs keep every later insert honest.
func TestMigration0089ModelCallEstimateEligibility(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 88))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(100,'harness','prov','m1','turn')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var eligible int
	var service string
	if err := db.QueryRowContext(ctx, `SELECT estimate_eligible, service FROM model_calls`).Scan(&eligible, &service); err != nil {
		t.Fatal(err)
	}
	if eligible != 0 {
		t.Fatalf("pre-0089 row estimate_eligible = %d, want 0 (unknown, not eligible)", eligible)
	}
	if service != "unknown" {
		t.Fatalf("pre-0089 row service = %q, want 'unknown'", service)
	}
	// An insert that leaves the columns out reads the defaults.
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(200,'agent','claude','opus','turn')`); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT estimate_eligible, service FROM model_calls ORDER BY at_ms`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []int
	var gotService []string
	for rows.Next() {
		var v int
		var svc string
		if err := rows.Scan(&v, &svc); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
		gotService = append(gotService, svc)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != 0 || got[1] != 0 {
		t.Fatalf("estimate_eligible values = %v, want [0 0]", got)
	}
	if len(gotService) != 2 || gotService[0] != "unknown" || gotService[1] != "unknown" {
		t.Fatalf("service values = %v, want [unknown unknown]", gotService)
	}
	for _, col := range []string{"estimate_eligible", "service"} {
		var notnull int
		if err := db.QueryRowContext(ctx, `SELECT "notnull" FROM pragma_table_info('model_calls') WHERE name=?`, col).Scan(&notnull); err != nil {
			t.Fatal(err)
		}
		if notnull != 1 {
			t.Fatalf("%s notnull = %d, want 1", col, notnull)
		}
	}
}

// Migration 0090 rebuilds model_calls with the embedding, rerank, and search
// purposes and the unit columns. Every row survives with its id and amounts,
// and only a ChatGPT-plan row without a cost becomes estimable.
func TestMigration0090ModelCallUnits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 89))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(id,at_ms,runtime,runtime_id,model,purpose,input,output,cost_usd,raw_total,service,estimate_eligible) VALUES
		(3,100,'harness','plan','gpt','turn',10,20,NULL,30,'chatgpt_plan',0),
		(5,200,'harness','plan','gpt','turn',10,20,0.5,NULL,'chatgpt_plan',0),
		(7,300,'harness','or','m','turn',10,20,NULL,NULL,'other',0),
		(9,400,'agent','claude','opus','turn',10,20,NULL,NULL,'unknown',1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(ctx, path, migration.Files); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var got string
	if err := db.QueryRowContext(ctx, `SELECT group_concat(id||':'||input||':'||output||':'||ifnull(cost_usd,'-')||':'||ifnull(raw_total,'-')||':'||estimate_eligible||':'||images||':'||resolution, ' ') FROM model_calls`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "3:10:20:-:30:1:0: 5:10:20:0.5:-:0:0: 7:10:20:-:-:0:0: 9:10:20:-:-:1:0:"; got != want {
		t.Fatalf("rows after the rebuild\n got %s\nwant %s", got, want)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,model,purpose) VALUES(500,'harness','p','e','embedding'),(500,'harness','p','r','rerank'),(500,'harness','p','s','search')`); err != nil {
		t.Fatalf("the new purposes are refused: %v", err)
	}
	var indexes int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='model_calls' AND name IN ('model_calls_at','model_calls_conversation')`).Scan(&indexes); err != nil || indexes != 2 {
		t.Fatalf("indexes = %d, %v; want both back", indexes, err)
	}
}

// Migration 0091 gives each one-shot text task its own purpose. A database
// at the 0.2.1 schema (0074) carrying utility, title and turn rows comes out
// of every later rebuild with those rows unchanged — a utility row stays
// utility, since nothing tells which task wrote it — and the new purposes
// are accepted while an unknown one is still refused.
func TestMigration0091TextTaskPurposesFrom021(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := store.Open(ctx, path, fsUpTo(t, 74))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		at      int
		purpose string
	}{{1, "utility"}, {2, "title"}, {3, "turn"}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,conversation_id,runtime,runtime_id,model,purpose,input,output,cost_usd,duration_ms)
			VALUES(?,'room','agent','claude','m1',?,10,5,0.25,900)`, row.at, row.purpose); err != nil {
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

	rows, err := db.QueryContext(ctx, `SELECT at_ms,purpose,conversation_id,runtime_id,model,input,output,cost_usd,duration_ms FROM model_calls ORDER BY at_ms`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var at, in, out, dur int
		var purpose, conv, rid, model string
		var cost float64
		if err := rows.Scan(&at, &purpose, &conv, &rid, &model, &in, &out, &cost, &dur); err != nil {
			t.Fatal(err)
		}
		if conv != "room" || rid != "claude" || model != "m1" || in != 10 || out != 5 || cost != 0.25 || dur != 900 {
			t.Fatalf("row %d changed across the rebuilds: %s %s %s %d %d %v %d", at, conv, rid, model, in, out, cost, dur)
		}
		got = append(got, purpose)
	}
	rows.Close()
	if strings.Join(got, ",") != "utility,title,turn" {
		t.Fatalf("purposes after migrating = %v, want utility,title,turn unchanged", got)
	}
	for _, p := range []string{"hello", "commit_message", "enhance", "memory", "agent_search"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(10,'agent','claude',?)`, p); err != nil {
			t.Fatalf("purpose %q refused: %v", p, err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO model_calls(at_ms,runtime,runtime_id,purpose) VALUES(11,'harness','gw1','bogus')`); err == nil {
		t.Fatal("purpose CHECK accepted 'bogus'")
	}
	var indexes int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='model_calls' AND name IN ('model_calls_at','model_calls_conversation')`).Scan(&indexes); err != nil || indexes != 2 {
		t.Fatalf("indexes after the rebuild = %d, %v — want both", indexes, err)
	}
}

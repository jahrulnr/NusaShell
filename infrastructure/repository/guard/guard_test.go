package repoguard

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) (*Repository, context.Context) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db), context.Background()
}

func TestGuardAuditChangeRoundTrip(t *testing.T) {
	r, ctx := open(t)
	at := time.Date(2026, 12, 13, 8, 0, 0, 123000000, time.UTC)
	rec, ok := valueobject.NewGuardChange("guard_chg1", at.Add(time.Second), enum.GuardScopeContact, "c_ana",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{}, true)
	if !ok {
		t.Fatal("a real change reported no row")
	}
	if rec.ContactID != "c_ana" {
		t.Fatalf("contact change did not carry the contact id for the index: %+v", rec)
	}
	if err := r.Record(ctx, rec); err != nil {
		t.Fatal(err)
	}
	// A decision beside it keeps its own shape.
	if err := r.Record(ctx, valueobject.GuardRecord{
		ID: "guard_dec1", At: at, ConversationID: "conv1", Channel: "telegram",
		ContactID: "c_ana", ContactName: "Ana", Checkpoint: enum.GuardInput,
		Verdict: enum.GuardDeny, Reason: "no", Model: "or/fast", Kind: enum.GuardAuditDecision,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := r.List(ctx, drepo.GuardAuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	chg, dec := rows[0], rows[1]
	if chg.Kind != enum.GuardAuditChange || chg.Change == nil {
		t.Fatalf("newest row is not the change: %+v", chg)
	}
	c := chg.Change
	if c.Actor != "owner" || c.ScopeKind != enum.GuardScopeContact || c.ScopeID != "c_ana" ||
		c.Before != valueobject.AllGuardCheckpoints || c.After != (valueobject.GuardCheckpoints{}) || !c.GuardAssigned {
		t.Fatalf("change payload = %+v", c)
	}
	if dec.Kind != enum.GuardAuditDecision || dec.Change != nil || dec.Verdict != enum.GuardDeny || dec.Checkpoint != enum.GuardInput {
		t.Fatalf("decision row = %+v", dec)
	}
	// The contact filter covers the change through the reused index; the
	// checkpoint and verdict filters stay decision-only.
	contactRows, err := r.List(ctx, drepo.GuardAuditQuery{ContactID: "c_ana"})
	if err != nil || len(contactRows) != 2 {
		t.Fatalf("contact filter = %d rows, %v", len(contactRows), err)
	}
	if rows, err := r.List(ctx, drepo.GuardAuditQuery{Checkpoint: enum.GuardInput}); err != nil || len(rows) != 1 || rows[0].Kind != enum.GuardAuditDecision {
		t.Fatalf("checkpoint filter = %+v, %v", rows, err)
	}
	if rows, err := r.List(ctx, drepo.GuardAuditQuery{Verdict: enum.GuardDeny}); err != nil || len(rows) != 1 {
		t.Fatalf("verdict filter = %+v, %v", rows, err)
	}
	// Group and policy scopes carry no contact id.
	g, _ := valueobject.NewGuardChange("guard_chg2", at.Add(2*time.Second), enum.GuardScopeGroup, "whatsapp:120@g.us",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{Input: true}, false)
	if err := r.Record(ctx, g); err != nil {
		t.Fatal(err)
	}
	rows, err = r.List(ctx, drepo.GuardAuditQuery{})
	if err != nil || len(rows) != 3 || rows[0].ID != "guard_chg2" || rows[0].Change == nil ||
		rows[0].Change.ScopeID != "whatsapp:120@g.us" || rows[0].ContactID != "" {
		t.Fatalf("group change row = %+v, %v", rows, err)
	}
}

// Corrupt change payloads are reported, never read as an all-off
// set: malformed JSON and the `null` literal both fail the list with
// the row id and column named.
func TestGuardAuditChangeCorruptPayloadIsAnError(t *testing.T) {
	r, ctx := open(t)
	insert := func(id, before, after string) {
		t.Helper()
		if _, err := r.db.ExecContext(ctx, `INSERT INTO guard_decisions(`+columns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, 1, "", "", "", "", "", "", "", false, 0.0, 0, 0, 0, "",
			"change", "owner", "policy", "open", before, after, false); err != nil {
			t.Fatal(err)
		}
	}
	insert("guard_bad_json", "{not json", `{"input":false}`)
	if _, err := r.List(ctx, drepo.GuardAuditQuery{}); err == nil || !strings.Contains(err.Error(), "guard_bad_json") ||
		!strings.Contains(err.Error(), "checkpoints_before") {
		t.Fatalf("malformed JSON listed without an informative error: %v", err)
	}
}

func TestGuardAuditChangeNullPayloadIsAnError(t *testing.T) {
	r, ctx := open(t)
	if _, err := r.db.ExecContext(ctx, `INSERT INTO guard_decisions(`+columns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		"guard_null", 1, "", "", "", "", "", "", "", false, 0.0, 0, 0, 0, "",
		"change", "owner", "policy", "open", "null", `{"input":false}`, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.List(ctx, drepo.GuardAuditQuery{}); err == nil || !strings.Contains(err.Error(), "guard_null") {
		t.Fatalf("a null checkpoint set listed without an error: %v", err)
	}
}

// Insert refuses a change row with no payload and a decision row
// carrying one — half-written audit rows never reach the table.
func TestGuardAuditInsertRequiresPayloadByKind(t *testing.T) {
	r, ctx := open(t)
	bare, _ := valueobject.NewGuardChange("guard_nopayload", time.Now(), enum.GuardScopePolicy, "open",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{}, false)
	bare.Change = nil
	if err := r.Record(ctx, bare); err == nil || !strings.Contains(err.Error(), "no payload") {
		t.Fatalf("a change row without payload inserted: %v", err)
	}
	decision := valueobject.GuardRecord{ID: "guard_dec_payload", At: time.Now(), Kind: enum.GuardAuditDecision,
		Change: &valueobject.GuardChange{Actor: "owner"}}
	if err := r.Record(ctx, decision); err == nil || !strings.Contains(err.Error(), "decision row carries") {
		t.Fatalf("a decision row with a payload inserted: %v", err)
	}
	if rows, err := r.List(ctx, drepo.GuardAuditQuery{}); err != nil || len(rows) != 0 {
		t.Fatalf("refused rows reached the table: %d, %v", len(rows), err)
	}
}

// fakeScanRow feeds scan fixed column values — the schema's CHECK keeps
// an unknown kind out of the table, so the refusal is exercised here.
type fakeScanRow struct{ vals []any }

func (f fakeScanRow) Scan(dest ...any) error {
	if len(dest) != len(f.vals) {
		return errors.New("column count mismatch")
	}
	for i, d := range dest {
		rv := reflect.ValueOf(d).Elem()
		rv.Set(reflect.ValueOf(f.vals[i]))
	}
	return nil
}

func TestGuardAuditScanRejectsUnknownKind(t *testing.T) {
	row := fakeScanRow{vals: []any{"guard_x", int64(1), "", "", "", "", "", "", "", false, 0.0,
		int64(0), 0, 0, "", "bogus", "", "", "", "", "", false}}
	if _, err := scan(row); err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("an unknown kind scanned without an error: %v", err)
	}
}

// TestGuardDecisionsSurviveConfigAuditMigration proves a decision written
// before migration 0053 still lists as a decision after it: the new
// columns default and nothing rewrites the row.
func TestGuardDecisionsSurviveConfigAuditMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n, _ := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if n <= 52 {
			data, err := fs.ReadFile(migration.Files, e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before[e.Name()] = &fstest.MapFile{Data: data}
		}
	}
	db, err := store.Open(ctx, path, before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO guard_decisions(id,at_ms,conversation_id,channel,contact_id,contact_name,checkpoint,decision,reason,failed,confidence,latency_ms,input_tokens,output_tokens,model)
		VALUES('guard_old',1,'c1','telegram','ct1','Ana','input','deny','old deny',0,0.5,3,7,2,'or/fast')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rows, err := New(db).List(ctx, drepo.GuardAuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	row := rows[0]
	if row.ID != "guard_old" || row.Kind != enum.GuardAuditDecision || row.Change != nil ||
		row.Verdict != enum.GuardDeny || row.Checkpoint != enum.GuardInput || row.ContactID != "ct1" || row.Model != "or/fast" {
		t.Fatalf("migrated row = %+v", row)
	}
}

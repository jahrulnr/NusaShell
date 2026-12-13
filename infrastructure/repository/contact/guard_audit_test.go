package repocontact

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func openDB(t *testing.T) (*Repository, *repoguard.Repository, *sql.DB, context.Context) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db), repoguard.New(db), db, context.Background()
}

var auditSeq int

func changeRow(t *testing.T, scope enum.GuardScope, scopeID string, before, after valueobject.GuardCheckpoints) *valueobject.GuardRecord {
	t.Helper()
	auditSeq++
	rec, ok := valueobject.NewGuardChange("guard_tx"+strconv.Itoa(auditSeq), time.Now(), scope, scopeID, before, after, true)
	if !ok {
		t.Fatal("fixture change reported no row")
	}
	return &rec
}

func auditRows(t *testing.T, r *repoguard.Repository, ctx context.Context) []valueobject.GuardRecord {
	t.Helper()
	rows, err := r.List(ctx, drepo.GuardAuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// The mutation and its audit row are one transaction: a failed audit
// insert rolls the save back with it — no best-effort audit.
func TestSaveRollsBackWithFailedAudit(t *testing.T) {
	r, audit, _, ctx := openDB(t)
	c := contact(t, "Budi", "trusted")
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	c.Rename("Budi Baru", time.Now())
	bad := &valueobject.GuardRecord{ID: "guard_bad", At: time.Now(), Kind: enum.GuardAuditKind("bogus")}
	if err := r.Save(ctx, c, bad); err == nil {
		t.Fatal("a bogus audit kind saved anyway")
	}
	got, err := r.Get(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Budi" {
		t.Fatalf("the contact rename committed without its audit: %q", got.Name())
	}
	if rows := auditRows(t, audit, ctx); len(rows) != 0 {
		t.Fatalf("audit rows = %d", len(rows))
	}
	// Create rolls back the same way: no contact, no audit.
	fresh := contact(t, "Ani", "guest")
	if err := r.Create(ctx, fresh, bad); err == nil {
		t.Fatal("a bogus audit kind created anyway")
	}
	if _, err := r.Get(ctx, fresh.ID()); err == nil {
		t.Fatal("the contact exists although its create rolled back")
	}
}

// A group save and a policy save carry their change row in the same
// transaction too.
func TestGroupAndPolicySavesWriteAuditAtomically(t *testing.T) {
	r, audit, _, ctx := openDB(t)
	g, err := aggregate.HydrateContactGroup("whatsapp", "g@g.us", "G", "", valueobject.ServingModel{},
		valueobject.GuardCheckpoints{Input: true}, valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, true, true,
		time.Unix(1, 0), time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g, changeRow(t, enum.GuardScopeGroup, "whatsapp:g@g.us",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{Input: true})); err != nil {
		t.Fatal(err)
	}
	p := mustPolicy(t, "team")
	if err := r.SavePolicy(ctx, p, changeRow(t, enum.GuardScopePolicy, "team",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{})); err != nil {
		t.Fatal(err)
	}
	rows := auditRows(t, audit, ctx)
	if len(rows) != 2 {
		t.Fatalf("audit rows = %d", len(rows))
	}
	if rows[0].Change.ScopeKind != enum.GuardScopePolicy || rows[1].Change.ScopeKind != enum.GuardScopeGroup {
		t.Fatalf("scopes = %s, %s", rows[0].Change.ScopeKind, rows[1].Change.ScopeKind)
	}
}

func mustPolicy(t *testing.T, id string) aggregate.AccessPolicy {
	t.Helper()
	p, err := aggregate.NewAccessPolicy(valueobject.PolicyID(id), valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

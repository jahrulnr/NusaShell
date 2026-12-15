package appcontact

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func setupAudit(t *testing.T) (*App, *repoguard.Repository, context.Context) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := repocontact.New(db)
	return New(r, r, nil), repoguard.New(db), context.Background()
}

func auditList(t *testing.T, audit *repoguard.Repository, ctx context.Context, scope enum.GuardScope) []valueobject.GuardRecord {
	t.Helper()
	rows, err := audit.List(ctx, drepo.GuardAuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	out := []valueobject.GuardRecord{}
	for _, r := range rows {
		if r.Kind == enum.GuardAuditChange && r.Change != nil && r.Change.ScopeKind == scope {
			out = append(out, r)
		}
	}
	return out
}

var (
	guardAllOff    = valueobject.GuardCheckpoints{}
	guardInputOnly = valueobject.GuardCheckpoints{Input: true}
)

func guardPtr(c valueobject.GuardCheckpoints) *valueobject.GuardCheckpoints { return &c }

func guardRules(c valueobject.GuardCheckpoints) *valueobject.GuardRules {
	return &valueobject.GuardRules{GuardCheckpoints: c, Prompt: "be kind"}
}

func strPtr(s string) *string { return &s }

func TestContactGuardOverrideChangeIsAuditedOnce(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	// trusted starts with every checkpoint off (#127), so the override
	// scenario needs a stored policy that guards every checkpoint.
	if _, err := a.SavePolicy(ctx, "guarded", valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
		Guard:    valueobject.GuardRules{GuardCheckpoints: valueobject.AllGuardCheckpoints},
	}); err != nil {
		t.Fatal(err)
	}
	v, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "guarded", Identities: []valueobject.ContactIdentity{cid("telegram", "42")}})
	if err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeContact); len(rows) != 0 {
		t.Fatalf("create without an override audited %d rows", len(rows))
	}
	// the guarded policy turns every checkpoint on; the override turns them all off.
	if _, err := a.Update(ctx, v.ID, UpdateInput{AccessOverride: &valueobject.AccessOverride{Guard: guardRules(guardAllOff)}}); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopeContact)
	if len(rows) != 1 {
		t.Fatalf("change rows = %d", len(rows))
	}
	row := rows[0]
	if row.Change.Actor != "owner" || row.Change.ScopeID != v.ID || row.ContactID != v.ID ||
		row.Change.Before != valueobject.AllGuardCheckpoints || row.Change.After != guardAllOff {
		t.Fatalf("change row = %+v payload=%+v", row, row.Change)
	}
	if row.Change.GuardAssigned {
		t.Fatal("no guard model was assigned but the row says one was")
	}
	// The same save again changes nothing effective: no second row.
	if _, err := a.Update(ctx, v.ID, UpdateInput{Name: strPtr("Ana Two")}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeContact); len(rows) != 1 {
		t.Fatalf("a name-only edit audited: %d rows", len(rows))
	}
	// A prompt-only guard edit keeps the checkpoints: still no row.
	promptOnly := &valueobject.GuardRules{GuardCheckpoints: guardAllOff, Prompt: "be stricter"}
	if _, err := a.Update(ctx, v.ID, UpdateInput{AccessOverride: &valueobject.AccessOverride{Guard: promptOnly}}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeContact); len(rows) != 1 {
		t.Fatalf("a prompt-only edit audited: %d rows", len(rows))
	}
	// Removing the override inherits the policy's all-on again: one more row.
	if _, err := a.Update(ctx, v.ID, UpdateInput{AccessOverride: &valueobject.AccessOverride{}}); err != nil {
		t.Fatal(err)
	}
	rows = auditList(t, audit, ctx, enum.GuardScopeContact)
	if len(rows) != 2 {
		t.Fatalf("override removal rows = %d", len(rows))
	}
	if rows[0].Change.Before != guardAllOff || rows[0].Change.After != valueobject.AllGuardCheckpoints {
		t.Fatalf("removal row = %+v", rows[0].Change)
	}
}

func TestContactPolicySwapAndGuardAssigned(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	a.UseGuardAssigned(func() bool { return true })
	// A stored policy guarding input only; its creation is itself a change
	// from the all-off baseline a new policy starts with (#127).
	if _, err := a.SavePolicy(ctx, "input-only", valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
		Guard:    valueobject.GuardRules{GuardCheckpoints: guardInputOnly},
	}); err != nil {
		t.Fatal(err)
	}
	policyRows := auditList(t, audit, ctx, enum.GuardScopePolicy)
	if len(policyRows) != 1 || !policyRows[0].Change.GuardAssigned ||
		policyRows[0].Change.Before != guardAllOff || policyRows[0].Change.After != guardInputOnly {
		t.Fatalf("policy create row = %+v", policyRows)
	}
	v, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Update(ctx, v.ID, UpdateInput{Policy: strPtr("input-only")}); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopeContact)
	if len(rows) != 1 || rows[0].Change.ScopeID != v.ID ||
		rows[0].Change.Before != guardAllOff || rows[0].Change.After != guardInputOnly || !rows[0].Change.GuardAssigned {
		t.Fatalf("policy-swap row = %+v", rows)
	}
	// A contact override shadows the policy: swapping policy under it
	// leaves the effective set alone — the override save audits once, the
	// policy swap under it none.
	if _, err := a.Update(ctx, v.ID, UpdateInput{AccessOverride: &valueobject.AccessOverride{Guard: guardRules(guardAllOff)}}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeContact); len(rows) != 2 {
		t.Fatalf("override save rows = %d", len(rows))
	}
	if _, err := a.Update(ctx, v.ID, UpdateInput{Policy: strPtr("trusted")}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeContact); len(rows) != 2 {
		t.Fatalf("a policy swap under a fixed override audited: %d rows", len(rows))
	}
}

func TestContactCreateWithGuardOverrideAudits(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	// trusted starts with every checkpoint off (#127): an all-off override
	// matches the policy and records nothing, while an all-on override is
	// a change from the off baseline.
	if _, err := a.Create(ctx, CreateInput{Name: "Off", Policy: "trusted",
		AccessOverride: valueobject.AccessOverride{Guard: guardRules(guardAllOff)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "On", Policy: "trusted",
		AccessOverride: valueobject.AccessOverride{Guard: guardRules(valueobject.AllGuardCheckpoints)}}); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopeContact)
	if len(rows) != 1 || rows[0].Change.Before != guardAllOff || rows[0].Change.After != valueobject.AllGuardCheckpoints {
		t.Fatalf("create rows = %+v", rows)
	}
}

func TestGroupGuardChangesAudited(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	on := groupOn()
	// A new group starts all-off (#127), so an explicit all-on save is a
	// change from the off baseline.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Guard: guardPtr(valueobject.AllGuardCheckpoints), Enabled: on}); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopeGroup)
	if len(rows) != 1 || rows[0].Change.ScopeID != "whatsapp:g@g.us" ||
		rows[0].Change.Before != guardAllOff || rows[0].Change.After != valueobject.AllGuardCheckpoints {
		t.Fatalf("group create row = %+v", rows)
	}
	// Saving the same toggles again records nothing.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Guard: guardPtr(valueobject.AllGuardCheckpoints), Enabled: on}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeGroup); len(rows) != 1 {
		t.Fatalf("a no-op group save audited: %d rows", len(rows))
	}
	// All checkpoints back off is a second change.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Guard: guardPtr(guardAllOff), Enabled: on}); err != nil {
		t.Fatal(err)
	}
	rows = auditList(t, audit, ctx, enum.GuardScopeGroup)
	if len(rows) != 2 || rows[0].Change.Before != valueobject.AllGuardCheckpoints || rows[0].Change.After != guardAllOff {
		t.Fatalf("group update row = %+v", rows)
	}
	// A save that omits Guard keeps the stored toggles: no row.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G2", Ceiling: "trusted",
		MemberDefault: "refuse", Enabled: on}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeGroup); len(rows) != 2 {
		t.Fatalf("a guard-less group save audited: %d rows", len(rows))
	}
}

// Padded channel/chatId keys canonicalize to the stored group: the
// lookup finds it, the write updates it, and the audit scope id carries
// the canonical pair — never the padding the request sent.
func TestGroupGuardChangeWithPaddedKeysUsesCanonicalScope(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	on := groupOn()
	// Created all-off under the canonical id — matching the opt-in
	// baseline means no audit row.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Enabled: on}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeGroup); len(rows) != 0 {
		t.Fatalf("an all-off create audited: %d rows", len(rows))
	}
	// The same group addressed with padded keys, one checkpoint on: one
	// change, scoped by the canonical id.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: " whatsapp ", ChatID: " g@g.us ", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Guard: guardPtr(guardInputOnly), Enabled: on}); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopeGroup)
	if len(rows) != 1 || rows[0].Change.ScopeID != "whatsapp:g@g.us" ||
		rows[0].Change.Before != guardAllOff || rows[0].Change.After != guardInputOnly {
		t.Fatalf("padded save row = %+v", rows)
	}
	// One group exists — the padded save updated, never duplicated.
	groups, err := a.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Channel != "whatsapp" || groups[0].ChatID != "g@g.us" {
		t.Fatalf("groups = %+v", groups)
	}
	// The identical padded save again changes nothing: no second row.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: " whatsapp ", ChatID: " g@g.us ", Name: "G", Ceiling: "trusted",
		MemberDefault: "refuse", Guard: guardPtr(guardInputOnly), Enabled: on}); err != nil {
		t.Fatal(err)
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopeGroup); len(rows) != 1 {
		t.Fatalf("a repeated padded save audited: %d rows", len(rows))
	}
}

func TestPolicyGuardChangesAudited(t *testing.T) {
	a, audit, ctx := setupAudit(t)
	rules := func(c valueobject.GuardCheckpoints, prompt string) valueobject.AccessRules {
		return valueobject.AccessRules{
			Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
			Runtimes: []enum.Runtime{enum.RuntimeHarness},
			Guard:    valueobject.GuardRules{GuardCheckpoints: c, Prompt: prompt},
		}
	}
	// A new policy saved with a checkpoint on records the off → on change
	// from the all-off baseline (#127).
	if _, err := a.SavePolicy(ctx, "open", rules(guardInputOnly, "")); err != nil {
		t.Fatal(err)
	}
	// Re-saving with only the prompt changed keeps the checkpoints: no row.
	if _, err := a.SavePolicy(ctx, "open", rules(guardInputOnly, "now with rules")); err != nil {
		t.Fatal(err)
	}
	rows := auditList(t, audit, ctx, enum.GuardScopePolicy)
	if len(rows) != 1 || rows[0].Change.ScopeID != "open" ||
		rows[0].Change.Before != guardAllOff || rows[0].Change.After != guardInputOnly {
		t.Fatalf("policy rows = %+v", rows)
	}
	// Every checkpoint on is a second change.
	if _, err := a.SavePolicy(ctx, "open", rules(valueobject.AllGuardCheckpoints, "now with rules")); err != nil {
		t.Fatal(err)
	}
	rows = auditList(t, audit, ctx, enum.GuardScopePolicy)
	if len(rows) != 2 || rows[0].Change.Before != guardInputOnly || rows[0].Change.After != valueobject.AllGuardCheckpoints {
		t.Fatalf("policy update row = %+v", rows)
	}
	// Built-ins are read-only: nothing to audit there.
	if _, err := a.SavePolicy(ctx, "trusted", rules(guardAllOff, "")); err == nil {
		t.Fatal("a built-in policy saved")
	}
	if rows := auditList(t, audit, ctx, enum.GuardScopePolicy); len(rows) != 2 {
		t.Fatalf("a refused built-in save audited: %d rows", len(rows))
	}
}

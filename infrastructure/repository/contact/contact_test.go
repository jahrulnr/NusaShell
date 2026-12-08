package repocontact

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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

func cid(ch, ext string) valueobject.ContactIdentity {
	x, err := valueobject.NewContactIdentity(ch, ext)
	if err != nil {
		panic(err)
	}
	return x
}

func contact(t *testing.T, name, policy string, ids ...valueobject.ContactIdentity) *aggregate.Contact {
	p, _ := valueobject.ParseContactPolicy(policy)
	c, err := aggregate.NewContact("", name, p, ids, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestContactRepository(t *testing.T) {
	r, ctx := open(t)
	b := contact(t, "Budi", "trusted", cid("whatsapp", "b"))
	a := contact(t, "Ani", "guest", cid("telegram", "a"))
	if err := r.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	list, err := r.List(ctx)
	if err != nil || len(list) != 2 || list[0].Name() != "Ani" || list[1].Name() != "Budi" {
		t.Fatalf("list %v %v", list, err)
	}
	got, err := r.Get(ctx, b.ID())
	if err != nil || got.Name() != "Budi" || len(got.Identities()) != 1 {
		t.Fatalf("get %+v %v", got, err)
	}

	dup := contact(t, "Dup", "guest", cid("whatsapp", "b"))
	if err := r.Create(ctx, dup); apperror.As(err).Code() != "identity_taken" {
		t.Fatalf("duplicate create %v", err)
	}
	dup = contact(t, "Dup", "guest", cid("whatsapp", "new"))
	if err := r.Create(ctx, dup); err != nil {
		t.Fatal(err)
	}
	dup.AddIdentities(time.Now(), cid("whatsapp", "b"))
	if err := r.Save(ctx, dup); apperror.As(err).Code() != "identity_taken" {
		t.Fatalf("duplicate save %v", err)
	}

	owner1 := contact(t, "Owner", "owner")
	owner2 := contact(t, "Other owner", "owner")
	if err := r.Create(ctx, owner1); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, owner2); apperror.As(err).Code() != "owner_exists" {
		t.Fatalf("owner duplicate %v", err)
	}

	found, err := r.FindByIdentities(ctx, []valueobject.ContactIdentity{cid("whatsapp", "b"), cid("whatsapp", "b"), cid("telegram", "none")})
	if err != nil || len(found) != 1 || found[0].ID() != b.ID() {
		t.Fatalf("found %v %v", found, err)
	}

	// Merge moves identities and removes the source atomically.
	minto := contact(t, "Into", "trusted", cid("whatsapp", "into"))
	mfrom := contact(t, "From", "guest", cid("telegram", "from"))
	if err := r.Create(ctx, minto); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, mfrom); err != nil {
		t.Fatal(err)
	}
	if err := minto.Absorb(mfrom, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.Merge(ctx, minto, mfrom.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, mfrom.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("source remains: %v", err)
	}
	found, _ = r.FindByIdentities(ctx, []valueobject.ContactIdentity{cid("telegram", "from")})
	if len(found) != 1 || found[0].ID() != minto.ID() {
		t.Fatalf("moved identities %v", found)
	}
}

func TestContactAccessRepository(t *testing.T) {
	r, ctx := open(t)
	if rule, err := r.UnknownRule(ctx, "whatsapp"); err != nil || rule != enum.UnknownSenderRefuse {
		t.Fatalf("default %s %v", rule, err)
	}
	if err := r.SetUnknownRule(ctx, "whatsapp", enum.UnknownSenderAsk); err != nil {
		t.Fatal(err)
	}
	if rule, _ := r.UnknownRule(ctx, "whatsapp"); rule != enum.UnknownSenderAsk {
		t.Fatalf("rule %s", rule)
	}

	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Group", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g); err != nil {
		t.Fatal(err)
	}
	got, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil || got.Name() != "Group" || got.MemberDefault() != enum.UnknownSenderGuest {
		t.Fatalf("group %+v %v", got, err)
	}
	gs, err := r.Groups(ctx)
	if err != nil || len(gs) != 1 {
		t.Fatalf("groups %v %v", gs, err)
	}
	if err := r.DeleteGroup(ctx, "whatsapp", "g@g.us"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Group(ctx, "whatsapp", "g@g.us"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleted group %v", err)
	}

	now := time.Unix(1000, 0)
	q := valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "x", ChatID: "c", Name: "X", Group: true, FirstAt: now, LastAt: now}
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Name, q.LastAt = "New", now.Add(time.Minute)
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	reqs, err := r.Requests(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].Count != 2 || reqs[0].Name != "New" || !reqs[0].LastAt.Equal(q.LastAt) {
		t.Fatalf("requests %+v %v", reqs, err)
	}
	for i := 0; i < 210; i++ {
		q.ExternalID, q.ChatID, q.LastAt = fmt.Sprint(i), "", now.Add(time.Duration(i+2)*time.Minute)
		if err := r.RecordRequest(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	reqs, _ = r.Requests(ctx)
	if len(reqs) != 200 || reqs[0].ExternalID != "209" {
		t.Fatalf("pruned %d first %+v", len(reqs), reqs[0])
	}
	if err := r.DeleteRequests(ctx, "whatsapp", "209"); err != nil {
		t.Fatal(err)
	}
	reqs, _ = r.Requests(ctx)
	if len(reqs) != 199 || reqs[0].ExternalID == "209" {
		t.Fatalf("delete requests %d", len(reqs))
	}
}

func TestAccessPolicyRepository(t *testing.T) {
	r, ctx := open(t)
	if _, err := r.Policy(ctx, "team"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing policy = %v", err)
	}
	p, err := aggregate.NewAccessPolicy("team", valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{valueobject.AccessExec}, TurnsPerDay: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SavePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := r.Policy(ctx, "team")
	if err != nil || got.ID() != "team" || got.Rules().TurnsPerDay != 4 || !got.Rules().AllowsTool(valueobject.AccessExec) {
		t.Fatalf("policy %+v %v", got, err)
	}
	all, err := r.Policies(ctx)
	if err != nil || len(all) != 1 || all[0].ID() != "team" {
		t.Fatalf("policies %+v %v", all, err)
	}
	// A snapshot cannot reach storage.
	snap := got.Rules()
	snap.Tools[0] = valueobject.AccessReadWorkspace
	again, _ := r.Policy(ctx, "team")
	if !again.Rules().AllowsTool(valueobject.AccessExec) {
		t.Fatal("stored rules changed through a snapshot")
	}
	// Upsert replaces the rules wholesale.
	p2, err := aggregate.NewAccessPolicy("team", valueobject.AccessRules{TurnsPerDay: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SavePolicy(ctx, p2); err != nil {
		t.Fatal(err)
	}
	got, err = r.Policy(ctx, "team")
	if err != nil || got.Rules().TurnsPerDay != 7 || got.Rules().AllowsTool(valueobject.AccessExec) {
		t.Fatalf("replaced policy %+v %v", got, err)
	}
}

func TestContactAccessOverrideRoundTrip(t *testing.T) {
	r, ctx := open(t)
	tools := []valueobject.AccessCategory{valueobject.AccessExec}
	limit := 3
	c := contact(t, "B", "trusted")
	if err := c.SetAccess(valueobject.ContactPolicyTrusted, valueobject.AccessOverride{Tools: &tools, TurnsPerDay: &limit}, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	ov := got.AccessOverride()
	if ov.Tools == nil || len(*ov.Tools) != 1 || (*ov.Tools)[0] != valueobject.AccessExec ||
		ov.TurnsPerDay == nil || *ov.TurnsPerDay != 3 {
		t.Fatalf("override %+v", ov)
	}
	// The stored override survives a fresh load and shares nothing.
	again, err := r.Get(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	(*again.AccessOverride().Tools)[0] = valueobject.AccessBrowser
	third, _ := r.Get(ctx, c.ID())
	if (*third.AccessOverride().Tools)[0] != valueobject.AccessExec {
		t.Fatal("stored override aliased a returned copy")
	}
}

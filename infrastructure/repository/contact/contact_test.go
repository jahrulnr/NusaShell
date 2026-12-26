package repocontact

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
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
	if err := r.Create(ctx, b, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, a, nil); err != nil {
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
	if err := r.Create(ctx, dup, nil); apperror.As(err).Code() != "identity_taken" {
		t.Fatalf("duplicate create %v", err)
	}
	dup = contact(t, "Dup", "guest", cid("whatsapp", "new"))
	if err := r.Create(ctx, dup, nil); err != nil {
		t.Fatal(err)
	}
	dup.AddIdentities(time.Now(), cid("whatsapp", "b"))
	if err := r.Save(ctx, dup, nil); apperror.As(err).Code() != "identity_taken" {
		t.Fatalf("duplicate save %v", err)
	}

	owner1 := contact(t, "Owner", "owner")
	owner2 := contact(t, "Other owner", "owner")
	if err := r.Create(ctx, owner1, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, owner2, nil); apperror.As(err).Code() != "owner_exists" {
		t.Fatalf("owner duplicate %v", err)
	}

	found, err := r.FindByIdentities(ctx, []valueobject.ContactIdentity{cid("whatsapp", "b"), cid("whatsapp", "b"), cid("telegram", "none")})
	if err != nil || len(found) != 1 || found[0].ID() != b.ID() {
		t.Fatalf("found %v %v", found, err)
	}

	// Merge moves identities and removes the source atomically.
	minto := contact(t, "Into", "trusted", cid("whatsapp", "into"))
	mfrom := contact(t, "From", "guest", cid("telegram", "from"))
	if err := r.Create(ctx, minto, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, mfrom, nil); err != nil {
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
	// The mid-turn rule (ADR-0015 §7): a channel without a row is queue, and
	// storing it never rewrites the stranger rule beside it.
	if intake, err := r.Intake(ctx, "telegram"); err != nil || intake != enum.ChannelIntakeQueue {
		t.Fatalf("default intake %s %v", intake, err)
	}
	if err := r.SetIntake(ctx, "telegram", enum.ChannelIntakeSteer); err != nil {
		t.Fatal(err)
	}
	if intake, _ := r.Intake(ctx, "telegram"); intake != enum.ChannelIntakeSteer {
		t.Fatalf("intake %s", intake)
	}
	if rule, _ := r.UnknownRule(ctx, "telegram"); rule != enum.UnknownSenderRefuse {
		t.Fatalf("a new intake row created the stranger rule as %s", rule)
	}
	if err := r.SetIntake(ctx, "whatsapp", enum.ChannelIntakeQueue); err != nil {
		t.Fatal(err)
	}
	if rule, _ := r.UnknownRule(ctx, "whatsapp"); rule != enum.UnknownSenderAsk {
		t.Fatalf("storing intake rewrote the stranger rule to %s", rule)
	}
	if intake, _ := r.Intake(ctx, "whatsapp"); intake != enum.ChannelIntakeQueue {
		t.Fatalf("intake %s", intake)
	}
	if err := r.SetUnknownRule(ctx, "whatsapp", enum.UnknownSenderGuest); err != nil {
		t.Fatal(err)
	}
	if intake, _ := r.Intake(ctx, "whatsapp"); intake != enum.ChannelIntakeQueue {
		t.Fatalf("storing the stranger rule rewrote intake to %s", intake)
	}
	// The schema itself refuses a value outside the two modes.
	if _, err := r.db.ExecContext(ctx, `UPDATE contact_channel_rules SET intake='nonsense' WHERE channel='telegram'`); err == nil {
		t.Fatal("the intake CHECK accepted an unknown mode")
	}
	// The replies rule (ADR-0015 §9): a channel without a row is final,
	// and storing it never rewrites the stranger or intake rules beside
	// it — nor do their writes touch replies.
	if replies, err := r.Replies(ctx, "signal"); err != nil || replies != enum.ChannelRepliesFinal {
		t.Fatalf("default replies %s %v", replies, err)
	}
	if err := r.SetReplies(ctx, "telegram", enum.ChannelRepliesProgress); err != nil {
		t.Fatal(err)
	}
	if replies, _ := r.Replies(ctx, "telegram"); replies != enum.ChannelRepliesProgress {
		t.Fatalf("replies %s", replies)
	}
	if intake, _ := r.Intake(ctx, "telegram"); intake != enum.ChannelIntakeSteer {
		t.Fatalf("storing replies rewrote intake to %s", intake)
	}
	if rule, _ := r.UnknownRule(ctx, "telegram"); rule != enum.UnknownSenderRefuse {
		t.Fatalf("storing replies rewrote the stranger rule to %s", rule)
	}
	if err := r.SetIntake(ctx, "telegram", enum.ChannelIntakeQueue); err != nil {
		t.Fatal(err)
	}
	if err := r.SetUnknownRule(ctx, "telegram", enum.UnknownSenderGuest); err != nil {
		t.Fatal(err)
	}
	if replies, _ := r.Replies(ctx, "telegram"); replies != enum.ChannelRepliesProgress {
		t.Fatalf("sibling writes rewrote replies to %s", replies)
	}
	// A row SetReplies creates for a new channel starts at the defaults
	// for the rules it did not name.
	if err := r.SetReplies(ctx, "signal", enum.ChannelRepliesProgress); err != nil {
		t.Fatal(err)
	}
	if intake, _ := r.Intake(ctx, "signal"); intake != enum.ChannelIntakeQueue {
		t.Fatalf("a replies-created row's intake = %s", intake)
	}
	if rule, _ := r.UnknownRule(ctx, "signal"); rule != enum.UnknownSenderRefuse {
		t.Fatalf("a replies-created row's stranger rule = %s", rule)
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE contact_channel_rules SET replies='nonsense' WHERE channel='telegram'`); err == nil {
		t.Fatal("the replies CHECK accepted an unknown mode")
	}

	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Group", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g, nil); err != nil {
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
	for i := range 210 {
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
	if err := r.SavePolicy(ctx, p, nil); err != nil {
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
	if err := r.SavePolicy(ctx, p2, nil); err != nil {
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
	if err := r.Create(ctx, c, nil); err != nil {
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

func TestBriefAndModelRoundTrip(t *testing.T) {
	r, ctx := open(t)
	c := contact(t, "Ana", "trusted", cid("whatsapp", "ana"))
	if err := c.SetBrief("my manager; formal Indonesian", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := c.SetModel(valueobject.ServingModel{Provider: "or", Model: "auto"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Brief() != "my manager; formal Indonesian" || got.Model() != (valueobject.ServingModel{Provider: "or", Model: "auto"}) {
		t.Fatalf("contact round trip: %q %+v", got.Brief(), got.Model())
	}
	// Save rewrites both columns; clearing returns the zero values.
	if err := got.SetBrief("", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := got.SetModel(valueobject.ServingModel{Agent: "claude"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, got, nil); err != nil {
		t.Fatal(err)
	}
	again, err := r.Get(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	if again.Brief() != "" || again.Model().Agent != "claude" {
		t.Fatalf("after save: %q %+v", again.Brief(), again.Model())
	}

	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Team", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.SetBrief("concise English"); err != nil {
		t.Fatal(err)
	}
	if err := g.SetModel(valueobject.ServingModel{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	gg, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil {
		t.Fatal(err)
	}
	if gg.Brief() != "concise English" || gg.Model().Agent != "claude" {
		t.Fatalf("group round trip: %q %+v", gg.Brief(), gg.Model())
	}
	// A second save (the upsert path) rewrites brief and model too.
	if err := gg.SetBrief("new register"); err != nil {
		t.Fatal(err)
	}
	if err := gg.SetModel(valueobject.ServingModel{}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, gg, nil); err != nil {
		t.Fatal(err)
	}
	gs, err := r.Groups(ctx)
	if err != nil || len(gs) != 1 || gs[0].Brief() != "new register" || !gs[0].Model().IsZero() {
		t.Fatalf("group after upsert: %+v %v", gs, err)
	}
}

func TestRenameGroupAndRequestChatName(t *testing.T) {
	r, ctx := open(t)
	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Old Name", valueobject.ContactPolicyGuest, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.SetBrief("keep this brief"); err != nil {
		t.Fatal(err)
	}
	g.SetGuard(valueobject.GuardCheckpoints{Reply: true})
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RenameGroup(ctx, "whatsapp", "g@g.us", "New Name"); err != nil {
		t.Fatal(err)
	}
	got, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "New Name" || got.Ceiling() != valueobject.ContactPolicyGuest ||
		got.MemberDefault() != enum.UnknownSenderGuest || got.Brief() != "keep this brief" ||
		got.Guard() != (valueobject.GuardCheckpoints{Reply: true}) {
		t.Fatalf("after rename: %+v", got)
	}
	// A missing group is not an error.
	if err := r.RenameGroup(ctx, "whatsapp", "missing@g.us", "Nobody"); err != nil {
		t.Fatalf("rename missing group: %v", err)
	}

	// chat_name upserts like name: a later empty value keeps the title.
	now := time.Unix(1000, 0)
	q := valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "x", ChatID: "g@g.us", ChatName: "Family", Name: "X", Group: true, FirstAt: now, LastAt: now}
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.ChatName = ""
	q.LastAt = now.Add(time.Minute)
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	reqs, err := r.Requests(ctx)
	if err != nil || len(reqs) != 1 {
		t.Fatalf("requests %v %v", reqs, err)
	}
	if reqs[0].ChatName != "Family" || reqs[0].Count != 2 {
		t.Fatalf("request after empty upsert %+v", reqs[0])
	}
	q.ChatName = "Family Renamed"
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	reqs, _ = r.Requests(ctx)
	if len(reqs) != 1 || reqs[0].ChatName != "Family Renamed" {
		t.Fatalf("request after rename upsert %+v", reqs)
	}
}

// Off is a stored column, and a group's updated_at moves with its saves while
// created_at stays put (migration 0039).
func TestContactAndGroupOffRoundTrip(t *testing.T) {
	r, ctx := open(t)
	c := contact(t, "Ana", "trusted", cid("telegram", "42"))
	_ = c.SetModel(valueobject.ServingModel{Provider: "or", Model: "auto"}, time.Unix(150, 0))
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	c.SetEnabled(false, time.Unix(200, 0))
	if err := r.Save(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, c.ID())
	if err != nil || got.Enabled() || !got.UpdatedAt().Equal(time.Unix(200, 0).UTC()) {
		t.Fatalf("stored off contact %+v %v", got, err)
	}
	if got.Model() != (valueobject.ServingModel{Provider: "or", Model: "auto"}) || len(got.Identities()) != 1 {
		t.Fatalf("off lost the contact's configuration: %+v", got)
	}
	got.SetEnabled(true, time.Unix(300, 0))
	if err := r.Save(ctx, got, nil); err != nil {
		t.Fatal(err)
	}
	if again, _ := r.Get(ctx, c.ID()); !again.Enabled() {
		t.Fatal("re-enabled contact stored as off")
	}

	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Group", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	if stored, _ := r.Group(ctx, "whatsapp", "g@g.us"); !stored.UpdatedAt().Equal(time.Unix(10, 0).UTC()) {
		t.Fatalf("a new group's updated_at = %v, want created_at", stored.UpdatedAt())
	}
	g.SetEnabled(false, time.Unix(20, 0))
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil || stored.Enabled() || !stored.UpdatedAt().Equal(time.Unix(20, 0).UTC()) || !stored.CreatedAt().Equal(time.Unix(10, 0).UTC()) {
		t.Fatalf("stored off group %+v %v", stored, err)
	}
	if stored.MemberDefault() != enum.UnknownSenderGuest || stored.Ceiling() != valueobject.ContactPolicyTrusted {
		t.Fatalf("off lost the group's configuration: %+v", stored)
	}
}

// Configured round-trips (migration 0049): an imported record — built by
// NewContact/NewContactGroup and never marked — reads back false, and
// marking it true survives a save.
func TestConfiguredRoundTrip(t *testing.T) {
	r, ctx := open(t)
	c := contact(t, "Ana", "trusted", cid("whatsapp", "ana"))
	if c.Configured() {
		t.Fatal("a new contact is configured")
	}
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, c.ID())
	if err != nil || got.Configured() {
		t.Fatalf("imported contact reads configured=%v, %v", got != nil && got.Configured(), err)
	}
	got.MarkConfigured(time.Unix(200, 0))
	if err := r.Save(ctx, got, nil); err != nil {
		t.Fatal(err)
	}
	again, err := r.Get(ctx, c.ID())
	if err != nil || !again.Configured() {
		t.Fatalf("marked contact reads configured=%v, %v", again != nil && again.Configured(), err)
	}
	// List and FindByIdentities read the same column.
	list, err := r.List(ctx)
	if err != nil || len(list) != 1 || !list[0].Configured() {
		t.Fatalf("list configured = %+v, %v", list, err)
	}

	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Group", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if g.Configured() {
		t.Fatal("a new group is configured")
	}
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil || stored.Configured() {
		t.Fatalf("imported group reads configured=%v, %v", stored != nil && stored.Configured(), err)
	}
	stored.MarkConfigured(time.Unix(20, 0))
	if err := r.SaveGroup(ctx, stored, nil); err != nil {
		t.Fatal(err)
	}
	againG, err := r.Group(ctx, "whatsapp", "g@g.us")
	if err != nil || !againG.Configured() {
		t.Fatalf("marked group reads configured=%v, %v", againG != nil && againG.Configured(), err)
	}
	gs, err := r.Groups(ctx)
	if err != nil || len(gs) != 1 || !gs[0].Configured() {
		t.Fatalf("groups configured = %+v, %v", gs, err)
	}
}

// A save that collides on an identity leaves the stored contact exactly as it
// was: the row and its identity set move in one transaction.
func TestSaveConflictLeavesTheStoredContactUnchanged(t *testing.T) {
	r, ctx := open(t)
	taken := contact(t, "Taken", "guest", cid("whatsapp", "b"))
	if err := r.Create(ctx, taken, nil); err != nil {
		t.Fatal(err)
	}
	ana := contact(t, "Ana", "trusted", cid("telegram", "42"))
	if err := r.Create(ctx, ana, nil); err != nil {
		t.Fatal(err)
	}
	if err := ana.Rename("Ana Renamed", time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	ana.AddIdentities(time.Unix(200, 0), cid("whatsapp", "b"))
	if err := r.Save(ctx, ana, nil); apperror.As(err).Code() != "identity_taken" {
		t.Fatalf("colliding save = %v, want identity_taken", err)
	}
	got, err := r.Get(ctx, ana.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Ana" || len(got.Identities()) != 1 || got.Identities()[0].ExternalID != "42" {
		t.Fatalf("a failed save leaked half its write: %+v", got)
	}
	// The other contact kept its own identity, and the new->old swap did not
	// delete it either.
	if other, _ := r.Get(ctx, taken.ID()); len(other.Identities()) != 1 || other.Identities()[0].ExternalID != "b" {
		t.Fatalf("the identity's owner changed: %+v", other)
	}
}

// A stored group's guard reads back exactly as written — stored rows are
// not migrated (#127). The all-off set a new group now writes round-trips
// the same way an explicit all-on one does.
func TestGroupGuardRoundTripsStored(t *testing.T) {
	r, ctx := open(t)
	for name, stored := range map[string]valueobject.GuardCheckpoints{
		"off":      valueobject.NoGuardCheckpoints,
		"explicit": {Input: true, Reply: true},
		"all-on":   valueobject.AllGuardCheckpoints,
	} {
		g, err := aggregate.NewContactGroup("whatsapp", name+"@g.us", "Team "+name, valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, time.Unix(10, 0))
		if err != nil {
			t.Fatal(err)
		}
		g.SetGuard(stored)
		if err := r.SaveGroup(ctx, g, nil); err != nil {
			t.Fatal(err)
		}
		got, err := r.Group(ctx, "whatsapp", name+"@g.us")
		if err != nil {
			t.Fatal(err)
		}
		if got.Guard() != stored {
			t.Fatalf("%s: stored guard = %+v, want %+v", name, got.Guard(), stored)
		}
	}
}

// Every committed write announces itself once — a contact id for the
// contact writes, an empty id for the collection writes — while a refused
// write and the turn-usage counter announce nothing.
func TestChangeNotices(t *testing.T) {
	r, ctx := open(t)
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	r.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })
	count := func() int { return len(got) }
	bulk := notice{"", false}

	c := contact(t, "Budi", "trusted", cid("whatsapp", "b"))
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	if count() != 1 || got[0] != (notice{c.ID(), false}) {
		t.Fatalf("create notice = %+v", got)
	}
	// A duplicate identity is refused and announces nothing.
	dup := contact(t, "Other", "guest", cid("whatsapp", "b"))
	if err := r.Create(ctx, dup, nil); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate create = %v, want 409", err)
	}
	if count() != 1 {
		t.Fatalf("a refused create announced: %+v", got)
	}
	// Save rewrites the row and announces the contact id.
	if err := c.Rename("Budi Baru", time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	// A save of a missing contact is a 404 and announces nothing.
	ghost := contact(t, "Ghost", "guest")
	if err := r.Save(ctx, ghost, nil); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("save missing = %v, want 404", err)
	}
	if count() != 2 || got[1] != (notice{c.ID(), false}) {
		t.Fatalf("save notices = %+v", got)
	}

	// Merge deletes the source row and rewrites the target — one bulk notice.
	into := contact(t, "Into", "trusted", cid("whatsapp", "into"))
	from := contact(t, "From", "guest", cid("telegram", "from"))
	if err := r.Create(ctx, into, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(ctx, from, nil); err != nil {
		t.Fatal(err)
	}
	before := count()
	if err := into.Absorb(from, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.Merge(ctx, into, from.ID()); err != nil {
		t.Fatal(err)
	}
	if count() != before+1 || got[count()-1] != bulk {
		t.Fatalf("merge notices = %+v, want one bulk notice", got)
	}

	// Groups, channel rules, requests, and policies are collection writes.
	g, err := aggregate.NewContactGroup("whatsapp", "g@g.us", "Group", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(10, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RenameGroup(ctx, "whatsapp", "g@g.us", "Renamed"); err != nil {
		t.Fatal(err)
	}
	// A rename or delete of a group that is not there announces nothing.
	if err := r.RenameGroup(ctx, "whatsapp", "missing@g.us", "Nobody"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteGroup(ctx, "whatsapp", "missing@g.us"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetUnknownRule(ctx, "whatsapp", enum.UnknownSenderAsk); err != nil {
		t.Fatal(err)
	}
	if err := r.SetIntake(ctx, "whatsapp", enum.ChannelIntakeSteer); err != nil {
		t.Fatal(err)
	}
	if err := r.SetReplies(ctx, "whatsapp", enum.ChannelRepliesProgress); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	q := valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "x", ChatID: "c", Name: "X", Group: true, FirstAt: now, LastAt: now}
	if err := r.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
	p, err := aggregate.NewAccessPolicy("team", valueobject.AccessRules{TurnsPerDay: 4})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SavePolicy(ctx, p, nil); err != nil {
		t.Fatal(err)
	}
	// The turn-usage counter is not a resource write: it announces nothing.
	ok, err := r.ClaimTurn(ctx, "contact:c1", "2025-01-01", 2)
	if err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	// Every collection write above announced exactly one bulk notice.
	if count() != before+8 {
		t.Fatalf("collection notices = %+v, want eight bulk writes after merge", got[before:])
	}
	for _, n := range got[before:] {
		if n != bulk {
			t.Fatalf("collection write carried an id: %+v", n)
		}
	}
	// Deletes of rows that are not there announce nothing either.
	if err := r.DeleteRequests(ctx, "whatsapp", "missing"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteRequest(ctx, "whatsapp", "missing", "c"); err != nil {
		t.Fatal(err)
	}
	if count() != before+8 {
		t.Fatalf("a refused collection delete announced: %+v", got[before+8:])
	}
	if err := r.DeleteRequests(ctx, "whatsapp", "x"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteGroup(ctx, "whatsapp", "g@g.us"); err != nil {
		t.Fatal(err)
	}
	if count() != before+10 || got[count()-2] != bulk || got[count()-1] != bulk {
		t.Fatalf("collection deletes = %+v", got[before+8:])
	}
	// The contact delete announces its id.
	if err := r.Delete(ctx, c.ID()); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, c.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second delete = %v, want 404", err)
	}
	if count() != before+11 || got[count()-1] != (notice{c.ID(), true}) {
		t.Fatalf("delete notices = %+v", got)
	}
}

// The Off channels round-trip (migration 0079), and none is stored as [] —
// never null.
func TestOffChannelsRoundTrip(t *testing.T) {
	r, ctx := open(t)
	c := contact(t, "Ana", "trusted", cid("telegram", "42"))
	stored := func(want string, list ...string) {
		t.Helper()
		var raw string
		if err := r.db.QueryRowContext(ctx, `SELECT off_channels FROM contacts WHERE id=?`, c.ID()).Scan(&raw); err != nil || raw != want {
			t.Fatalf("stored off_channels = %q %v, want %q", raw, err, want)
		}
		got, err := r.Get(ctx, c.ID())
		if err != nil || got.OffChannels() == nil || !slices.Equal(got.OffChannels(), list) {
			t.Fatalf("read back %#v %v, want %v", got.OffChannels(), err, list)
		}
	}
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	stored(`[]`)
	if err := c.SetOffChannels([]string{"whatsapp", "telegram"}, time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	stored(`["telegram","whatsapp"]`, "telegram", "whatsapp")
	if err := c.SetOffChannels(nil, time.Unix(300, 0)); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	stored(`[]`)

	// A contact created with a list keeps it.
	c = contact(t, "Budi", "trusted")
	_ = c.SetOffChannels([]string{"telegram"}, time.Unix(200, 0))
	if err := r.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	stored(`["telegram"]`, "telegram")
}

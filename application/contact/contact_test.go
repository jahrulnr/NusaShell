package appcontact

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func setup(t *testing.T) (*App, *repocontact.Repository, context.Context) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := repocontact.New(db)
	return New(r, r, nil), r, context.Background()
}

func cid(ch, ext string) valueobject.ContactIdentity {
	x, err := valueobject.NewContactIdentity(ch, ext)
	if err != nil {
		panic(err)
	}
	return x
}

func TestResolveLinksAssertedIdentities(t *testing.T) {
	a, _, ctx := setup(t)
	v, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "628@s.whatsapp.net")}})
	if err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "628@s.whatsapp.net"), cid("whatsapp", "99@lid")}})
	if err != nil || !adm.Admit || adm.Contact == nil {
		t.Fatalf("resolve %+v %v", adm, err)
	}
	got, err := a.Get(ctx, v.ID)
	if err != nil || len(got.Identities) != 2 {
		t.Fatalf("linked %+v %v", got.Identities, err)
	}
}

func TestResolveAmbiguousRecordsNothing(t *testing.T) {
	a, _, ctx := setup(t)
	x, err := a.Create(ctx, CreateInput{Name: "X", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "x")}})
	if err != nil {
		t.Fatal(err)
	}
	y, err := a.Create(ctx, CreateInput{Name: "Y", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "y")}})
	if err != nil {
		t.Fatal(err)
	}
	_ = x
	_ = y
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "x"), cid("whatsapp", "y")}})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseAmbiguous {
		t.Fatalf("ambiguous %+v %v", adm, err)
	}
	reqs, _ := a.Requests(ctx)
	if len(reqs) != 0 {
		t.Fatalf("recorded %+v", reqs)
	}
}

func TestResolveUnknownRecordsPreferredIdentityAndCreateDismisses(t *testing.T) {
	a, _, ctx := setup(t)
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "preferred@s.whatsapp.net"), cid("whatsapp", "alt@lid")}, SenderName: "Ani"})
	if err != nil || adm.Reason != aggregate.RefuseUnknown {
		t.Fatalf("unknown %+v %v", adm, err)
	}
	reqs, _ := a.Requests(ctx)
	if len(reqs) != 1 || reqs[0].ExternalID != "preferred@s.whatsapp.net" || reqs[0].Name != "Ani" {
		t.Fatalf("requests %+v", reqs)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "Ani", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "preferred@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	reqs, _ = a.Requests(ctx)
	if len(reqs) != 0 {
		t.Fatalf("request remains %+v", reqs)
	}
}

func TestOwnerDeleteAndSuggestions(t *testing.T) {
	a, _, ctx := setup(t)
	owner, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, owner.ID); apperror.As(err).Code() != "owner_contact" {
		t.Fatalf("owner delete %v", err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "Budi  Santoso", Policy: "trusted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "budi santoso", Policy: "guest"}); err != nil {
		t.Fatal(err)
	}
	sugs, err := a.Suggestions(ctx)
	if err != nil || len(sugs) != 1 || len(sugs[0].Contacts) != 2 || sugs[0].Reason != "same_name" {
		t.Fatalf("suggestions %+v %v", sugs, err)
	}
}

func TestGroupAdmissionAndUnknownGroupRequest(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted", MemberDefault: "refuse"}); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Group: true, ChatID: "g@g.us", Sender: []valueobject.ContactIdentity{cid("whatsapp", "x@s.whatsapp.net")}})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseUnknown {
		t.Fatalf("group unknown %+v %v", adm, err)
	}
	reqs, _ := a.Requests(ctx)
	if len(reqs) != 1 || reqs[0].ChatID != "g@g.us" || !reqs[0].Group {
		t.Fatalf("group request %+v", reqs)
	}
	// A missing group refuses even an owner.
	if _, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner", Identities: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	adm, _ = a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Group: true, ChatID: "other@g.us", Sender: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}})
	if adm.Admit || adm.Reason != aggregate.RefuseGroupNotAdded {
		t.Fatalf("missing group %+v", adm)
	}
}

func TestUpdateAndMerge(t *testing.T) {
	a, _, ctx := setup(t)
	one, err := a.Create(ctx, CreateInput{Name: "One", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "1")}})
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.Create(ctx, CreateInput{Name: "Two", Policy: "guest", Identities: []valueobject.ContactIdentity{cid("telegram", "2")}})
	if err != nil {
		t.Fatal(err)
	}
	name, notes, policy := "One Renamed", "notes", "guest"
	got, err := a.Update(ctx, one.ID, UpdateInput{Name: &name, Notes: &notes, Policy: &policy})
	if err != nil || got.Name != name || got.Notes != notes || got.Policy != "guest" {
		t.Fatalf("update %+v %v", got, err)
	}
	merged, err := a.Merge(ctx, one.ID, two.ID)
	if err != nil || len(merged.Identities) != 2 {
		t.Fatalf("merge %+v %v", merged, err)
	}
	if _, err := a.Get(ctx, two.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("merge source remains %v", err)
	}
}

func TestEffectiveAccessPolicy(t *testing.T) {
	a, _, ctx := setup(t)

	// An owner-defined policy; memory scope stays none.
	if _, err := a.SavePolicy(ctx, "team", valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessExec, valueobject.AccessMemory},
		MCPServers:  []string{"docs"},
		Folders:     []string{"/work"},
		Projects:    []string{"p1"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent},
		TurnsPerDay: 10,
	}); err != nil {
		t.Fatal(err)
	}

	// Direct contact: an override that removes every tool, then one that
	// grants a single category.
	noTools := []valueobject.AccessCategory{}
	execOnly := []valueobject.AccessCategory{valueobject.AccessExec}
	v, err := a.Create(ctx, CreateInput{
		Name: "Team", Policy: "team",
		AccessOverride: valueobject.AccessOverride{Tools: &noTools},
		Identities:     []valueobject.ContactIdentity{cid("whatsapp", "team@s.whatsapp.net")},
	})
	if err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "team@s.whatsapp.net")}})
	if err != nil || !adm.Admit {
		t.Fatalf("resolve %+v %v", adm, err)
	}
	for _, c := range []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessExec, valueobject.AccessMemory} {
		if adm.Access.AllowsTool(c) {
			t.Fatalf("override removal leaked %s", c)
		}
	}
	if !adm.Access.AllowsMCP("docs") || !adm.Access.AllowsFolder("/work") || !adm.Access.AllowsProject("p1") ||
		!adm.Access.AllowsRuntime(enum.RuntimeAgent) || adm.Access.TurnsPerDay != 10 || adm.Access.AllowsOwnerMemory() {
		t.Fatalf("inherited fields %+v", adm.Access)
	}
	if _, err := a.Update(ctx, v.ID, UpdateInput{AccessOverride: &valueobject.AccessOverride{Tools: &execOnly}}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "team@s.whatsapp.net")}})
	if err != nil || !adm.Access.AllowsTool(valueobject.AccessExec) || adm.Access.AllowsTool(valueobject.AccessReadWorkspace) {
		t.Fatalf("exec-only override %+v %v", adm.Access, err)
	}

	// The owner keeps owner memory and every runtime in a direct chat.
	if _, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner", Identities: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}})
	if err != nil || !adm.Access.AllowsOwnerMemory() || !adm.Access.AllowsRuntime(enum.RuntimeStudio) {
		t.Fatalf("owner direct %+v %v", adm.Access, err)
	}

	// A custom ceiling that overlaps the owner's grants only narrows.
	if _, err := a.SavePolicy(ctx, "narrow", valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		MCPServers:  []string{"docs", "extra"},
		Folders:     []string{"/work", "/other"},
		Projects:    []string{"p1", "p2"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		TurnsPerDay: 3,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "narrow", MemberDefault: "refuse"}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Group: true, ChatID: "g@g.us", Sender: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}})
	if err != nil || !adm.Admit {
		t.Fatalf("group resolve %+v %v", adm, err)
	}
	if !adm.Access.AllowsTool(valueobject.AccessReadWorkspace) ||
		adm.Access.AllowsTool(valueobject.AccessExec) || adm.Access.AllowsTool(valueobject.AccessMemory) ||
		adm.Access.AllowsOwnerMemory() {
		t.Fatalf("ceiling kept too much %+v", adm.Access)
	}
	if !adm.Access.AllowsMCP("docs") || adm.Access.AllowsMCP("random") ||
		!adm.Access.AllowsFolder("/work") || adm.Access.AllowsFolder("/etc") ||
		!adm.Access.AllowsProject("p1") || adm.Access.AllowsProject("p3") {
		t.Fatalf("ceiling overlap %+v", adm.Access)
	}
	if !adm.Access.AllowsRuntime(enum.RuntimeHarness) || adm.Access.AllowsRuntime(enum.RuntimeAgent) || adm.Access.TurnsPerDay != 3 {
		t.Fatalf("ceiling runtimes/quota %+v", adm.Access)
	}

	// A ceiling never widens a guest into an agent runtime.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-100@g.us", Ceiling: "team", MemberDefault: "guest"}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "telegram", Group: true, ChatID: "-100@g.us", Sender: []valueobject.ContactIdentity{cid("telegram", "999")}})
	if err != nil || !adm.Admit || adm.Reason != aggregate.AdmitGuest {
		t.Fatalf("guest resolve %+v %v", adm, err)
	}
	if adm.Access.AllowsRuntime(enum.RuntimeAgent) || !adm.Access.AllowsRuntime(enum.RuntimeHarness) ||
		adm.Access.AllowsTool(valueobject.AccessExec) || adm.Access.AllowsOwnerMemory() {
		t.Fatalf("ceiling granted a guest too much %+v", adm.Access)
	}
}

func TestAccessPolicyRejectsOwnerMemory(t *testing.T) {
	a, _, ctx := setup(t)
	ownerScope := valueobject.MemoryScopeOwner
	if _, err := a.SavePolicy(ctx, "mnemonic", valueobject.AccessRules{MemoryScope: ownerScope}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("owner memory on a custom policy = %v", err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "T", Policy: "trusted", AccessOverride: valueobject.AccessOverride{MemoryScope: &ownerScope}}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("override borrowing owner memory = %v", err)
	}
	owner, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner", AccessOverride: valueobject.AccessOverride{MemoryScope: &ownerScope}})
	if err != nil {
		t.Fatal(err)
	}
	// Downgrading the policy while the override still claims owner memory
	// is refused; clearing the override first is the way through.
	trusted := "trusted"
	if _, err := a.Update(ctx, owner.ID, UpdateInput{Policy: &trusted}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("downgrade keeping owner memory = %v", err)
	}
	if _, err := a.Update(ctx, owner.ID, UpdateInput{Policy: &trusted, AccessOverride: &valueobject.AccessOverride{}}); err != nil {
		t.Fatalf("downgrade with cleared override = %v", err)
	}
}

func TestUnknownPolicyInputRejected(t *testing.T) {
	a, _, ctx := setup(t)
	for _, p := range []string{"", "Owner", "no_such", "ghost-policy"} {
		if _, err := a.Create(ctx, CreateInput{Name: "X", Policy: p}); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("create policy %q = %v", p, err)
		}
	}
	policy := "ghost-policy"
	if _, err := a.Update(ctx, "contact_missing", UpdateInput{Policy: &policy}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("update missing contact = %v", err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Ceiling: "ghost-policy", MemberDefault: "refuse"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("group ceiling = %v", err)
	}
	// blocked stays a valid contact policy but never a ceiling.
	if _, err := a.Create(ctx, CreateInput{Name: "B", Policy: "blocked", Identities: []valueobject.ContactIdentity{cid("whatsapp", "b")}}); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "b")}})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseBlocked {
		t.Fatalf("blocked sender %+v %v", adm, err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "h@g.us", Ceiling: "blocked", MemberDefault: "refuse"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("blocked ceiling = %v", err)
	}
}

func TestNowIsUsedForIdentityLink(t *testing.T) {
	a, _, ctx := setup(t)
	fixed := time.Unix(1234, 0)
	a.now = func() time.Time { return fixed }
	v, _ := a.Create(ctx, CreateInput{Name: "Budi", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "pn")}})
	_, _ = a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "pn"), cid("whatsapp", "lid")}})
	got, _ := a.Get(ctx, v.ID)
	if !got.UpdatedAt.Equal(fixed) {
		t.Fatalf("updatedAt %v", got.UpdatedAt)
	}
}

// A channel turn's asserted identities re-resolve into a fresh admission
// at execution: the Actor rides the source, identities from another
// channel or a missing actor refuse, and the Owner flag alone grants
// nothing. The daily quota claims once per started job against the
// admission's own rules — a policy tightened before authorization binds
// the new limit immediately.
func TestAuthorizeTurnAndClaimTurn(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.SavePolicy(ctx, "limited", valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:     []string{"/tmp"},
		Projects:    []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		TurnsPerDay: 1,
		MemoryScope: valueobject.MemoryScopeNone,
	}); err != nil {
		t.Fatal(err)
	}
	v, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "limited", Identities: []valueobject.ContactIdentity{cid("whatsapp", "budi")}})
	if err != nil {
		t.Fatal(err)
	}

	source := func() valueobject.ChatSource {
		s := valueobject.NewChatSource("whatsapp", "Budi", false, "", 0)
		s.Actor = &valueobject.ChannelActor{ChatID: "chat1", Identities: []valueobject.ContactIdentity{cid("whatsapp", "budi")}}
		return s
	}

	// Forged or incomplete actors never authorize — the Owner display
	// flag is not a substitute for a verified identity.
	for name, mutate := range map[string]func(*valueobject.ChatSource){
		"no actor":      func(s *valueobject.ChatSource) { s.Actor = nil },
		"no identities": func(s *valueobject.ChatSource) { s.Actor.Identities = nil },
		"wrong channel": func(s *valueobject.ChatSource) { s.Actor.Identities[0] = cid("telegram", "budi") },
		"empty chat id": func(s *valueobject.ChatSource) { s.Actor.ChatID = "" },
		"unlinked sender": func(s *valueobject.ChatSource) {
			s.Actor.Identities[0] = cid("whatsapp", "stranger")
		},
	} {
		s := source()
		mutate(&s)
		if _, err := a.AuthorizeTurn(ctx, s); apperror.As(err).StatusCode() != 403 {
			t.Fatalf("%s: authorize = %v, want 403", name, err)
		}
	}

	adm, err := a.AuthorizeTurn(ctx, source())
	if err != nil || !adm.Admit || adm.Contact == nil || adm.Contact.ID() != v.ID {
		t.Fatalf("authorize = %+v, %v", adm, err)
	}
	if adm.Access.TurnsPerDay != 1 {
		t.Fatalf("turnsPerDay = %d, want the policy's 1", adm.Access.TurnsPerDay)
	}
	if err := a.ClaimTurn(ctx, source(), adm); err != nil {
		t.Fatalf("first claim = %v", err)
	}
	if err := a.ClaimTurn(ctx, source(), adm); apperror.As(err).StatusCode() != 429 {
		t.Fatalf("second claim = %v, want 429 quota", err)
	}

	// Tightening the policy before the next authorization binds the new
	// limit at once — the earlier spend does not carry over.
	if _, err := a.SavePolicy(ctx, "limited", valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:     []string{"/tmp"},
		Projects:    []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		TurnsPerDay: 5,
		MemoryScope: valueobject.MemoryScopeNone,
	}); err != nil {
		t.Fatal(err)
	}
	adm2, err := a.AuthorizeTurn(ctx, source())
	if err != nil || adm2.Access.TurnsPerDay != 5 {
		t.Fatalf("re-authorize = %+v, %v", adm2, err)
	}
}

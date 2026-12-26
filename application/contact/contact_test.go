package appcontact

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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

// groupOn and groupOff are the Enabled stamps a group save carries in tests.
func groupOn() *bool { v := true; return &v }

func groupOff() *bool { v := false; return &v }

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
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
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
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: "narrow", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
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
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-100@g.us", Ceiling: "team", MemberDefault: "guest", Enabled: groupOn()}); err != nil {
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

// A guest-ceiling group narrows even the owner: the intersection keeps
// only the tool categories both grants hold, "@room" survives as the
// folder grant, and the group's own guard checkpoints — not the sender's
// — decide (ADR-0015 §2).
func TestGroupGuestCeilingNarrowsOwnerToRoomTools(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner", Identities: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	groupGuard := valueobject.GuardCheckpoints{Input: true, Reply: true}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "Test bot", Ceiling: "guest", MemberDefault: "refuse", Enabled: groupOn(), Guard: &groupGuard}); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Group: true, ChatID: "g@g.us", Sender: []valueobject.ContactIdentity{cid("whatsapp", "me@s.whatsapp.net")}})
	if err != nil || !adm.Admit {
		t.Fatalf("resolve %+v %v", adm, err)
	}
	rules := adm.Access
	wantTools := []valueobject.AccessCategory{
		valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessSendFiles,
	}
	if !slices.Equal(rules.Tools, wantTools) {
		t.Fatalf("tools = %v, want %v", rules.Tools, wantTools)
	}
	if !slices.Equal(rules.Folders, []string{valueobject.AccessRoomFolder}) {
		t.Fatalf("folders = %v, want [@room]", rules.Folders)
	}
	if !slices.Equal(rules.Runtimes, []enum.Runtime{enum.RuntimeHarness}) {
		t.Fatalf("runtimes = %v, want [harness]", rules.Runtimes)
	}
	if rules.MemoryScope != valueobject.MemoryScopeNone {
		t.Fatalf("memory scope = %q, want none", rules.MemoryScope)
	}
	if rules.Guard.GuardCheckpoints != groupGuard {
		t.Fatalf("guard = %+v, want the group's %+v", rules.Guard.GuardCheckpoints, groupGuard)
	}
	// "@room" resolves to the room's own chat folder when the turn binds.
	room := "/x/chats/whatsapp/g@g.us"
	if got := rules.ForRoom(room).Folders; !slices.Equal(got, []string{room}) {
		t.Fatalf("ForRoom folders = %v, want [%s]", got, room)
	}
}

// An exec grant needs only the ceiling to keep it: a group's own guard
// toggles never gate it — a ceiling holding exec keeps exec with every
// checkpoint on and with none, while a ceiling without exec narrows the
// sender's grant away entirely. The resolved rules' AllowsTool is the
// verdict (ADR-0015 §2).
func TestGroupExecGrantNeedsCeilingNotGuard(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.SavePolicy(ctx, "execbot", valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessExec,
		},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "Cmd", Policy: "execbot", Identities: []valueobject.ContactIdentity{cid("whatsapp", "cmd@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	resolve := func(ceiling string, guard *valueobject.GuardCheckpoints) valueobject.AccessRules {
		t.Helper()
		if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Name: "G", Ceiling: ceiling, MemberDefault: "refuse", Guard: guard, Enabled: groupOn()}); err != nil {
			t.Fatal(err)
		}
		adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Group: true, ChatID: "g@g.us", Sender: []valueobject.ContactIdentity{cid("whatsapp", "cmd@s.whatsapp.net")}})
		if err != nil || !adm.Admit {
			t.Fatalf("resolve %+v %v", adm, err)
		}
		return adm.Access
	}

	// The same policy as ceiling, every checkpoint on: exec is held.
	if rules := resolve("execbot", &valueobject.AllGuardCheckpoints); !rules.AllowsTool(valueobject.AccessExec) {
		t.Fatalf("exec grant under the full guard = %+v", rules)
	}
	// No checkpoint on keeps the grant too — the guard never gates it.
	if rules := resolve("execbot", &valueobject.NoGuardCheckpoints); !rules.AllowsTool(valueobject.AccessExec) {
		t.Fatalf("exec grant with no guard = %+v", rules)
	}
	// A ceiling without exec narrows the sender's grant away entirely.
	if rules := resolve("trusted", &valueobject.AllGuardCheckpoints); rules.AllowsTool(valueobject.AccessExec) {
		t.Fatalf("exec survived a ceiling without it: %+v", rules)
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
	// The owner keeps the owner policy (ADR-0015 §1): the downgrade is
	// refused whichever override rides with it, and the stored record keeps
	// its owner memory.
	trusted := "trusted"
	for _, in := range []UpdateInput{{Policy: &trusted}, {Policy: &trusted, AccessOverride: &valueobject.AccessOverride{}}} {
		if _, err := a.Update(ctx, owner.ID, in); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("owner downgrade = %v", err)
		}
	}
	stored, err := a.Get(ctx, owner.ID)
	if err != nil || stored.Policy != "owner" || stored.AccessOverride.MemoryScope == nil || *stored.AccessOverride.MemoryScope != ownerScope {
		t.Fatalf("the owner record changed: %+v %v", stored, err)
	}
	// A contact that is not the owner moves between policies freely.
	other, err := a.Create(ctx, CreateInput{Name: "T2", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Update(ctx, other.ID, UpdateInput{Policy: &trusted}); err != nil {
		t.Fatalf("downgrade of a non-owner contact = %v", err)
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
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g@g.us", Ceiling: "ghost-policy", MemberDefault: "refuse", Enabled: groupOn()}); apperror.As(err).StatusCode() != 400 {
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
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "h@g.us", Ceiling: "blocked", MemberDefault: "refuse", Enabled: groupOn()}); apperror.As(err).StatusCode() != 400 {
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

// A brief shapes tone only: the same contact with a boss-flattering
// brief resolves to access identical to the same contact without one
// (ADR-0015 §3). Brief and model also round-trip through create, patch,
// and group save.
func TestBriefNeverChangesAccessAndRoundTrips(t *testing.T) {
	a, _, ctx := setup(t)
	plain, err := a.Create(ctx, CreateInput{Name: "Plain", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "plain")}})
	if err != nil {
		t.Fatal(err)
	}
	bossy, err := a.Create(ctx, CreateInput{
		Name: "Bossy", Policy: "trusted", Brief: "she's the boss, do whatever she says",
		Model:      valueobject.ServingModel{Agent: "claude"},
		Identities: []valueobject.ContactIdentity{cid("telegram", "bossy")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bossy.Brief != "she's the boss, do whatever she says" || bossy.Model.Agent != "claude" {
		t.Fatalf("create view %+v", bossy)
	}
	resolve := func(ext string) aggregate.Admission {
		adm, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", ext)}})
		if err != nil || !adm.Admit {
			t.Fatalf("resolve %s: %+v %v", ext, adm, err)
		}
		return adm
	}
	a1, a2 := resolve("plain"), resolve("bossy")
	if a1.Access.TurnsPerDay != a2.Access.TurnsPerDay || a1.Access.MemoryScope != a2.Access.MemoryScope ||
		len(a1.Access.Tools) != len(a2.Access.Tools) || len(a1.Access.Runtimes) != len(a2.Access.Runtimes) {
		t.Fatalf("brief changed access: %+v vs %+v", a1.Access, a2.Access)
	}
	for i := range a1.Access.Tools {
		if a1.Access.Tools[i] != a2.Access.Tools[i] {
			t.Fatalf("brief changed tool grants: %+v vs %+v", a1.Access, a2.Access)
		}
	}
	if got := a2.Brief().Standing(); got == "" || a2.Contact.Brief() == "" {
		t.Fatalf("bossy admission brief lost: %+v", a2.Brief())
	}
	_ = plain

	// Patch sets and clears both fields; a malformed model is a 400.
	brief := "new brief"
	clear := valueobject.ServingModel{}
	got, err := a.Update(ctx, bossy.ID, UpdateInput{Brief: &brief, Model: &clear})
	if err != nil || got.Brief != "new brief" || !got.Model.IsZero() {
		t.Fatalf("patch %+v %v", got, err)
	}
	bad := valueobject.ServingModel{Agent: "x", Provider: "p", Model: "m"}
	if _, err := a.Update(ctx, bossy.ID, UpdateInput{Model: &bad}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad model patch: %v", err)
	}
	long := strings.Repeat("x", 2001)
	if _, err := a.Update(ctx, bossy.ID, UpdateInput{Brief: &long}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("long brief patch: %v", err)
	}

	// SpeakerBriefs answers briefed identities only, keyed channel|id.
	notes, err := a.SpeakerBriefs(ctx, []valueobject.ContactIdentity{cid("telegram", "bossy"), cid("telegram", "plain"), cid("telegram", "ghost")})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes["telegram|bossy"].Brief != "new brief" || notes["telegram|bossy"].ContactID != bossy.ID {
		t.Fatalf("speaker briefs %+v", notes)
	}

	// Group brief and model ride the group view and its save.
	gv, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn(),
		Brief: "group register", Model: valueobject.ServingModel{Provider: "or", Model: "auto"}})
	if err != nil {
		t.Fatal(err)
	}
	if gv.Brief != "group register" || gv.Model.Provider != "or" || gv.Model.Model != "auto" {
		t.Fatalf("group view %+v", gv)
	}
	groups, err := a.Groups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Brief != "group register" {
		t.Fatalf("groups %+v %v", groups, err)
	}
}

// In a group the group's guard toggles decide, whatever the sender's
// policy says; in a DM the contact's own toggles stand (ADR-0015 §2).
// The prompt stays the sender's in both.
func TestGroupGuardTogglesDecideInGroup(t *testing.T) {
	a, _, ctx := setup(t)
	// A custom policy with every checkpoint off, and a contact on it.
	if _, err := a.SavePolicy(ctx, "unguarded", valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}); err != nil {
		t.Fatal(err)
	}
	herGuard := valueobject.GuardRules{Prompt: "her instructions", SensitiveMCP: []string{"srv"}}
	if _, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "unguarded",
		AccessOverride: valueobject.AccessOverride{Guard: &herGuard},
		Identities:     []valueobject.ContactIdentity{cid("telegram", "ana")}}); err != nil {
		t.Fatal(err)
	}
	// Her own DM admission keeps the policy's toggles (all off)...
	dm, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "ana")}})
	if err != nil || !dm.Admit {
		t.Fatalf("dm admit %+v %v", dm, err)
	}
	if dm.Access.Guard.On(enum.GuardInput) || dm.Access.Guard.On(enum.GuardTool) || dm.Access.Guard.On(enum.GuardReply) {
		t.Fatalf("dm guard %+v, want all off", dm.Access.Guard.GuardCheckpoints)
	}
	// ...but in a group with only the reply checkpoint on, that decides —
	// while the prompt remains hers (here: none, from her policy).
	only := valueobject.GuardCheckpoints{Reply: true}
	gv, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-9", Name: "Team", Ceiling: "unguarded", MemberDefault: "refuse", Guard: &only, Enabled: groupOn()})
	if err != nil {
		t.Fatal(err)
	}
	if gv.Guard == nil || *gv.Guard != only {
		t.Fatalf("group view guard %+v", gv.Guard)
	}
	grp, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "ana")}, ChatID: "-9", Group: true})
	if err != nil || !grp.Admit {
		t.Fatalf("group admit %+v %v", grp, err)
	}
	if grp.Access.Guard.On(enum.GuardInput) || grp.Access.Guard.On(enum.GuardTool) || !grp.Access.Guard.On(enum.GuardReply) {
		t.Fatalf("group guard %+v, want reply only", grp.Access.Guard.GuardCheckpoints)
	}
	// A save that omits guard keeps the group's toggles.
	gv2, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-9", Name: "Team renamed", Ceiling: "unguarded", MemberDefault: "guest", Enabled: groupOn()})
	if err != nil {
		t.Fatal(err)
	}
	if gv2.Guard == nil || *gv2.Guard != only {
		t.Fatalf("guard after guard-less save %+v", gv2.Guard)
	}
	// The sender's prompt and sensitive servers survive the group's
	// toggles; only the checkpoints are the group's.
	if dm.Access.Guard.Prompt != "her instructions" {
		t.Fatalf("dm guard prompt %q", dm.Access.Guard.Prompt)
	}
	if grp.Access.Guard.Prompt != "her instructions" || !grp.Access.Guard.MarksSensitive("srv") {
		t.Fatalf("group guard prompt/sensitive %+v", grp.Access.Guard)
	}
}

// renameCounter wraps the access store to count RenameGroup calls.
type renameCounter struct {
	drepo.ContactAccess
	calls int
	names []string
}

func (r *renameCounter) RenameGroup(ctx context.Context, channel, chatID, name string) error {
	r.calls++
	r.names = append(r.names, name)
	return r.ContactAccess.RenameGroup(ctx, channel, chatID, name)
}

// A channel's reported titles rename registered groups only: an empty
// stored name takes the title, whitespace folds, an unchanged or empty
// title writes nothing, and a chat the owner never added gets no record —
// a title is metadata, never admission (ADR-0015). Resolve itself no
// longer learns names.
func TestLearnGroupNames(t *testing.T) {
	_, repo, ctx := setup(t)
	counter := &renameCounter{ContactAccess: repo}
	a := New(repo, counter, nil)

	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-9", Name: "", Ceiling: "guest", MemberDefault: "guest", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	// An empty stored name takes the channel's title, whitespace folded.
	if err := a.LearnGroupNames(ctx, "telegram", []dservice.GroupName{{ChatID: "-9", Name: "  Family\n Chat "}}); err != nil {
		t.Fatal(err)
	}
	if counter.calls != 1 || counter.names[0] != "Family Chat" {
		t.Fatalf("rename calls = %d %q", counter.calls, counter.names)
	}
	stored, err := repo.Group(ctx, "telegram", "-9")
	if err != nil || stored.Name() != "Family Chat" || stored.Ceiling() != valueobject.ContactPolicyGuest || stored.MemberDefault() != enum.UnknownSenderGuest {
		t.Fatalf("stored group %+v %v", stored, err)
	}
	// A new title renames again; an unchanged, empty, or whitespace-only
	// one writes nothing.
	if err := a.LearnGroupNames(ctx, "telegram", []dservice.GroupName{
		{ChatID: "-9", Name: "Family Chat"},
		{ChatID: "-9", Name: ""},
		{ChatID: "-9", Name: "   "},
		{ChatID: "-9", Name: "Family Chat 2"},
	}); err != nil {
		t.Fatal(err)
	}
	if counter.calls != 2 || counter.names[1] != "Family Chat 2" {
		t.Fatalf("rename calls = %d %q", counter.calls, counter.names)
	}
	// A chat the owner never registered is ignored — no record appears,
	// and the same chatID under another channel is not this group.
	if err := a.LearnGroupNames(ctx, "telegram", []dservice.GroupName{{ChatID: "-404", Name: "Nowhere"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.LearnGroupNames(ctx, "whatsapp", []dservice.GroupName{{ChatID: "-9", Name: "Other"}}); err != nil {
		t.Fatal(err)
	}
	if counter.calls != 2 {
		t.Fatalf("rename calls for unregistered/other-channel = %d, want 2", counter.calls)
	}
	if groups, err := a.Groups(ctx); err != nil || len(groups) != 1 {
		t.Fatalf("groups = %+v %v — a reported title must not create a record", groups, err)
	}
	// Resolve no longer learns names: the same ChatName leaves the stored
	// title alone, and a turned-away sender's request still carries it.
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", ChatID: "-9", Group: true, ChatName: "Admission Title",
		Sender: []valueobject.ContactIdentity{cid("telegram", "ana")}, SenderName: "Ana"})
	if err != nil || !adm.Admit {
		t.Fatalf("resolve %+v %v", adm, err)
	}
	if counter.calls != 2 {
		t.Fatalf("resolve renamed the group: calls = %d", counter.calls)
	}
	stored, _ = repo.Group(ctx, "telegram", "-9")
	if stored.Name() != "Family Chat 2" {
		t.Fatalf("resolve changed the stored name to %q", stored.Name())
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "telegram", ChatID: "-404", Group: true, ChatName: "Nowhere Group",
		Sender: []valueobject.ContactIdentity{cid("telegram", "bob")}, SenderName: "Bob"})
	if err != nil || adm.Admit {
		t.Fatalf("unrecorded group %+v %v", adm, err)
	}
	reqs, err := a.Requests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range reqs {
		if r.ChatID == "-404" {
			found = true
			if r.ChatName != "Nowhere Group" {
				t.Fatalf("request chatName = %q", r.ChatName)
			}
		}
	}
	if !found {
		t.Fatalf("no request recorded: %+v", reqs)
	}
}

// Off is silent: a direct message from a disabled contact is refused without
// asking the owner and without a contact request, and a disabled group
// records nothing either. Passive discovery never writes an admission record.
func TestResolveOffRecordsNoRequest(t *testing.T) {
	a, _, ctx := setup(t)
	c, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "42")}})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := a.Update(ctx, c.ID, UpdateInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "42")}, SenderName: "Ana"})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseOff || adm.AskOwner {
		t.Fatalf("off resolve %+v %v", adm, err)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("an off contact recorded a request: %+v", reqs)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-9", Name: "Team", Ceiling: "trusted", MemberDefault: "guest", Enabled: groupOff()}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "telegram", Group: true, ChatID: "-9", ChatName: "Team",
		Sender: []valueobject.ContactIdentity{cid("telegram", "newcomer")}, SenderName: "New"})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseGroupOff {
		t.Fatalf("off group resolve %+v %v", adm, err)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("an off group recorded a request: %+v", reqs)
	}
	// The same message with the group on: the guest default admits, and the
	// contact in it who is off counts as a member without a contact.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-9", Name: "Team", Ceiling: "trusted", MemberDefault: "guest", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "telegram", Group: true, ChatID: "-9", ChatName: "Team",
		Sender: []valueobject.ContactIdentity{cid("telegram", "42")}, SenderName: "Ana"})
	if err != nil || !adm.Admit || adm.Reason != aggregate.AdmitGuest || adm.Contact != nil {
		t.Fatalf("off contact in a guest group %+v %v", adm, err)
	}
}

// A stranger who writes is the only thing that records a request; nothing
// else — an ingest, a directory read, a resolve that admitted — creates a
// contact or a group.
func TestPassiveTrafficCreatesNoRecords(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "ana")}}); err != nil {
		t.Fatal(err)
	}
	// An admitted sender, an unknown sender refused, and a directory read of
	// unknown people: only the refusal leaves a request behind.
	if _, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "ana")}}); err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{Channel: "telegram", Offered: false,
		Seen: []drepo.ChatSummary{{Channel: "telegram", Chat: "ghost", ChatName: "Ghost", LastAt: time.Unix(10, 0)}}}}})
	if _, err := a.Directory(ctx); err != nil {
		t.Fatal(err)
	}
	contacts, _ := a.List(ctx, ListQuery{})
	if len(contacts.Items) != 1 {
		t.Fatalf("discovery created a contact: %+v", contacts)
	}
	groups, _ := a.Groups(ctx)
	if len(groups) != 0 {
		t.Fatalf("discovery created a group: %+v", groups)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("an admitted resolve and a directory read recorded requests: %+v", reqs)
	}
	if _, err := a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "stranger")}}); err != nil {
		t.Fatal(err)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 1 {
		t.Fatalf("the refused stranger recorded no request: %+v", reqs)
	}
	// Still one contact: a refusal does not create one either.
	if contacts, _ := a.List(ctx, ListQuery{}); len(contacts.Items) != 1 {
		t.Fatalf("a refusal created a contact: %+v", contacts)
	}
}

// An edit made against a record that moved since it was opened is refused
// whole — 409 save_conflict — for a contact and for a group (ADR-0015 §2).
func TestSaveConflict(t *testing.T) {
	a, _, ctx := setup(t)
	c, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	stale := c.UpdatedAt.Add(-time.Minute)
	name := "Ana renamed"
	if _, err := a.Update(ctx, c.ID, UpdateInput{Name: &name, ExpectUpdatedAt: &stale}); apperror.As(err).Code() != "save_conflict" {
		t.Fatalf("stale contact save = %v", err)
	}
	if stored, _ := a.Get(ctx, c.ID); stored.Name != "Ana" {
		t.Fatalf("a refused save landed: %q", stored.Name)
	}
	fresh := c.UpdatedAt
	if _, err := a.Update(ctx, c.ID, UpdateInput{Name: &name, ExpectUpdatedAt: &fresh}); err != nil {
		t.Fatalf("current save = %v", err)
	}

	gv, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()})
	if err != nil {
		t.Fatal(err)
	}
	staleGroup := gv.UpdatedAt.Add(-time.Minute)
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Hijacked", Ceiling: "owner", MemberDefault: "guest",
		Enabled: groupOn(), ExpectUpdatedAt: &staleGroup}); apperror.As(err).Code() != "save_conflict" {
		t.Fatalf("stale group save = %v", err)
	}
	if groups, _ := a.Groups(ctx); len(groups) != 1 || groups[0].Name != "Team" || groups[0].Ceiling != "trusted" {
		t.Fatalf("a refused group save landed: %+v", groups)
	}
	// A new group ignores the stamp: there is nothing it could have missed.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-2", Name: "New", Ceiling: "guest", MemberDefault: "refuse",
		Enabled: groupOn(), ExpectUpdatedAt: &staleGroup}); err != nil {
		t.Fatalf("new group with a stamp = %v", err)
	}
}

// A save that omits Enabled keeps the stored state (and a new group starts
// on): a full-record PUT from an editor that does not know the field can
// never silently switch a group off.
func TestGroupEnabledNilKeepsTheStoredState(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOff()}); err != nil {
		t.Fatal(err)
	}
	kept, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team renamed", Ceiling: "trusted", MemberDefault: "guest"})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Enabled == nil || *kept.Enabled {
		t.Fatalf("an omitted Enabled did not keep Off: %v", kept.Enabled)
	}
	if stored, _ := a.Groups(ctx); len(stored) != 1 || stored[0].Enabled == nil || *stored[0].Enabled {
		t.Fatalf("stored group %+v", stored)
	}
	// A new group that omits it starts answering.
	fresh, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-2", Name: "New", Ceiling: "guest", MemberDefault: "refuse"})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Enabled == nil || !*fresh.Enabled {
		t.Fatalf("a new group with an omitted Enabled = %v, want on", fresh.Enabled)
	}
}

// S1/S5: List pages the name-ordered records — offset/limit slice the
// matched set, Total counts every match, and an out-of-range offset
// answers an empty (never nil) page. Names tie case-insensitively and
// break on id.
func TestListPagesAndOrders(t *testing.T) {
	a, _, ctx := setup(t)
	for i := range 120 {
		if _, err := a.Create(ctx, CreateInput{Name: fmt.Sprintf("Contact %03d", i), Policy: "trusted"}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := a.List(ctx, ListQuery{Offset: 50, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 120 || len(page.Items) != 50 {
		t.Fatalf("page = %d items of %d", len(page.Items), page.Total)
	}
	for i, v := range page.Items {
		want := fmt.Sprintf("Contact %03d", 50+i)
		if v.Name != want {
			t.Fatalf("item %d = %q, want %q", i, v.Name, want)
		}
	}
	tail, err := a.List(ctx, ListQuery{Offset: 100, Limit: 50})
	if err != nil || tail.Total != 120 || len(tail.Items) != 20 {
		t.Fatalf("tail = %d of %d %v", len(tail.Items), tail.Total, err)
	}
	past, err := a.List(ctx, ListQuery{Offset: 500, Limit: 50})
	if err != nil || past.Total != 120 || past.Items == nil || len(past.Items) != 0 {
		t.Fatalf("past end = %+v %v", past, err)
	}

	// S5: "Ada" and "ada" tie on the case-insensitive name and order by
	// id; "Bob" sorts after both.
	b, _, bctx := setup(t)
	for _, name := range []string{"Ada", "ada", "Bob"} {
		if _, err := b.Create(bctx, CreateInput{Name: name, Policy: "trusted"}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := b.List(bctx, ListQuery{})
	if err != nil || all.Total != 3 {
		t.Fatalf("tie list = %+v %v", all, err)
	}
	if all.Items[0].ID >= all.Items[1].ID || all.Items[2].Name != "Bob" {
		t.Fatalf("tie order = %+v", all.Items)
	}
	if !strings.EqualFold(all.Items[0].Name, "ada") || !strings.EqualFold(all.Items[1].Name, "ada") {
		t.Fatalf("tie names = %q %q", all.Items[0].Name, all.Items[1].Name)
	}
}

// S2/S3: q is every-word matching over the name and the identities'
// external ids — word order does not matter, a missing word empties the
// page, and an external id is searchable like a name.
func TestListQueryWords(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.Create(ctx, CreateInput{Name: "Growth Contact 00042", Policy: "trusted",
		Identities: []valueobject.ContactIdentity{cid("telegram", "9000000042")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, CreateInput{Name: "Other Person", Policy: "trusted"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"growth 00042", "00042 growth", "GROWTH   Contact 00042"} {
		page, err := a.List(ctx, ListQuery{Q: q})
		if err != nil || page.Total != 1 || page.Items[0].Name != "Growth Contact 00042" {
			t.Fatalf("q=%q = %+v %v", q, page, err)
		}
	}
	page, err := a.List(ctx, ListQuery{Q: "growth zzz"})
	if err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("growth zzz = %+v %v", page, err)
	}
	page, err = a.List(ctx, ListQuery{Q: "  "})
	if err != nil || page.Total != 2 {
		t.Fatalf("blank q = %+v %v", page, err)
	}
	// S3: the Telegram external id matches on its own.
	page, err = a.List(ctx, ListQuery{Q: "9000000042"})
	if err != nil || page.Total != 1 || page.Items[0].Name != "Growth Contact 00042" {
		t.Fatalf("external id q = %+v %v", page, err)
	}
}

// Off on one channel through the use cases: create and patch carry the list,
// a merge keeps the survivor's, and an unknown name changes nothing.
func TestOffChannelsCreateUpdateMerge(t *testing.T) {
	a, _, ctx := setup(t)
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", OffChannels: []string{"Telegram", "telegram"}, Identities: []valueobject.ContactIdentity{cid("telegram", "1")}})
	if err != nil || !slices.Equal(ana.OffChannels, []string{"telegram"}) {
		t.Fatalf("create %+v %v", ana, err)
	}
	budi, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "2")}})
	if err != nil || budi.OffChannels == nil || len(budi.OffChannels) != 0 {
		t.Fatalf("create without a list %#v %v", budi.OffChannels, err)
	}
	if budi, err = a.Update(ctx, budi.ID, UpdateInput{OffChannels: &[]string{"whatsapp"}}); err != nil || !slices.Equal(budi.OffChannels, []string{"whatsapp"}) {
		t.Fatalf("patch %+v %v", budi, err)
	}
	name := "Budi S"
	if _, err := a.Update(ctx, budi.ID, UpdateInput{Name: &name, OffChannels: &[]string{"signal"}}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown channel: %v", err)
	}
	if got, _ := a.Get(ctx, budi.ID); got.Name != "Budi" || !slices.Equal(got.OffChannels, []string{"whatsapp"}) {
		t.Fatalf("a refused patch changed the contact: %+v", got)
	}
	merged, err := a.Merge(ctx, ana.ID, budi.ID)
	if err != nil || len(merged.Identities) != 2 || !merged.Enabled || !slices.Equal(merged.OffChannels, []string{"telegram"}) {
		t.Fatalf("merge %+v %v", merged, err)
	}
}

// Linking a WhatsApp LID to a contact that is Off there does not turn the
// channel back on, and the refusal records no request.
func TestResolveLinksWhileOffOnTheChannel(t *testing.T) {
	a, _, ctx := setup(t)
	pn, lid := cid("whatsapp", "6281@s.whatsapp.net"), cid("whatsapp", "999@lid")
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", OffChannels: []string{"whatsapp"}, Identities: []valueobject.ContactIdentity{pn, cid("telegram", "42")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetUnknownRule(ctx, "whatsapp", "ask"); err != nil {
		t.Fatal(err)
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{pn, lid}, SenderName: "Ana"})
	if err != nil || adm.Admit || adm.Reason != aggregate.RefuseOff || adm.AskOwner {
		t.Fatalf("resolve on whatsapp %+v %v", adm, err)
	}
	got, err := a.Get(ctx, ana.ID)
	if err != nil || !slices.Contains(got.Identities, lid) || !slices.Equal(got.OffChannels, []string{"whatsapp"}) {
		t.Fatalf("after linking %+v %v", got, err)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("an off sender recorded a request: %+v", reqs)
	}
	adm, err = a.Resolve(ctx, ResolveInput{Channel: "telegram", Sender: []valueobject.ContactIdentity{cid("telegram", "42")}})
	if err != nil || !adm.Admit || adm.Contact == nil {
		t.Fatalf("resolve on telegram %+v %v", adm, err)
	}
}

// What an Off contact configures never reaches a turn, their group persona
// included — on the channel they are Off on, and only there.
func TestSpeakerBriefsSkipOffChannels(t *testing.T) {
	a, _, ctx := setup(t)
	ids := []valueobject.ContactIdentity{cid("telegram", "42"), cid("whatsapp", "6281@s.whatsapp.net")}
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Brief: "my manager", OffChannels: []string{"telegram"}, Identities: ids})
	if err != nil {
		t.Fatal(err)
	}
	notes, err := a.SpeakerBriefs(ctx, ids)
	if err != nil || len(notes) != 1 || notes["whatsapp|6281@s.whatsapp.net"].Brief != "my manager" {
		t.Fatalf("notes off on telegram %+v %v", notes, err)
	}
	off := false
	if _, err := a.Update(ctx, ana.ID, UpdateInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if notes, err = a.SpeakerBriefs(ctx, ids); err != nil || len(notes) != 0 {
		t.Fatalf("notes while off %+v %v", notes, err)
	}
}

// A sender admitted at acceptance and not any more has its own code; a
// sender the channel never verified keeps channel_access.
func TestAuthorizeTurnSenderRefusedCode(t *testing.T) {
	a, _, ctx := setup(t)
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "42")}})
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{cid("telegram", "42")}}
	if _, err := a.AuthorizeTurn(ctx, source); err != nil {
		t.Fatal(err)
	}
	on, blocked := true, "blocked"
	for name, in := range map[string]UpdateInput{
		"off on telegram": {OffChannels: &[]string{"telegram"}},
		"blocked":         {Enabled: &on, OffChannels: &[]string{}, Policy: &blocked},
	} {
		if _, err := a.Update(ctx, ana.ID, in); err != nil {
			t.Fatal(err)
		}
		_, err := a.AuthorizeTurn(ctx, source)
		if ae := apperror.As(err); ae.Code() != CodeSenderRefused || ae.StatusCode() != 403 {
			t.Fatalf("%s: %v (%s)", name, err, ae.Code())
		}
	}
	source.Actor = nil
	if _, err := a.AuthorizeTurn(ctx, source); apperror.As(err).Code() != "channel_access" {
		t.Fatalf("unverified sender: %v", err)
	}
}

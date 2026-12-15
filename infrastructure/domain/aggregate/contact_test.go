package aggregate

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func cid(ch, ext string) valueobject.ContactIdentity {
	x, err := valueobject.NewContactIdentity(ch, ext)
	if err != nil {
		panic(err)
	}
	return x
}

func TestContactAbsorb(t *testing.T) {
	now := time.Unix(100, 0)
	a, _ := NewContact("", "A", valueobject.ContactPolicyTrusted, []valueobject.ContactIdentity{cid("whatsapp", "1")}, now)
	b, _ := NewContact("", "B", valueobject.ContactPolicyGuest, []valueobject.ContactIdentity{cid("telegram", "2"), cid("whatsapp", "1")}, now)
	if err := a.Absorb(b, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(a.Identities()) != 2 || !a.UpdatedAt().After(now) {
		t.Fatalf("%v %v", a.Identities(), a.UpdatedAt())
	}
	if err := a.Absorb(a, now); err == nil {
		t.Fatal("self merge accepted")
	}
	owner, _ := NewContact("", "Owner", valueobject.ContactPolicyOwner, nil, now)
	if err := a.Absorb(owner, now); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("owner merge: %v", err)
	}
}

func TestAdmitSender(t *testing.T) {
	owner, _ := NewContact("", "Owner", valueobject.ContactPolicyOwner, nil, time.Now())
	trusted, _ := NewContact("", "T", valueobject.ContactPolicyTrusted, nil, time.Now())
	blocked, _ := NewContact("", "B", valueobject.ContactPolicyBlocked, nil, time.Now())
	guestGroup, _ := NewContactGroup("whatsapp", "g@g.us", "G", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Now())
	askGroup, _ := NewContactGroup("whatsapp", "g@g.us", "G", valueobject.ContactPolicyTrusted, enum.UnknownSenderAsk, time.Now())
	cases := []struct {
		name       string
		c          *Contact
		group      bool
		g          *ContactGroup
		rule       enum.UnknownSenderRule
		admit      bool
		reason     AdmissionReason
		owner, ask bool
	}{
		{"dm contact", trusted, false, nil, enum.UnknownSenderRefuse, true, AdmitContact, false, false},
		{"dm owner", owner, false, nil, enum.UnknownSenderRefuse, true, AdmitContact, true, false},
		{"dm blocked", blocked, false, nil, enum.UnknownSenderRefuse, false, RefuseBlocked, false, false},
		{"dm unknown refuse", nil, false, nil, enum.UnknownSenderRefuse, false, RefuseUnknown, false, false},
		{"dm unknown ask", nil, false, nil, enum.UnknownSenderAsk, false, RefuseUnknown, false, true},
		{"dm unknown guest", nil, false, nil, enum.UnknownSenderGuest, true, AdmitGuest, false, false},
		{"group missing owner", owner, true, nil, enum.UnknownSenderGuest, false, RefuseGroupNotAdded, false, false},
		{"group known", trusted, true, guestGroup, enum.UnknownSenderRefuse, true, AdmitContact, false, false},
		{"group blocked", blocked, true, guestGroup, enum.UnknownSenderRefuse, false, RefuseBlocked, false, false},
		{"group unknown guest", nil, true, guestGroup, enum.UnknownSenderRefuse, true, AdmitGuest, false, false},
		{"group unknown ask", nil, true, askGroup, enum.UnknownSenderGuest, false, RefuseUnknown, false, true},
		{"group unknown refuse", nil, true, mustGroup(t, enum.UnknownSenderRefuse), enum.UnknownSenderGuest, false, RefuseUnknown, false, false},
	}
	for _, tc := range cases {
		got := AdmitSender(tc.c, tc.group, tc.g, tc.rule)
		if got.Admit != tc.admit || got.Reason != tc.reason || got.Owner != tc.owner || got.AskOwner != tc.ask {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

func mustGroup(t *testing.T, r enum.UnknownSenderRule) *ContactGroup {
	g, err := NewContactGroup("whatsapp", "g@g.us", "G", valueobject.ContactPolicyTrusted, r, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestAdmissionServingModelAndBrief(t *testing.T) {
	now := time.Now()
	ana, _ := NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, now)
	if err := ana.SetBrief("my manager", now); err != nil {
		t.Fatal(err)
	}
	if err := ana.SetModel(valueobject.ServingModel{Provider: "or", Model: "auto"}, now); err != nil {
		t.Fatal(err)
	}
	group, _ := NewContactGroup("whatsapp", "g@g.us", "Team", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, now)
	if err := group.SetBrief("concise"); err != nil {
		t.Fatal(err)
	}
	if err := group.SetModel(valueobject.ServingModel{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	rules := valueobject.AccessRules{Runtimes: []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent}}

	// DM: the contact's model and brief serve.
	dm := AdmitSender(ana, false, nil, enum.UnknownSenderRefuse)
	dm.Access = rules
	if got := dm.ServingModel(); got != (valueobject.ServingModel{Provider: "or", Model: "auto"}) {
		t.Fatalf("dm model %+v", got)
	}
	if b := dm.Brief(); b.Group || b.Name != "Ana" || b.Register != "my manager" {
		t.Fatalf("dm brief %+v", b)
	}

	// Group: the group's model and brief serve — never the sender's.
	grp := AdmitSender(ana, true, group, enum.UnknownSenderRefuse)
	grp.Access = rules
	if got := grp.ServingModel(); got != (valueobject.ServingModel{Agent: "claude"}) {
		t.Fatalf("group model %+v", got)
	}
	if b := grp.Brief(); !b.Group || b.Name != "Team" || b.Register != "concise" {
		t.Fatalf("group brief %+v", b)
	}
	// The group record rides a refused admission too.
	blocked, _ := NewContact("", "B", valueobject.ContactPolicyBlocked, nil, now)
	refused := AdmitSender(blocked, true, group, enum.UnknownSenderRefuse)
	if refused.Admit || refused.Group != group {
		t.Fatalf("refused group admission %+v", refused)
	}
	if got := refused.ServingModel(); !got.IsZero() {
		t.Fatalf("refused model %+v, want zero (no access)", got)
	}

	// A kind the access rules do not allow serves nothing: a guest
	// (harness-only) sender with an agent model falls back by zero.
	guest := AdmitSender(nil, false, nil, enum.UnknownSenderGuest)
	guest.Access = valueobject.AccessRules{Runtimes: []enum.Runtime{enum.RuntimeHarness}}
	guest.Contact = ana // ana's harness model would pass; use the agent instead below
	guest.Contact = nil
	_ = guest
	agentFan, _ := NewContact("", "Fan", valueobject.ContactPolicyGuest, nil, now)
	if err := agentFan.SetModel(valueobject.ServingModel{Agent: "claude"}, now); err != nil {
		t.Fatal(err)
	}
	adm := AdmitSender(agentFan, false, nil, enum.UnknownSenderRefuse)
	adm.Access = guest.Access
	if got := adm.ServingModel(); !got.IsZero() {
		t.Fatalf("agent model under harness-only rules = %+v, want zero", got)
	}
	// A guest with no contact has no brief.
	if b := AdmitSender(nil, false, nil, enum.UnknownSenderGuest).Brief(); b != (valueobject.ContactBrief{}) {
		t.Fatalf("guest brief %+v", b)
	}
}

func TestContactAndGroupBriefModelValidation(t *testing.T) {
	now := time.Now()
	c, err := NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetBrief("  padded  ", now); err != nil || c.Brief() != "padded" {
		t.Fatalf("trimmed brief %q %v", c.Brief(), err)
	}
	long := strings.Repeat("x", 2001)
	if err := c.SetBrief(long, now); err == nil {
		t.Fatal("2001-rune brief accepted")
	}
	if err := c.SetBrief(strings.Repeat("é", 2000), now); err != nil {
		t.Fatalf("2000-rune brief refused: %v", err)
	}
	if err := c.SetModel(valueobject.ServingModel{Agent: "a", Provider: "p", Model: "m"}, now); err == nil {
		t.Fatal("agent+provider model accepted")
	}
	if err := c.SetModel(valueobject.ServingModel{Provider: "p"}, now); err == nil {
		t.Fatal("provider-only model accepted")
	}

	// Absorb keeps the target's own brief and model.
	other, _ := NewContact("", "Other", valueobject.ContactPolicyGuest, []valueobject.ContactIdentity{cid("telegram", "o")}, now)
	_ = other.SetBrief("other brief", now)
	_ = other.SetModel(valueobject.ServingModel{Agent: "other-agent"}, now)
	_ = c.SetBrief("mine", now)
	_ = c.SetModel(valueobject.ServingModel{Agent: "mine"}, now)
	if err := c.Absorb(other, now); err != nil {
		t.Fatal(err)
	}
	if c.Brief() != "mine" || c.Model().Agent != "mine" {
		t.Fatalf("absorb took the source brief/model: %q %+v", c.Brief(), c.Model())
	}

	g, err := NewContactGroup("whatsapp", "g@g.us", "G", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.SetBrief(long); err == nil {
		t.Fatal("2001-rune group brief accepted")
	}
	if err := g.SetModel(valueobject.ServingModel{Model: "m"}); err == nil {
		t.Fatal("model-without-provider group model accepted")
	}
	if err := g.SetBrief(" brief "); err != nil || g.Brief() != "brief" {
		t.Fatalf("group brief %q %v", g.Brief(), err)
	}
}

func TestBuiltinGuardDefaultsAndGroupDefault(t *testing.T) {
	owner, _ := BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	if owner.Rules().Guard.GuardCheckpoints != (valueobject.GuardCheckpoints{}) {
		t.Fatalf("owner guard %+v, want all off", owner.Rules().Guard.GuardCheckpoints)
	}
	if owner.Rules().Guard.Prompt != ownerGuardTemplate {
		t.Fatalf("owner template %q", owner.Rules().Guard.Prompt)
	}
	// owner does not grant anything by itself: the template is dormant words.
	if owner.Rules().Guard.Input || owner.Rules().Guard.Tool || owner.Rules().Guard.Reply {
		t.Fatal("owner policy turned a checkpoint on")
	}
	// A group ceiling (ORed checkpoints) activates the owner's own template
	// without replacing it: the sender's instructions win.
	ceiling := valueobject.AccessRules{Guard: valueobject.GuardRules{GuardCheckpoints: valueobject.AllGuardCheckpoints, Prompt: "ceiling words"}}
	groupRules := owner.Rules().Intersect(ceiling)
	if groupRules.Guard.GuardCheckpoints != valueobject.AllGuardCheckpoints {
		t.Fatalf("owner under a ceiling group guard %+v, want all on", groupRules.Guard.GuardCheckpoints)
	}
	if groupRules.Guard.Prompt != ownerGuardTemplate {
		t.Fatalf("owner under a ceiling prompt %q, want the owner template", groupRules.Guard.Prompt)
	}
	for id, want := range map[valueobject.PolicyID]string{
		valueobject.ContactPolicyTrusted: trustedGuardTemplate,
		valueobject.ContactPolicyGuest:   guestGuardTemplate,
	} {
		p, _ := BuiltinAccessPolicy(id)
		// The guard is opt-in (#127): the built-ins carry their
		// instructions but start with every checkpoint off.
		if p.Rules().Guard.GuardCheckpoints != valueobject.NoGuardCheckpoints {
			t.Fatalf("%s guard %+v, want all off", id, p.Rules().Guard.GuardCheckpoints)
		}
		if p.Rules().Guard.Prompt != want {
			t.Fatalf("%s template %q", id, p.Rules().Guard.Prompt)
		}
	}
	// blocked is never answered: no checkpoints, no instructions.
	blocked, _ := BuiltinAccessPolicy(valueobject.ContactPolicyBlocked)
	if g := blocked.Rules().Guard; g.GuardCheckpoints != (valueobject.GuardCheckpoints{}) || g.Prompt != "" || len(g.SensitiveMCP) != 0 {
		t.Fatalf("blocked guard %+v, want no block at all", g)
	}
	g, err := NewContactGroup("telegram", "g1", "G", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// A new group starts with the guard off — opt-in, like the built-ins
	// (#127).
	if g.Guard() != valueobject.NoGuardCheckpoints {
		t.Fatalf("new group guard %+v, want all off", g.Guard())
	}
	g.SetGuard(valueobject.GuardCheckpoints{Reply: true})
	if g.Guard() != (valueobject.GuardCheckpoints{Reply: true}) {
		t.Fatalf("group guard after set %+v", g.Guard())
	}
}

// The built-in trusted and guest grants (ADR-0015 §2): each works inside
// the chat's own folder ("@room"), and each keeps exec, owner memory, and
// the browser closed — none delegates the whole host. Their guard
// checkpoints start off: the guard is opt-in (#127).
func TestBuiltinTrustedAndGuestGrants(t *testing.T) {
	cases := []struct {
		id       valueobject.PolicyID
		tools    []valueobject.AccessCategory
		folders  []string
		runtimes []enum.Runtime
	}{
		{valueobject.ContactPolicyTrusted,
			[]valueobject.AccessCategory{
				valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace,
				valueobject.AccessNetwork, valueobject.AccessSendFiles,
			},
			[]string{valueobject.AccessRoomFolder},
			[]enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent}},
		{valueobject.ContactPolicyGuest,
			[]valueobject.AccessCategory{
				valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace,
				valueobject.AccessSendFiles,
			},
			[]string{valueobject.AccessRoomFolder},
			[]enum.Runtime{enum.RuntimeHarness}},
	}
	for _, tc := range cases {
		p, ok := BuiltinAccessPolicy(tc.id)
		if !ok {
			t.Fatalf("%s is not built in", tc.id)
		}
		rules := p.Rules()
		if !slices.Equal(rules.Tools, tc.tools) {
			t.Fatalf("%s tools = %v, want %v", tc.id, rules.Tools, tc.tools)
		}
		if !slices.Equal(rules.Folders, tc.folders) {
			t.Fatalf("%s folders = %v, want %v", tc.id, rules.Folders, tc.folders)
		}
		if !slices.Equal(rules.Runtimes, tc.runtimes) {
			t.Fatalf("%s runtimes = %v, want %v", tc.id, rules.Runtimes, tc.runtimes)
		}
		if rules.MemoryScope != valueobject.MemoryScopeNone {
			t.Fatalf("%s memory scope = %q, want none", tc.id, rules.MemoryScope)
		}
		if len(rules.MCPServers) != 0 || len(rules.Projects) != 0 || rules.TurnsPerDay != 0 {
			t.Fatalf("%s grants more than its lists: %+v", tc.id, rules)
		}
		if rules.Guard.GuardCheckpoints != valueobject.NoGuardCheckpoints {
			t.Fatalf("%s guard %+v, want all off", tc.id, rules.Guard.GuardCheckpoints)
		}
		// The closed half of the contract: no whole-host delegation, no
		// owner memory, no ambient bundled server.
		if rules.AllowsHostExec() {
			t.Fatalf("%s AllowsHostExec", tc.id)
		}
		if rules.AllowsOwnerMemory() {
			t.Fatalf("%s AllowsOwnerMemory", tc.id)
		}
		if rules.Unrestricted() {
			t.Fatalf("%s Unrestricted", tc.id)
		}
		for _, server := range []string{"browser", "memory"} {
			if rules.AllowsMCPServer(server, true, "") {
				t.Fatalf("%s reached bundled server %q", tc.id, server)
			}
		}
	}
}

func TestContactGroupRenameFoldsAndCaps(t *testing.T) {
	g, err := NewContactGroup("whatsapp", "g@g.us", "  Family\n\tChat   Group ", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if g.Name() != "Family Chat Group" {
		t.Fatalf("constructor fold = %q", g.Name())
	}
	if err := g.Rename("  a\n\n b\t c  "); err != nil || g.Name() != "a b c" {
		t.Fatalf("fold = %q %v", g.Name(), err)
	}
	long := strings.Repeat("é", 150)
	if err := g.Rename(long); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(g.Name())); n != 100 {
		t.Fatalf("capped runes = %d, want 100", n)
	}
	if err := g.Rename("   "); err != nil || g.Name() != "" {
		t.Fatalf("blank rename = %q %v", g.Name(), err)
	}
}

// Off is not Blocked (ADR-0015 §1): a disabled contact keeps its record and
// loses only the direct chat; in a group they are a member without a contact.
func TestAdmitSenderOff(t *testing.T) {
	now := time.Now()
	off, _ := NewContact("", "Off", valueobject.ContactPolicyTrusted, nil, now)
	if err := off.SetEnabled(false, now); err != nil {
		t.Fatal(err)
	}
	owner, _ := NewContact("", "Owner", valueobject.ContactPolicyOwner, nil, now)
	blocked, _ := NewContact("", "Blocked", valueobject.ContactPolicyBlocked, nil, now)
	guestGroup := mustGroup(t, enum.UnknownSenderGuest)
	refuseGroup := mustGroup(t, enum.UnknownSenderRefuse)
	blockedOff, _ := NewContact("", "Both", valueobject.ContactPolicyBlocked, nil, now)
	_ = blockedOff.SetEnabled(false, now)

	// Direct: refused as Off, with no stranger rule and no owner prompt.
	dm := AdmitSender(off, false, nil, enum.UnknownSenderAsk)
	if dm.Admit || dm.Reason != RefuseOff || dm.AskOwner || dm.Contact == nil || dm.Access.Runtimes != nil {
		t.Fatalf("off dm: %+v", dm)
	}
	// In a group with a guest member default: admitted as a guest, no contact.
	grp := AdmitSender(off, true, guestGroup, enum.UnknownSenderRefuse)
	if !grp.Admit || grp.Reason != AdmitGuest || grp.Contact != nil {
		t.Fatalf("off in guest group: %+v", grp)
	}
	// In a group that refuses strangers, the member default decides.
	if got := AdmitSender(off, true, refuseGroup, enum.UnknownSenderGuest); got.Admit || got.Reason != RefuseUnknown {
		t.Fatalf("off in refuse group: %+v", got)
	}
	// Blocked still refuses everywhere, a guest group included.
	if got := AdmitSender(blocked, true, guestGroup, enum.UnknownSenderRefuse); got.Admit || got.Reason != RefuseBlocked {
		t.Fatalf("blocked in guest group: %+v", got)
	}
	// Blocked outranks Off when a record carries both.
	if got := AdmitSender(blockedOff, false, nil, enum.UnknownSenderGuest); got.Reason != RefuseBlocked {
		t.Fatalf("blocked and off dm: %+v", got)
	}
	// The owner is never off, and the policy cannot be taken away.
	if err := owner.SetEnabled(false, now); err == nil {
		t.Fatal("the owner contact was turned off")
	}
	if !owner.Enabled() {
		t.Fatal("the owner is not enabled")
	}
	if err := owner.SetAccess(valueobject.ContactPolicyGuest, valueobject.AccessOverride{}, now); err == nil {
		t.Fatal("the owner policy was replaced")
	}
	// Turning a contact off and back on keeps everything it configures.
	ana, _ := NewContact("", "Ana", valueobject.ContactPolicyTrusted, []valueobject.ContactIdentity{cid("telegram", "42")}, now)
	_ = ana.SetBrief("my manager", now)
	_ = ana.SetModel(valueobject.ServingModel{Provider: "or", Model: "auto"}, now)
	override := valueobject.AccessOverride{TurnsPerDay: new(int)}
	*override.TurnsPerDay = 5
	_ = ana.SetAccess(valueobject.ContactPolicyTrusted, override, now)
	if err := ana.SetEnabled(false, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := ana.SetEnabled(true, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !ana.Enabled() || ana.Policy() != valueobject.ContactPolicyTrusted || ana.Brief() != "my manager" ||
		ana.Model() != (valueobject.ServingModel{Provider: "or", Model: "auto"}) || *ana.AccessOverride().TurnsPerDay != 5 ||
		len(ana.Identities()) != 1 {
		t.Fatalf("a re-enabled contact lost its configuration: %+v", ana)
	}
	// Off never outlives storage for the owner: a stored row that says
	// otherwise hydrates enabled.
	stored, err := HydrateContact(owner.ID(), "Owner", "", "", valueobject.ServingModel{}, valueobject.ContactPolicyOwner,
		valueobject.AccessOverride{}, nil, false, false, now, now)
	if err != nil || !stored.Enabled() {
		t.Fatalf("hydrated owner enabled=%v err=%v", stored != nil && stored.Enabled(), err)
	}
}

// A group that is Off answers nobody — the owner included — and keeps its
// configuration while it is off.
func TestAdmitSenderGroupOff(t *testing.T) {
	now := time.Now()
	owner, _ := NewContact("", "Owner", valueobject.ContactPolicyOwner, nil, now)
	trusted, _ := NewContact("", "T", valueobject.ContactPolicyTrusted, nil, now)
	group := mustGroup(t, enum.UnknownSenderGuest)
	_ = group.SetBrief("standup")
	_ = group.SetCeiling(valueobject.ContactPolicyOwner)
	group.SetEnabled(false, now.Add(time.Minute))

	for name, sender := range map[string]*Contact{"owner": owner, "contact": trusted, "unknown": nil} {
		if got := AdmitSender(sender, true, group, enum.UnknownSenderGuest); got.Admit || got.Reason != RefuseGroupOff {
			t.Fatalf("%s in an off group: %+v", name, got)
		}
	}
	group.SetEnabled(true, now.Add(2*time.Minute))
	if got := AdmitSender(trusted, true, group, enum.UnknownSenderRefuse); !got.Admit {
		t.Fatalf("re-enabled group refused a contact: %+v", got)
	}
	if group.Brief() != "standup" || group.Ceiling() != valueobject.ContactPolicyOwner || !group.UpdatedAt().After(now) {
		t.Fatalf("a re-enabled group lost its configuration: %+v", group)
	}
}

// Configured (ADR-0015 §1): a new contact or group starts unconfigured — an
// import is the caller that never marks; MarkConfigured flips it once and
// bumps updatedAt only on that transition.
func TestConfiguredMarking(t *testing.T) {
	now := time.Unix(100, 0)
	c, err := NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Configured() {
		t.Fatal("a new contact is configured")
	}
	c.MarkConfigured(now.Add(time.Minute))
	if !c.Configured() || !c.UpdatedAt().Equal(now.Add(time.Minute)) {
		t.Fatalf("after marking: configured=%v updatedAt=%v", c.Configured(), c.UpdatedAt())
	}
	c.MarkConfigured(now.Add(time.Hour))
	if !c.UpdatedAt().Equal(now.Add(time.Minute)) {
		t.Fatalf("a second marking moved updatedAt to %v", c.UpdatedAt())
	}

	g, err := NewContactGroup("whatsapp", "g@g.us", "G", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, now)
	if err != nil {
		t.Fatal(err)
	}
	if g.Configured() {
		t.Fatal("a new group is configured")
	}
	g.MarkConfigured(now.Add(time.Minute))
	if !g.Configured() || !g.UpdatedAt().Equal(now.Add(time.Minute)) {
		t.Fatalf("after marking: configured=%v updatedAt=%v", g.Configured(), g.UpdatedAt())
	}
	g.MarkConfigured(now.Add(time.Hour))
	if !g.UpdatedAt().Equal(now.Add(time.Minute)) {
		t.Fatalf("a second marking moved updatedAt to %v", g.UpdatedAt())
	}

	// Hydration restores the flag exactly as stored.
	stored, err := HydrateContact(c.ID(), "Ana", "", "", valueobject.ServingModel{}, valueobject.ContactPolicyTrusted,
		valueobject.AccessOverride{}, nil, true, true, now, now)
	if err != nil || !stored.Configured() {
		t.Fatalf("hydrated configured contact: %v %v", stored != nil && stored.Configured(), err)
	}
	hg, err := HydrateContactGroup("whatsapp", "g@g.us", "G", "", valueobject.ServingModel{}, valueobject.AllGuardCheckpoints,
		valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, true, false, now, now)
	if err != nil || hg.Configured() {
		t.Fatalf("hydrated unconfigured group: %v %v", hg != nil && hg.Configured(), err)
	}
}

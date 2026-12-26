package appcontact

import (
	"context"
	"encoding/base64"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeDirectory stands in for the channel app: what each channel lists live,
// what the archive saw, and the catalog's models.
type fakeDirectory struct {
	discoveries []ChannelDiscovery
	serving     []valueobject.ServingModel
	servingErr  error
}

func (f fakeDirectory) Discover(context.Context) []ChannelDiscovery { return f.discoveries }
func (f fakeDirectory) ServingModels(context.Context) ([]valueobject.ServingModel, error) {
	return f.serving, f.servingErr
}

func livePerson(id, name, push, alias string) dservice.DirectoryPerson {
	return dservice.DirectoryPerson{ExternalID: id, Name: name, PushName: push, Alias: alias}
}

func entryByKey(t *testing.T, rows []DirectoryEntry, key string) DirectoryEntry {
	t.Helper()
	for _, e := range rows {
		if e.Key == key {
			return e
		}
	}
	t.Fatalf("no entry %q in %v", key, keysOf(rows))
	return DirectoryEntry{}
}

func keysOf(rows []DirectoryEntry) []string {
	out := make([]string, 0, len(rows))
	for _, e := range rows {
		out = append(out, e.Key)
	}
	return out
}

func hasHealth(e DirectoryEntry, word string) bool {
	return slices.Contains(e.Health, word)
}

func hasSource(e DirectoryEntry, src string) bool {
	return slices.Contains(e.Sources, src)
}

// One entry per person: a record and the live address book naming the same
// identity fold into the record's row, with both sources listed.
func TestDirectoryFoldsTheAddressBookIntoTheRecord(t *testing.T) {
	a, _, ctx := setup(t)
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "42")}})
	if err != nil {
		t.Fatal(err)
	}
	lastAt := time.Unix(500, 0)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{
		Channel: "telegram", Connected: true, Offered: false,
		Seen: []drepo.ChatSummary{{Channel: "telegram", Chat: "42", ChatName: "Ana from work", LastAt: lastAt}},
	}}})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.People) != 1 {
		t.Fatalf("people = %v", keysOf(dir.People))
	}
	e := entryByKey(t, dir.People, "contact:"+ana.ID)
	if !e.Recorded || !e.Enabled || e.Status != "trusted" || e.StatusReason != "contact" || e.Policy != "trusted" {
		t.Fatalf("recorded person %+v", e)
	}
	if !hasSource(e, "record") || !hasSource(e, "archive") {
		t.Fatalf("sources = %v", e.Sources)
	}
	if e.Name != "Ana" || e.NameSource != "contact" {
		t.Fatalf("a record name must win: %q %q", e.Name, e.NameSource)
	}
	if e.LastSeenAt == nil || !e.LastSeenAt.Equal(lastAt) || e.ExternalID != "42" {
		t.Fatalf("last seen %v external %q", e.LastSeenAt, e.ExternalID)
	}
}

func TestDirectoryPeopleFromDiscovery(t *testing.T) {
	a, _, ctx := setup(t)
	if err := a.SetUnknownRule(ctx, "whatsapp", "guest"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetUnknownRule(ctx, "telegram", "refuse"); err != nil {
		t.Fatal(err)
	}
	seenAt := time.Unix(400, 0)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{
		{Channel: "whatsapp", Connected: true, Offered: true, Live: dservice.ChannelDirectory{
			People: []dservice.DirectoryPerson{
				livePerson("62811@s.whatsapp.net", "Budi", "bud", ""),
				livePerson("999@lid", "", "mystery", "62811@s.whatsapp.net"),
				livePerson("888@lid", "", "", ""),
			},
		}},
		{Channel: "telegram", Connected: false, Offered: false,
			Seen: []drepo.ChatSummary{{Channel: "telegram", Chat: "77", ChatName: "Rina", LastAt: seenAt}}},
	}})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// WhatsApp's unknown rule is guest: unrecorded people read as guest.
	budi := entryByKey(t, dir.People, "person:whatsapp:62811@s.whatsapp.net")
	if budi.Recorded || budi.Status != "guest" || budi.StatusReason != "stranger_rule" || budi.Name != "Budi" || budi.NameSource != "address_book" {
		t.Fatalf("address-book person %+v", budi)
	}
	if budi.Enabled {
		t.Fatal("an unrecorded person must not read as enabled")
	}
	// Telegram refuses strangers: the same discovery shape reads Off.
	rina := entryByKey(t, dir.People, "person:telegram:77")
	if rina.Status != "off" || rina.StatusReason != "stranger_rule" || rina.Name != "Rina" || rina.NameSource != "chat" {
		t.Fatalf("archive-only person %+v", rina)
	}
	if rina.LastSeenAt == nil || !rina.LastSeenAt.Equal(seenAt) {
		t.Fatalf("archive last seen %v", rina.LastSeenAt)
	}
	// A LID with a push name is named from it; the alias makes both rows
	// duplicate candidates, pointing at each other, and neither is merged.
	lid := entryByKey(t, dir.People, "person:whatsapp:999@lid")
	if lid.Name != "mystery" || lid.NameSource != "push" {
		t.Fatalf("push-named LID %+v", lid)
	}
	if !hasHealth(lid, HealthDuplicate) || len(lid.Duplicates) != 1 || lid.Duplicates[0] != "person:whatsapp:62811@s.whatsapp.net" {
		t.Fatalf("lid duplicates %v health %v", lid.Duplicates, lid.Health)
	}
	if !hasHealth(budi, HealthDuplicate) || budi.Duplicates[0] != "person:whatsapp:999@lid" {
		t.Fatalf("pn duplicates %v health %v", budi.Duplicates, budi.Health)
	}
	// A nameless LID-only address is unnamed and lid_only — health, never a
	// status.
	lidOnly := entryByKey(t, dir.People, "person:whatsapp:888@lid")
	if lidOnly.Name != "" || !hasHealth(lidOnly, HealthUnnamed) || !hasHealth(lidOnly, HealthLIDOnly) {
		t.Fatalf("unnamed LID %+v", lidOnly)
	}
	if lidOnly.Status != "guest" {
		t.Fatalf("health leaked into status: %q", lidOnly.Status)
	}
	// Coverage says how honest each channel is.
	cov := map[string]ChannelCoverage{}
	for _, c := range dir.Coverage {
		cov[c.Channel] = c
	}
	if w := cov["whatsapp"]; w.People != "address_book" || w.Groups != "joined" || w.StrangerRule != "guest" || w.Error != "" {
		t.Fatalf("whatsapp coverage %+v", w)
	}
	if tg := cov["telegram"]; tg.People != "seen_only" || tg.Groups != "seen_only" || tg.StrangerRule != "refuse" {
		t.Fatalf("telegram coverage %+v", tg)
	}
}

func TestDirectoryGroups(t *testing.T) {
	a, _, ctx := setup(t)
	// A recorded group that is joined, one recorded group the channel no
	// longer lists, a joined group with no record, and an archived one.
	joined, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "111@g.us", Name: "Kopi Pagi", Ceiling: "trusted", MemberDefault: "guest", Enabled: groupOn()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "222@g.us", Name: "Old crew", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	seenAt := time.Unix(600, 0)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{
		{Channel: "whatsapp", Connected: true, Offered: true, Live: dservice.ChannelDirectory{
			Groups: []dservice.DirectoryGroup{{ChatID: "111@g.us", Name: "Kopi Pagi 2", Participants: 9}},
		}},
		{Channel: "telegram", Offered: false,
			Seen: []drepo.ChatSummary{{Channel: "telegram", Chat: "-100", ChatName: "Team", Group: true, LastAt: seenAt}}},
	}})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kopi := entryByKey(t, dir.Groups, "group:whatsapp:111@g.us")
	// The live name outranks the record's, and the live member count rides it.
	if kopi.Name != "Kopi Pagi 2" || kopi.NameSource != "joined" || kopi.Participants != 9 {
		t.Fatalf("joined group %+v", kopi)
	}
	if kopi.Ceiling != "trusted" || kopi.MemberDefault != "guest" || kopi.Status != "guests_allowed" || !kopi.Enabled {
		t.Fatalf("recorded group %+v", kopi)
	}
	if hasHealth(kopi, HealthNotJoined) {
		t.Fatal("a joined group reads not_joined")
	}
	if kopi.UpdatedAt == nil || kopi.UpdatedAt.IsZero() {
		t.Fatal("a recorded group carries its updatedAt for expectUpdatedAt")
	}
	old := entryByKey(t, dir.Groups, "group:whatsapp:222@g.us")
	if !hasHealth(old, HealthNotJoined) || old.Name != "Old crew" {
		t.Fatalf("a recorded group missing from a healthy live list: %+v", old)
	}
	team := entryByKey(t, dir.Groups, "group:telegram:-100")
	if team.Recorded || team.Status != "off" || team.StatusReason != "not_added" || team.Name != "Team" || team.NameSource != "chat" {
		t.Fatalf("archived group without a record %+v", team)
	}
	if team.LastSeenAt == nil || !team.LastSeenAt.Equal(seenAt) {
		t.Fatalf("archived group last seen %v", team.LastSeenAt)
	}
	_ = joined
}

func TestDirectoryGroupErrorsAndModels(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "111@g.us", Name: "Kopi", Ceiling: "trusted", MemberDefault: "refuse",
		Model: valueobject.ServingModel{Provider: "or", Model: "gone"}, Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	contact, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "guest", Model: valueobject.ServingModel{Agent: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{
		serving: []valueobject.ServingModel{{Provider: "or", Model: "auto"}},
		discoveries: []ChannelDiscovery{{
			Channel: "whatsapp", Connected: true, Offered: true,
			Live: dservice.ChannelDirectory{GroupsError: "WhatsApp is not connected"},
		}},
	})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g := entryByKey(t, dir.Groups, "group:whatsapp:111@g.us")
	if !hasHealth(g, HealthStale) || !hasHealth(g, HealthModelMissing) {
		t.Fatalf("stale/unavailable group %+v", g)
	}
	c := entryByKey(t, dir.People, "contact:"+contact.ID)
	if !hasHealth(c, HealthModelMissing) {
		t.Fatalf("a missing agent is not flagged: %+v", c)
	}
	if cov := dir.Coverage[0]; cov.Groups != "seen_only" || cov.Error != "WhatsApp is not connected" {
		t.Fatalf("coverage error %+v", cov)
	}

	// A failed model read skips the check rather than flagging everything.
	a.UseDirectory(fakeDirectory{servingErr: context.Canceled})
	dir, err = a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hasHealth(entryByKey(t, dir.People, "contact:"+contact.ID), HealthModelMissing) {
		t.Fatal("an unreadable catalog flagged a model")
	}
}

func TestDirectoryOrderAndRequests(t *testing.T) {
	a, r, ctx := setup(t)
	owner, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	zed, err := a.Create(ctx, CreateInput{Name: "Zed", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := r.RecordRequest(ctx, valueobject.ContactRequest{Channel: "telegram", ExternalID: "77", Name: "Rina", FirstAt: now, LastAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := r.RecordRequest(ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "1@g.us", ChatID: "1@g.us", ChatName: "Bandung", Group: true, FirstAt: now, LastAt: now}); err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Owner first, then recorded before discovered, then name.
	if got := keysOf(dir.People); len(got) < 3 || got[0] != "contact:"+owner.ID || got[1] != "contact:"+zed.ID {
		t.Fatalf("order %v", got)
	}
	rina := entryByKey(t, dir.People, "person:telegram:77")
	if !hasSource(rina, "request") || rina.Request == nil || rina.Name != "Rina" || rina.NameSource != "request" {
		t.Fatalf("request person %+v", rina)
	}
	// A group request names both the group and the sender who wrote in it.
	bandung := entryByKey(t, dir.Groups, "group:whatsapp:1@g.us")
	if bandung.Status != "off" || bandung.StatusReason != "not_added" || bandung.Name != "Bandung" || !hasSource(bandung, "request") {
		t.Fatalf("request group %+v", bandung)
	}
	if sender := entryByKey(t, dir.People, "person:whatsapp:1@g.us"); !hasSource(sender, "request") {
		t.Fatalf("the group sender is not listed as a person: %+v", sender)
	}
}

// Off is shown as the decision it is, with the reason, and the record keeps
// everything else visible for the detail surface.
func TestDirectoryShowsOff(t *testing.T) {
	a, _, ctx := setup(t)
	c, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := a.Update(ctx, c.ID, UpdateInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	g, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team", Ceiling: "trusted", MemberDefault: "guest", Enabled: groupOff()})
	if err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	person := entryByKey(t, dir.People, "contact:"+c.ID)
	if person.Status != "off" || person.StatusReason != "disabled" || person.Enabled || person.Policy != "trusted" {
		t.Fatalf("off contact %+v", person)
	}
	group := entryByKey(t, dir.Groups, "group:telegram:-1")
	if group.Status != "off" || group.StatusReason != "disabled" || group.Enabled || group.MemberDefault != "guest" || group.Ceiling != "trusted" {
		t.Fatalf("off group %+v", group)
	}
	// Stored timestamps are whole seconds; the instant is what matters.
	if group.UpdatedAt == nil || group.UpdatedAt.Unix() != g.UpdatedAt.Unix() {
		t.Fatalf("group updatedAt %v want %v", group.UpdatedAt, g.UpdatedAt)
	}
}

// Discovery never creates, enables, or merges a record: a directory read of
// unknown people and joined groups leaves the store exactly as it was.
func TestDirectoryNeverWritesRecords(t *testing.T) {
	a, _, ctx := setup(t)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{
		Channel: "whatsapp", Connected: true, Offered: true,
		Live: dservice.ChannelDirectory{
			People: []dservice.DirectoryPerson{livePerson("62899@s.whatsapp.net", "New person", "", "")},
			Groups: []dservice.DirectoryGroup{{ChatID: "777@g.us", Name: "Joined but not added", Participants: 3}},
		},
		Seen: []drepo.ChatSummary{{Channel: "whatsapp", Chat: "62877@s.whatsapp.net", ChatName: "Seen", LastAt: time.Unix(100, 0)}},
	}}})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.People) != 2 || len(dir.Groups) != 1 {
		t.Fatalf("directory rows %v %v", keysOf(dir.People), keysOf(dir.Groups))
	}
	contacts, err := a.List(ctx, ListQuery{})
	if err != nil || len(contacts.Items) != 0 {
		t.Fatalf("a directory read created contacts: %v %v", contacts, err)
	}
	groups, err := a.Groups(ctx)
	if err != nil || len(groups) != 0 {
		t.Fatalf("a directory read created groups: %v %v", groups, err)
	}
	if reqs, _ := a.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("a directory read recorded requests: %v", reqs)
	}
}

// A record is not "confirmed live": while a channel cannot list its people,
// a record it would have to confirm is stale. And a channel that cannot
// enumerate groups says nothing about whether a group is joined — Telegram
// never makes a recorded group read not_joined.
func TestDirectoryStalenessFollowsTheLiveList(t *testing.T) {
	a, _, ctx := setup(t)
	budi, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "guest", Identities: []valueobject.ContactIdentity{cid("whatsapp", "62811@s.whatsapp.net")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-100", Name: "Team", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{
		{Channel: "whatsapp", Offered: true, Live: dservice.ChannelDirectory{
			PeopleError: "WhatsApp is not paired", GroupsError: "WhatsApp is not connected"}},
		{Channel: "telegram", Offered: false},
	}})
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b := entryByKey(t, dir.People, "contact:"+budi.ID); !hasHealth(b, HealthStale) {
		t.Fatalf("a record on an unreadable address book is not stale: %+v", b.Health)
	}
	if g := entryByKey(t, dir.Groups, "group:telegram:-100"); hasHealth(g, HealthNotJoined) || hasHealth(g, HealthStale) {
		t.Fatalf("a channel that lists no groups judged a group: %+v", g.Health)
	}
}

// ── paging ──────────────────────────────────────────────────────────────

func pageKeys(t *testing.T, p DirectoryPage) []string {
	t.Helper()
	out := make([]string, 0, len(p.Items))
	for _, e := range p.Items {
		out = append(out, e.Key)
	}
	return out
}

// Five people at two a page walk as three pages with no duplicates or skips,
// an empty Next on the last, and Matched counting the whole kind.
func TestDirectoryPageWalksEveryRowOnce(t *testing.T) {
	a, _, ctx := setup(t)
	names := []string{"Page Ana", "Page Budi", "Page Citra", "Page Dedi", "Page Esa"}
	for _, n := range names {
		if _, err := a.Create(ctx, CreateInput{Name: n, Policy: "trusted"}); err != nil {
			t.Fatal(err)
		}
	}
	a.UseDirectory(fakeDirectory{})
	var got []string
	cursor := ""
	for page := 0; ; page++ {
		if page == 4 {
			t.Fatal("more than three pages for five rows")
		}
		p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if p.Matched != 5 || p.Counts.People != 5 || p.Counts.Groups != 0 {
			t.Fatalf("page %d matched=%d counts=%+v", page, p.Matched, p.Counts)
		}
		if p.Items == nil {
			t.Fatal("items must never be null")
		}
		want := 2
		if page == 2 {
			want = 1
		}
		if len(p.Items) != want {
			t.Fatalf("page %d has %d items, want %d", page, len(p.Items), want)
		}
		got = append(got, pageKeys(t, p)...)
		if page < 2 && p.Next == "" {
			t.Fatalf("page %d ended early", page)
		}
		if page == 2 && p.Next != "" {
			t.Fatalf("last page still hands a cursor %q", p.Next)
		}
		cursor = p.Next
		if p.Next == "" {
			break
		}
	}
	// Order is the directory's: recorded, then name.
	ordered := mustPageAll(t, a, ctx)
	if len(ordered) != 5 {
		t.Fatalf("directory page %v", pageKeys(t, DirectoryPage{Items: ordered}))
	}
	for i := range got {
		if got[i] != ordered[i].Key {
			t.Fatalf("page order %v, directory order %v", got, keysOf(ordered))
		}
	}
}

func mustPageAll(t *testing.T, a *App, ctx context.Context) []DirectoryEntry {
	t.Helper()
	p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	return p.Items
}

// A row that arrives sorting before the cursor does not shift the page after
// it: the keyset position is the page's last row, not a count.
func TestDirectoryPageCursorIgnoresNewerRows(t *testing.T) {
	a, _, ctx := setup(t)
	base := time.Unix(1000, 0)
	seen := func(extra ...drepo.ChatSummary) []ChannelDiscovery {
		rows := []drepo.ChatSummary{
			{Channel: "telegram", Chat: "1", ChatName: "One", LastAt: base.Add(4 * time.Hour)},
			{Channel: "telegram", Chat: "2", ChatName: "Two", LastAt: base.Add(3 * time.Hour)},
			{Channel: "telegram", Chat: "3", ChatName: "Three", LastAt: base.Add(2 * time.Hour)},
			{Channel: "telegram", Chat: "4", ChatName: "Four", LastAt: base.Add(time.Hour)},
			{Channel: "telegram", Chat: "5", ChatName: "Five", LastAt: base},
		}
		return []ChannelDiscovery{{Channel: "telegram", Connected: true, Offered: false, Seen: append(rows, extra...)}}
	}
	a.UseDirectory(fakeDirectory{discoveries: seen()})
	p1, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := pageKeys(t, p1); len(got) != 2 || got[0] != "person:telegram:1" || got[1] != "person:telegram:2" {
		t.Fatalf("page 1 %v", got)
	}
	p2, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 2, Cursor: p1.Next})
	if err != nil {
		t.Fatal(err)
	}
	before := pageKeys(t, p2)
	if len(before) != 2 || before[0] != "person:telegram:3" || before[1] != "person:telegram:4" {
		t.Fatalf("page 2 %v", before)
	}
	// A brand-new row with the newest activity sorts ahead of the cursor;
	// the page after it must answer exactly what it answered before.
	a.UseDirectory(fakeDirectory{discoveries: seen(drepo.ChatSummary{Channel: "telegram", Chat: "0", ChatName: "Zero", LastAt: base.Add(9 * time.Hour)})})
	p2again, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 2, Cursor: p1.Next})
	if err != nil {
		t.Fatal(err)
	}
	if got := pageKeys(t, p2again); !slices.Equal(got, before) {
		t.Fatalf("page 2 shifted: %v, was %v", got, before)
	}
	p3, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 2, Cursor: p2again.Next})
	if err != nil {
		t.Fatal(err)
	}
	if got := pageKeys(t, p3); len(got) != 1 || got[0] != "person:telegram:5" || p3.Next != "" {
		t.Fatalf("page 3 %v next %q", got, p3.Next)
	}
}

// The server owns the filter words the chips send.
func TestDirectoryPageFilters(t *testing.T) {
	a, _, ctx := setup(t)
	if err := a.SetUnknownRule(ctx, "whatsapp", "guest"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetUnknownRule(ctx, "telegram", "refuse"); err != nil {
		t.Fatal(err)
	}
	mk := func(name, policy string, off bool) {
		c, err := a.Create(ctx, CreateInput{Name: name, Policy: policy})
		if err != nil {
			t.Fatal(err)
		}
		if off {
			if _, err := a.Update(ctx, c.ID, UpdateInput{Enabled: &[]bool{false}[0]}); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("Trusted One", "trusted", false)
	mk("Blocked One", "blocked", false)
	mk("Disabled One", "trusted", true)
	// A custom policy reads "custom" — an allowed status, not a builtin word.
	if _, err := a.SavePolicy(ctx, "family", valueobject.AccessRules{Runtimes: []enum.Runtime{enum.RuntimeHarness}}); err != nil {
		t.Fatal(err)
	}
	mk("Custom One", "family", false)
	seenAt := time.Unix(50, 0)
	// Groups: two answering, one disabled record; the archive adds a named
	// never-added group, an unnamed one, and a Telegram team.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g1@g.us", Name: "Answering One", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g2@g.us", Name: "Guests Here", Ceiling: "trusted", MemberDefault: "guest", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "g3@g.us", Name: "Disabled Group", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOff()}); err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{
		{Channel: "telegram", Connected: true, Offered: false,
			Seen: []drepo.ChatSummary{
				{Channel: "telegram", Chat: "stranger", ChatName: "Stranger", LastAt: seenAt},
				{Channel: "telegram", Chat: "-100", ChatName: "Archived Team", Group: true, LastAt: seenAt},
			}},
		{Channel: "whatsapp", Connected: true, Offered: false,
			Seen: []drepo.ChatSummary{
				{Channel: "whatsapp", Chat: "guestable", ChatName: "Guestable", LastAt: seenAt},
				{Channel: "whatsapp", Chat: "unnamed", LastAt: seenAt},
				{Channel: "whatsapp", Chat: "g4@g.us", ChatName: "Joined Four", Group: true, LastAt: seenAt},
				{Channel: "whatsapp", Chat: "g5@g.us", Group: true, LastAt: seenAt},
			}},
	}})

	keys := func(kind, filter string) []string {
		t.Helper()
		p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: kind, Filter: filter, Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		return pageKeys(t, p)
	}
	// People: trusted, custom, and the two whatsapp strangers the guest rule
	// answers are allowed — the unnamed one is allowed AND needs attention;
	// blocked and the two offs are not.
	allowed := keys("person", "allowed")
	if len(allowed) != 4 || !slices.Contains(allowed, "person:whatsapp:unnamed") {
		t.Fatalf("allowed %v", allowed)
	}
	off := keys("person", "off")
	if len(off) != 2 {
		t.Fatalf("off %v", off)
	}
	if got := keys("person", "blocked"); len(got) != 1 {
		t.Fatalf("blocked %v", got)
	}
	attention := keys("person", "attention")
	if len(attention) != 1 || attention[0] != "person:whatsapp:unnamed" {
		t.Fatalf("attention %v", attention)
	}
	// Groups: the two recorded answering groups; the disabled record and the
	// three never-added archive rows are off, and only the unnamed one needs
	// attention.
	if got := keys("group", "answering"); len(got) != 2 {
		t.Fatalf("answering %v", got)
	}
	if got := keys("group", "off"); len(got) != 4 {
		t.Fatalf("group off %v", got)
	}
	if got := keys("group", "attention"); len(got) != 1 || got[0] != "group:whatsapp:g5@g.us" {
		t.Fatalf("group attention %v", got)
	}
	// Counts are the unfiltered totals however narrow the page is.
	p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Filter: "blocked", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if p.Counts.People != 7 || p.Counts.Groups != 6 || p.Matched != 1 {
		t.Fatalf("counts %v matched %d", p.Counts, p.Matched)
	}
}

// The query finds a name, a +62 phone typed with its plus, and a chat id.
func TestDirectoryPageQuery(t *testing.T) {
	a, _, ctx := setup(t)
	if _, err := a.Create(ctx, CreateInput{Name: "Budi", Policy: "trusted",
		Identities: []valueobject.ContactIdentity{cid("whatsapp", "6281234567890@s.whatsapp.net")}}); err != nil {
		t.Fatal(err)
	}
	seenAt := time.Unix(50, 0)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{
		Channel: "whatsapp", Connected: true, Offered: true,
		Live: dservice.ChannelDirectory{
			People: []dservice.DirectoryPerson{livePerson("628999@s.whatsapp.net", "Sari", "", "")},
			Groups: []dservice.DirectoryGroup{{ChatID: "120363@g.us", Name: "Kopi Pagi"}},
		},
		Seen: []drepo.ChatSummary{{Channel: "whatsapp", Chat: "77", ChatName: "Archived", LastAt: seenAt}},
	}}})
	find := func(kind, q string) []string {
		t.Helper()
		p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: kind, Query: q, Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		return pageKeys(t, p)
	}
	if got := find("person", "budi"); len(got) != 1 || got[0] != "contact:"+mustContactID(t, a, ctx, "Budi") {
		t.Fatalf("name query %v", got)
	}
	// +62… finds the bare 62…@s.whatsapp.net identity.
	if got := find("person", "+62812"); len(got) != 1 {
		t.Fatalf("+phone query %v", got)
	}
	if got := find("person", "628999"); len(got) != 1 || got[0] != "person:whatsapp:628999@s.whatsapp.net" {
		t.Fatalf("id query %v", got)
	}
	if got := find("group", "kopi"); len(got) != 1 || got[0] != "group:whatsapp:120363@g.us" {
		t.Fatalf("group name query %v", got)
	}
	if got := find("group", "120363"); len(got) != 1 {
		t.Fatalf("chatId query %v", got)
	}
	if got := find("person", "sari"); len(got) != 1 {
		t.Fatalf("address-book name %v", got)
	}
	if got := find("person", "nobody-here"); len(got) != 0 {
		t.Fatalf("miss %v", got)
	}
}

func mustContactID(t *testing.T, a *App, ctx context.Context, name string) string {
	t.Helper()
	page, err := a.List(ctx, ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range page.Items {
		if c.Name == name {
			return c.ID
		}
	}
	t.Fatalf("no contact %q", name)
	return ""
}

// A malformed page request is a 400 invalid_query, never a panic or a 500.
func TestDirectoryPageRejectsBadQueries(t *testing.T) {
	a, _, ctx := setup(t)
	a.UseDirectory(fakeDirectory{})
	bad := func(q DirectoryQuery) {
		t.Helper()
		if _, err := a.DirectoryPage(ctx, q); err == nil {
			t.Fatalf("%+v accepted", q)
		} else if apperror.As(err).StatusCode() != 400 {
			t.Fatalf("%+v = %v, want 400", q, err)
		}
	}
	bad(DirectoryQuery{Kind: "bogus"})
	bad(DirectoryQuery{Kind: "person", Filter: "answering"})
	bad(DirectoryQuery{Kind: "group", Filter: "allowed"})
	bad(DirectoryQuery{Kind: "person", Filter: "bogus"})
	bad(DirectoryQuery{Kind: "person", Cursor: "!!!not-base64!!!"})
	bad(DirectoryQuery{Kind: "person", Cursor: base64.RawURLEncoding.EncodeToString([]byte(`{"k":""}`))})
	bad(DirectoryQuery{Kind: "person", Limit: -1})
	bad(DirectoryQuery{Kind: "person", Limit: 201})
	// The defaults are accepted: no kind is the transport's job to default,
	// but 0 limit and empty query/filter/cursor are the first page.
	if _, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person"}); err != nil {
		t.Fatal(err)
	}
}

// One entry's page resolves its duplicate candidates to entries; an absent
// key is a 404.
func TestDirectoryEntryResolvesDuplicates(t *testing.T) {
	a, _, ctx := setup(t)
	ana, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "1")}})
	if err != nil {
		t.Fatal(err)
	}
	// Same normalized name: the projection flags both as duplicate candidates.
	other, err := a.Create(ctx, CreateInput{Name: "ana ", Policy: "guest", Identities: []valueobject.ContactIdentity{cid("telegram", "2")}})
	if err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{})
	view, err := a.DirectoryEntry(ctx, "contact:"+ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Entry.Key != "contact:"+ana.ID || view.Entry.Name != "Ana" {
		t.Fatalf("entry %+v", view.Entry)
	}
	if len(view.Duplicates) != 1 || view.Duplicates[0].Key != "contact:"+other.ID {
		t.Fatalf("duplicates %v", pageKeys(t, DirectoryPage{Items: view.Duplicates}))
	}
	// A group entry answers too, with no duplicates resolved to nothing.
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "telegram", ChatID: "-1", Name: "Team", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	gview, err := a.DirectoryEntry(ctx, "group:telegram:-1")
	if err != nil {
		t.Fatal(err)
	}
	if gview.Entry.Name != "Team" || gview.Duplicates == nil {
		t.Fatalf("group view %+v", gview)
	}
	if _, err := a.DirectoryEntry(ctx, "contact:nope"); err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("absent key = %v, want 404", err)
	}
	if _, err := a.DirectoryEntry(ctx, "person:telegram:99"); err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("absent person = %v, want 404", err)
	}
}

// Names differing only in case still order by key: the comparator is total,
// so a page boundary can never depend on map order.
func TestDirectoryPageCaseVariantsOrderByKey(t *testing.T) {
	a, _, ctx := setup(t)
	seenAt := time.Unix(50, 0)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{
		Channel: "telegram", Connected: true, Offered: false,
		Seen: []drepo.ChatSummary{
			{Channel: "telegram", Chat: "2", ChatName: "anna", LastAt: seenAt},
			{Channel: "telegram", Chat: "1", ChatName: "Anna", LastAt: seenAt},
		},
	}}})
	p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if got := pageKeys(t, p); len(got) != 2 || got[0] != "person:telegram:1" || got[1] != "person:telegram:2" {
		t.Fatalf("case-variant order %v", got)
	}
}

// Off per channel in the directory: an Off owner stays first across pages,
// a person nothing answers reads off, and the off filter also finds a
// person who is Off on one of their channels.
func TestDirectoryOffChannels(t *testing.T) {
	a, _, ctx := setup(t)
	a.UseDirectory(fakeDirectory{discoveries: []ChannelDiscovery{{Channel: "telegram",
		Seen: []drepo.ChatSummary{{Channel: "telegram", Chat: "-7", ChatName: "Team", Group: true, LastAt: time.Unix(5, 0)}}}}})
	off := false
	create := func(in CreateInput) string {
		t.Helper()
		v, err := a.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return "contact:" + v.ID
	}
	both := func(id string) []valueobject.ContactIdentity {
		return []valueobject.ContactIdentity{cid("telegram", id), cid("whatsapp", id)}
	}
	owner := create(CreateInput{Name: "Zed", Policy: "owner", Enabled: &off, Identities: both("1")})
	partly := create(CreateInput{Name: "Ana", Policy: "trusted", OffChannels: []string{"telegram"}, Identities: both("2")})
	only := create(CreateInput{Name: "Budi", Policy: "trusted", OffChannels: []string{"telegram"}, Identities: []valueobject.ContactIdentity{cid("telegram", "3")}})
	elsewhere := create(CreateInput{Name: "Citra", Policy: "trusted", OffChannels: []string{"whatsapp"}, Identities: []valueobject.ContactIdentity{cid("telegram", "4")}})
	blocked := create(CreateInput{Name: "Dodi", Policy: "blocked", Enabled: &off, OffChannels: []string{"telegram"}, Identities: []valueobject.ContactIdentity{cid("telegram", "5")}})

	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string][2]string{
		owner: {"off", "disabled"}, partly: {"trusted", "contact"}, only: {"off", "disabled"},
		elsewhere: {"trusted", "contact"}, blocked: {"blocked", "contact"},
	} {
		if e := entryByKey(t, dir.People, key); e.Status != want[0] || e.StatusReason != want[1] || e.OffChannels == nil {
			t.Fatalf("%s: %s/%s offChannels=%v, want %v", e.Name, e.Status, e.StatusReason, e.OffChannels, want)
		}
	}
	if e := entryByKey(t, dir.People, partly); !slices.Equal(e.OffChannels, []string{"telegram"}) {
		t.Fatalf("offChannels %v", e.OffChannels)
	}
	if len(dir.Groups) != 1 || dir.Groups[0].OffChannels == nil {
		t.Fatalf("groups %+v", dir.Groups)
	}

	// One row at a time from the Off owner: every row once, the owner first.
	var walked []string
	cursor := ""
	for range len(dir.People) + 1 {
		p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Cursor: cursor, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		walked = append(walked, pageKeys(t, p)...)
		if cursor = p.Next; cursor == "" {
			break
		}
	}
	if want := []string{owner, partly, only, elsewhere, blocked}; !slices.Equal(walked, want) {
		t.Fatalf("walked %v, want %v", walked, want)
	}

	for filter, want := range map[string][]string{
		"off": {owner, partly, only}, "allowed": {partly, elsewhere}, "blocked": {blocked},
	} {
		p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Filter: filter})
		if err != nil {
			t.Fatal(err)
		}
		if got := pageKeys(t, p); !slices.Equal(got, want) {
			t.Fatalf("filter %s = %v, want %v", filter, got, want)
		}
	}
}

package appcontact

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// setupForget opens the same database for the contact store and the chat
// archive, with the archive wired for an unlink.
func setupForget(t *testing.T) (*App, *repocontact.Repository, *repochatindex.Repository, context.Context) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repocontact.New(db)
	archive := repochatindex.New(db)
	a := New(repo, repo, nil)
	a.UseArchive(archive)
	return a, repo, archive, context.Background()
}

func mustContact(t *testing.T, repo *repocontact.Repository, ctx context.Context, name string, policy valueobject.PolicyID, ids ...valueobject.ContactIdentity) *aggregate.Contact {
	t.Helper()
	c, err := aggregate.NewContact("", name, policy, ids, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	return c
}

func mustGroup(t *testing.T, repo *repocontact.Repository, ctx context.Context, channel, chatID, name string) *aggregate.ContactGroup {
	t.Helper()
	g, err := aggregate.NewContactGroup(channel, chatID, name, valueobject.ContactPolicyTrusted, "refuse", time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveGroup(ctx, g, nil); err != nil {
		t.Fatal(err)
	}
	return g
}

func mustRequest(t *testing.T, repo *repocontact.Repository, ctx context.Context, q valueobject.ContactRequest) {
	t.Helper()
	now := time.Unix(1000, 0)
	q.FirstAt, q.LastAt, q.Count = now, now, 1
	if err := repo.RecordRequest(ctx, q); err != nil {
		t.Fatal(err)
	}
}

func mustMessage(t *testing.T, ix *repochatindex.Repository, ctx context.Context, m drepo.ChatMessage) {
	t.Helper()
	m.At = time.Unix(1000, 0)
	m.Live = true
	if err := ix.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
}

func archiveCount(t *testing.T, ix *repochatindex.Repository, ctx context.Context, channel, query string) int {
	t.Helper()
	page, err := ix.Search(ctx, drepo.ChatSearch{Channel: channel, Query: query, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Messages)
}

// Unlinking a channel forgets what it showed and the owner never configured
// (ADR-0015 §1): unconfigured contacts and groups on that channel, the
// requests they drew, and the archived chats no kept record names. The
// owner, configured records, other channels' records, and a kept group's
// requests stay.
func TestForgetChannelPurgesUnconfiguredOnly(t *testing.T) {
	a, repo, ix, ctx := setupForget(t)
	trusted := valueobject.ContactPolicyTrusted

	// Configured the owner's way: saved through the app, so both count as
	// configured and must survive.
	kept, err := a.Create(ctx, CreateInput{Name: "Kept", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("whatsapp", "kept@s.whatsapp.net")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "kept@g.us", Name: "Kept Group", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}

	// Imported defaults: stored straight through the repository, never
	// marked — the owner's own record included.
	owner := mustContact(t, repo, ctx, "Owner", valueobject.ContactPolicyOwner, cid("whatsapp", "me@s.whatsapp.net"))
	gone := mustContact(t, repo, ctx, "Gone", trusted, cid("whatsapp", "gone@s.whatsapp.net"), cid("whatsapp", "gone@lid"))
	otherChannel := mustContact(t, repo, ctx, "Elsewhere", trusted, cid("telegram", "42"))
	mustGroup(t, repo, ctx, "whatsapp", "gone@g.us", "Gone Group")
	mustGroup(t, repo, ctx, "telegram", "-9", "Telegram Group")

	// The directory says which side of the line each record sits on.
	dir, err := a.Directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	find := func(rows []DirectoryEntry, match func(DirectoryEntry) bool) DirectoryEntry {
		for _, e := range rows {
			if match(e) {
				return e
			}
		}
		t.Fatalf("no entry in %+v", rows)
		return DirectoryEntry{}
	}
	if e := find(dir.People, func(e DirectoryEntry) bool { return e.ContactID == kept.ID }); !e.Configured {
		t.Fatalf("a saved contact reads configured=false: %+v", e)
	}
	if e := find(dir.People, func(e DirectoryEntry) bool { return e.ContactID == gone.ID() }); e.Configured {
		t.Fatalf("an imported contact reads configured=true: %+v", e)
	}
	if e := find(dir.Groups, func(e DirectoryEntry) bool { return e.ChatID == "kept@g.us" }); !e.Configured {
		t.Fatalf("a saved group reads configured=false: %+v", e)
	}
	if e := find(dir.Groups, func(e DirectoryEntry) bool { return e.ChatID == "gone@g.us" }); e.Configured {
		t.Fatalf("an imported group reads configured=true: %+v", e)
	}

	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "gone@s.whatsapp.net", Name: "Gone"})
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "kept@s.whatsapp.net", Name: "Kept"})
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "stranger@s.whatsapp.net", ChatID: "kept@g.us", ChatName: "Kept Group", Group: true, Name: "Stranger"})
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "outsider@s.whatsapp.net", ChatID: "gone@g.us", ChatName: "Gone Group", Group: true, Name: "Outsider"})
	// One sender, two rows: a direct-chat row nobody kept, and a group row in
	// a kept group. The purge decides per row, so only the DM row goes.
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "mixed@s.whatsapp.net", Name: "Mixed"})
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "mixed@s.whatsapp.net", ChatID: "kept@g.us", ChatName: "Kept Group", Group: true, Name: "Mixed"})
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "telegram", ExternalID: "123", Name: "Tele"})

	for _, m := range []drepo.ChatMessage{
		{Channel: "whatsapp", Chat: "kept@s.whatsapp.net", ID: "k1", Text: "keptword one"},
		{Channel: "whatsapp", Chat: "kept@s.whatsapp.net", ID: "k2", Text: "keptword two"},
		{Channel: "whatsapp", Chat: "gone@s.whatsapp.net", ID: "g1", Text: "goneword one"},
		{Channel: "whatsapp", Chat: "gone@s.whatsapp.net", ID: "g2", Text: "goneword two"},
		{Channel: "whatsapp", Chat: "kept@g.us", ID: "kg1", Group: true, Text: "keptgroupword"},
		{Channel: "whatsapp", Chat: "gone@g.us", ID: "gg1", Group: true, Text: "gonegroupword"},
		{Channel: "whatsapp", Chat: "someoneelse@s.whatsapp.net", ID: "s1", Text: "strangerword"},
		{Channel: "telegram", Chat: "42", ID: "t1", Text: "telegramword"},
	} {
		mustMessage(t, ix, ctx, m)
	}

	rep, err := a.ForgetChannel(ctx, "whatsapp")
	if err != nil {
		t.Fatal(err)
	}
	want := PurgeReport{Contacts: 1, Groups: 1, Requests: 3, Chats: 3, Messages: 4}
	if rep != want {
		t.Fatalf("report = %+v, want %+v", rep, want)
	}

	// Records: the unconfigured WhatsApp contact and group are gone; the
	// owner (never marked), the configured pair, and the Telegram-only
	// records stay.
	if _, err := repo.Get(ctx, gone.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unconfigured contact remains: %v", err)
	}
	for _, id := range []string{kept.ID, owner.ID(), otherChannel.ID()} {
		if _, err := repo.Get(ctx, id); err != nil {
			t.Fatalf("kept contact %s gone: %v", id, err)
		}
	}
	if _, err := repo.Group(ctx, "whatsapp", "gone@g.us"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unconfigured group remains: %v", err)
	}
	if _, err := repo.Group(ctx, "whatsapp", "kept@g.us"); err != nil {
		t.Fatalf("configured group gone: %v", err)
	}
	if _, err := repo.Group(ctx, "telegram", "-9"); err != nil {
		t.Fatalf("the other channel's group was touched: %v", err)
	}

	// Requests are decided and deleted per row: gone with their sender or
	// group; kept with a kept sender or a kept group; the other channel's
	// untouched. One sender's unkept DM row goes while their row in a kept
	// group stays.
	reqs, err := repo.Requests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]bool{}
	for _, r := range reqs {
		left[r.Channel+":"+r.ExternalID+":"+r.ChatID] = true
	}
	for _, goneKey := range []string{"whatsapp:gone@s.whatsapp.net:", "whatsapp:outsider@s.whatsapp.net:gone@g.us", "whatsapp:mixed@s.whatsapp.net:"} {
		if left[goneKey] {
			t.Fatalf("request %s remains in %+v", goneKey, reqs)
		}
	}
	for _, keptKey := range []string{"whatsapp:kept@s.whatsapp.net:", "whatsapp:stranger@s.whatsapp.net:kept@g.us", "whatsapp:mixed@s.whatsapp.net:kept@g.us", "telegram:123:"} {
		if !left[keptKey] {
			t.Fatalf("request %s was forgotten: %+v", keptKey, reqs)
		}
	}

	// The archive: chats no kept record names are dropped from the index
	// itself; kept chats and the other channel stay searchable.
	for query, n := range map[string]int{"goneword": 0, "gonegroupword": 0, "strangerword": 0, "keptword": 2, "keptgroupword": 1} {
		if got := archiveCount(t, ix, ctx, "whatsapp", query); got != n {
			t.Fatalf("whatsapp %q = %d messages, want %d", query, got, n)
		}
	}
	if got := archiveCount(t, ix, ctx, "telegram", "telegramword"); got != 1 {
		t.Fatalf("the other channel's archive was touched: %d messages", got)
	}

	// Every step is idempotent: a second unlink forgets nothing more.
	rep, err = a.ForgetChannel(ctx, "whatsapp")
	if err != nil {
		t.Fatal(err)
	}
	if rep != (PurgeReport{}) {
		t.Fatalf("second report = %+v, want empty", rep)
	}
}

// Without an archive wired, unlinking still forgets the stored records and
// their requests, and says nothing went wrong.
func TestForgetChannelWithoutArchive(t *testing.T) {
	a, repo, ctx := setup(t)
	gone := mustContact(t, repo, ctx, "Gone", valueobject.ContactPolicyTrusted, cid("whatsapp", "gone@s.whatsapp.net"))
	mustRequest(t, repo, ctx, valueobject.ContactRequest{Channel: "whatsapp", ExternalID: "gone@s.whatsapp.net", Name: "Gone"})

	rep, err := a.ForgetChannel(ctx, "whatsapp")
	if err != nil {
		t.Fatal(err)
	}
	if rep != (PurgeReport{Contacts: 1, Requests: 1}) {
		t.Fatalf("report = %+v, want one contact and one request", rep)
	}
	if _, err := repo.Get(ctx, gone.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unconfigured contact remains: %v", err)
	}
	if reqs, _ := repo.Requests(ctx); len(reqs) != 0 {
		t.Fatalf("requests remain: %+v", reqs)
	}
}

func TestForgetChannelRequiresAChannel(t *testing.T) {
	a, _, _ := setup(t)
	for _, channel := range []string{"", "  "} {
		if _, err := a.ForgetChannel(context.Background(), channel); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("channel %q err = %v, want 400", channel, err)
		}
	}
}

// The marking paths (§5): the owner's create, update, group save, and merge
// mark; Resolve's identity linking never does.
func TestConfiguredMarkingPaths(t *testing.T) {
	a, repo, ctx := setup(t)
	trusted := valueobject.ContactPolicyTrusted

	imported := mustContact(t, repo, ctx, "Imported", trusted, cid("whatsapp", "imported@s.whatsapp.net"))
	name := "Imported Renamed"
	if _, err := a.Update(ctx, imported.ID(), UpdateInput{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Get(ctx, imported.ID()); !got.Configured() {
		t.Fatal("an update did not mark the contact configured")
	}

	linked := mustContact(t, repo, ctx, "Linked", trusted, cid("whatsapp", "linked@s.whatsapp.net"))
	if _, err := a.Resolve(ctx, ResolveInput{Channel: "whatsapp", Sender: []valueobject.ContactIdentity{cid("whatsapp", "linked@s.whatsapp.net"), cid("whatsapp", "linked@lid")}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Get(ctx, linked.ID()); got.Configured() || len(got.Identities()) != 2 {
		t.Fatalf("identity linking marked or failed to link: configured=%v identities=%v", got.Configured(), got.Identities())
	}

	saved, err := a.Create(ctx, CreateInput{Name: "Saved", Policy: "trusted", Identities: []valueobject.ContactIdentity{cid("telegram", "7")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Merge(ctx, linked.ID(), saved.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Get(ctx, linked.ID()); !got.Configured() {
		t.Fatal("merging a configured contact did not mark the survivor")
	}

	plain := mustContact(t, repo, ctx, "Plain", trusted, cid("whatsapp", "plain@s.whatsapp.net"))
	plainFrom := mustContact(t, repo, ctx, "Plain From", trusted, cid("telegram", "8"))
	if _, err := a.Merge(ctx, plain.ID(), plainFrom.ID()); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Get(ctx, plain.ID()); !got.Configured() {
		t.Fatal("merging two imported contacts did not mark the survivor configured — a merge is an owner save")
	}

	mustGroup(t, repo, ctx, "whatsapp", "mark@g.us", "Mark")
	if got, _ := repo.Group(ctx, "whatsapp", "mark@g.us"); got.Configured() {
		t.Fatal("an imported group reads configured")
	}
	if _, err := a.SaveGroup(ctx, GroupView{Channel: "whatsapp", ChatID: "mark@g.us", Name: "Mark Renamed", Ceiling: "trusted", MemberDefault: "refuse", Enabled: groupOn()}); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.Group(ctx, "whatsapp", "mark@g.us"); !got.Configured() {
		t.Fatal("a group save did not mark the group configured")
	}
}

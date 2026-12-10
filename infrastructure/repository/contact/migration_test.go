package repocontact

import (
	"context"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestContactsMigrationFrom019(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n, _ := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if n <= 27 {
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
	wa := `{"enabled":true,"allowedNumbers":["6281111111111","6281378487032","*"],"allowedGroups":["120363000000000000@g.us"],"ownerNumber":"6281378487032","groupPolicy":"mention"}`
	tg := `{"enabled":true,"allowedUserIds":["111"],"allowedGroupIds":["-1001"],"ownerUserId":"520213916","groupPolicy":"mention"}`
	for channel, doc := range map[string]string{"whatsapp": wa, "telegram": tg, "telegram.offset": `251746324`} {
		if _, err := db.ExecContext(ctx, `INSERT INTO channel_settings(channel,document,updated_at) VALUES(?,?,1)`, channel, doc); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_links(channel,chat_id,thread_id,conversation_id,display_name,is_group,created_at) VALUES('telegram','-1002','','c1','Team',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_messages(channel,chat_id,message_id,sender_id,sender_name,at_ms,text) VALUES('whatsapp','x','m','6281111111111@s.whatsapp.net','Budi',1,'hi')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := New(db)
	cs, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("contacts = %d", len(cs))
	}
	var owner, budi, tg111 int
	for i, c := range cs {
		switch c.Policy() {
		case valueobject.ContactPolicyOwner:
			owner = i
		case valueobject.ContactPolicyTrusted:
			if c.Name() == "Budi" {
				budi = i
			} else {
				tg111 = i
			}
		}
	}
	ownerIDs := cs[owner].Identities()
	wantOwner := map[string]bool{"whatsapp:6281378487032@s.whatsapp.net": false, "telegram:520213916": false}
	for _, id := range ownerIDs {
		wantOwner[id.Channel+":"+id.ExternalID] = true
	}
	for k, ok := range wantOwner {
		if !ok {
			t.Fatalf("owner missing %s in %v", k, ownerIDs)
		}
	}
	if cs[budi].Name() != "Budi" || cs[tg111].Name() != "111" {
		t.Fatalf("trusted names %q %q", cs[budi].Name(), cs[tg111].Name())
	}

	if rule, _ := r.UnknownRule(ctx, "whatsapp"); rule != enum.UnknownSenderGuest {
		t.Fatalf("whatsapp rule %s", rule)
	}
	if rule, _ := r.UnknownRule(ctx, "telegram"); rule != enum.UnknownSenderRefuse {
		t.Fatalf("telegram rule %s", rule)
	}
	gs, err := r.Groups(ctx)
	if err != nil || len(gs) != 3 {
		t.Fatalf("groups %v %v", gs, err)
	}
	got := map[string]*struct{ name, def string }{}
	for _, g := range gs {
		got[g.Channel()+":"+g.ChatID()] = &struct{ name, def string }{g.Name(), string(g.MemberDefault())}
	}
	if got["whatsapp:120363000000000000@g.us"].def != "guest" || got["telegram:-1001"].def != "guest" || got["telegram:-1002"].def != "refuse" || got["telegram:-1002"].name != "Team" {
		t.Fatalf("groups %+v", got)
	}

	for channel, keys := range map[string]string{"whatsapp": "allowedNumbers,allowedGroups,ownerNumber", "telegram": "allowedUserIds,allowedGroupIds,ownerUserId"} {
		var doc string
		if err := db.QueryRowContext(ctx, `SELECT document FROM channel_settings WHERE channel=?`, channel).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		for _, k := range strings.Split(keys, ",") {
			if strings.Contains(doc, k) {
				t.Errorf("%s keeps %s: %s", channel, k, doc)
			}
		}
		if !strings.Contains(doc, "groupPolicy") || !strings.Contains(doc, "enabled") {
			t.Errorf("%s lost current keys: %s", channel, doc)
		}
	}
	var offset string
	if err := db.QueryRowContext(ctx, `SELECT document FROM channel_settings WHERE channel='telegram.offset'`).Scan(&offset); err != nil || offset != "251746324" {
		t.Fatalf("offset %q %v", offset, err)
	}

	// The migrated rows hydrate as ordinary repository contacts.
	found, err := r.FindByIdentities(ctx, []valueobject.ContactIdentity{{Channel: "whatsapp", ExternalID: "6281378487032@s.whatsapp.net"}})
	if err != nil || len(found) != 1 || !found[0].Owner() {
		t.Fatalf("hydrate owner %v %v", found, err)
	}
}

// 0039 adds Off without disturbing what a live install already has: every
// existing contact and group stays enabled, and every group's updated_at
// starts at its created_at so a first save compares against something real.
func TestOffMigrationKeepsExistingRecordsEnabled(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n, _ := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if n > 38 {
			continue
		}
		data, err := fs.ReadFile(migration.Files, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[e.Name()] = &fstest.MapFile{Data: data}
	}
	db, err := store.Open(ctx, path, before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,brief,model,policy,access_override,created_at,updated_at)
		VALUES('contact_old','Budi','','','{}','trusted','{}',100,100)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_identities(channel,external_id,contact_id) VALUES('whatsapp','62811@s.whatsapp.net','contact_old')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO contact_groups(channel,chat_id,name,ceiling,member_default,created_at)
		VALUES('whatsapp','120363000000000000@g.us','Old group','trusted','guest',500)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := New(db)
	c, err := r.Get(ctx, "contact_old")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Enabled() || c.Name() != "Budi" || len(c.Identities()) != 1 || !c.UpdatedAt().Equal(time.Unix(100, 0).UTC()) {
		t.Fatalf("migrated contact %+v", c)
	}
	g, err := r.Group(ctx, "whatsapp", "120363000000000000@g.us")
	if err != nil {
		t.Fatal(err)
	}
	if !g.Enabled() || !g.UpdatedAt().Equal(time.Unix(500, 0).UTC()) || !g.CreatedAt().Equal(time.Unix(500, 0).UTC()) {
		t.Fatalf("migrated group enabled=%v updated=%v created=%v", g.Enabled(), g.UpdatedAt(), g.CreatedAt())
	}
	if g.Name() != "Old group" || g.MemberDefault() != enum.UnknownSenderGuest {
		t.Fatalf("migrated group lost its fields: %+v", g)
	}
}

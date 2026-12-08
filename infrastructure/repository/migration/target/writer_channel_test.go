package target

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// A NusaMation channel document still names who may talk; the import
// carries it into contacts and stores the document without it.
func TestImportChannelSettingsCarriesPeopleIntoContacts(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := &Repository{db: db}
	var secrets int64
	outcome := &domain.SurfaceOutcome{}
	for key, value := range map[string]string{
		"channel.whatsapp.settings": `{"enabled":true,"allowedNumbers":["+62 811-1111-1111","6281378487032","*"],"allowedGroups":["120363@g.us"],"ownerNumber":"6281378487032","groupPolicy":"mention"}`,
		"channel.telegram.settings": `{"enabled":true,"allowedUserIds":["111"],"allowedGroupIds":["-1001"],"ownerUserId":"520213916","groupPolicy":"all"}`,
	} {
		if err := r.importSetting(ctx, domain.SettingRecord{Key: key, Value: value}, &secrets, outcome); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	contacts := repocontact.New(db)
	all, err := contacts.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string][]valueobject.ContactIdentity{}
	owners := 0
	for _, c := range all {
		byName[c.Name()] = c.Identities()
		if c.Owner() {
			owners++
		}
	}
	if owners != 1 || len(byName["Owner"]) != 2 || len(byName["+6281111111111"]) != 1 || len(byName["111"]) != 1 || len(all) != 3 {
		t.Fatalf("contacts = %+v (owners %d)", byName, owners)
	}
	if rule, _ := contacts.UnknownRule(ctx, "whatsapp"); rule != enum.UnknownSenderGuest {
		t.Fatalf("whatsapp unknown rule = %s", rule)
	}
	for _, g := range [][2]string{{"whatsapp", "120363@g.us"}, {"telegram", "-1001"}} {
		group, err := contacts.Group(ctx, g[0], g[1])
		if err != nil || group.MemberDefault() != enum.UnknownSenderGuest || group.Ceiling() != valueobject.ContactPolicyTrusted {
			t.Fatalf("group %v = %+v, %v", g, group, err)
		}
	}
	for _, channel := range []string{"whatsapp", "telegram"} {
		doc, err := repochannel.New(db).Get(ctx, channel)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(doc), "allowed") || strings.Contains(string(doc), "owner") || !strings.Contains(string(doc), "groupPolicy") {
			t.Fatalf("%s document = %s", channel, doc)
		}
		var probe map[string]any
		if json.Unmarshal(doc, &probe) != nil {
			t.Fatalf("%s document is not JSON: %s", channel, doc)
		}
	}
}

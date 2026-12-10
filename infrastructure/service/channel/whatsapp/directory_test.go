package whatsapp

import (
	"context"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

// The mapping from the device store to the directory is pure: the address
// book's names, the names people gave themselves, and the other address the
// LID map knows — with the batch read used for phone numbers and one lookup
// per LID. No client is involved, so the shape is provable.
func TestDirectoryPeopleMapsTheAddressBook(t *testing.T) {
	pn := types.NewJID("628111", types.DefaultUserServer)
	other := types.NewJID("628222", types.DefaultUserServer)
	lid := types.NewJID("999", types.HiddenUserServer)
	lidOther := types.NewJID("888", types.HiddenUserServer)
	group := types.NewJID("120363", types.GroupServer)
	contacts := map[types.JID]types.ContactInfo{
		pn:       {FullName: "Budi Santoso", FirstName: "Budi", PushName: "bud", BusinessName: "Warung Budi"},
		other:    {FirstName: "Rina", PushName: "rin"},
		lid:      {PushName: "mystery", BusinessName: "Toko Misteri"},
		lidOther: {},
		group:    {FullName: "A group is not a person"},
	}
	var batched []types.JID
	lidsForPN := func(pns []types.JID) (map[types.JID]types.JID, error) {
		batched = append(batched, pns...)
		return map[types.JID]types.JID{pn: lid}, nil
	}
	pnForLID := func(j types.JID) (types.JID, error) {
		switch j {
		case lid:
			return pn, nil
		case lidOther:
			return other, nil
		}
		return types.JID{}, nil
	}
	people := directoryPeople(contacts, pnForLID, lidsForPN, map[string]bool{})

	byID := map[string]int{}
	for i, p := range people {
		byID[p.ExternalID] = i
	}
	// Every address kind is listed as given — the caller filters none — and
	// the answer is sorted by address.
	if len(people) != len(contacts) {
		t.Fatalf("people = %+v", people)
	}
	// The owner's name wins: full, then first, then business.
	budi := people[byID[pn.ToNonAD().String()]]
	if budi.Name != "Budi Santoso" || budi.PushName != "bud" {
		t.Fatalf("full-name person %+v", budi)
	}
	rana := people[byID[other.ToNonAD().String()]]
	if rana.Name != "Rina" || rana.PushName != "rin" {
		t.Fatalf("first-name person %+v", rana)
	}
	// A phone number knows its LID from the one batch read…
	if budi.Alias != lid.ToNonAD().String() {
		t.Fatalf("pn alias = %q", budi.Alias)
	}
	// …and a LID knows its phone number, a business name standing in when
	// nobody named them.
	lidPerson := people[byID[lid.ToNonAD().String()]]
	if lidPerson.Name != "Toko Misteri" || lidPerson.Alias != pn.ToNonAD().String() {
		t.Fatalf("lid person %+v", lidPerson)
	}
	// A person with no name anywhere reads empty — the directory's unnamed
	// health, never a fabricated label.
	if p := people[byID[lidOther.ToNonAD().String()]]; p.Name != "" || p.PushName != "" {
		t.Fatalf("unnamed person %+v", p)
	}
	if len(batched) != 0 && len(batched) != countPNs(batched) {
		t.Fatalf("the batch read got a non-phone-number: %+v", batched)
	}
}

// The linked account's own addresses are never people the owner may meet, and
// a store read that yields no LIDs still lists everyone.
func TestDirectoryPeopleSkipsOwnAndSurvivesNoLIDMap(t *testing.T) {
	own := types.NewJID("628000", types.DefaultUserServer)
	friend := types.NewJID("628111", types.DefaultUserServer)
	contacts := map[types.JID]types.ContactInfo{
		own:    {FullName: "Me"},
		friend: {FullName: "Budi"},
	}
	people := directoryPeople(contacts, nil, nil, map[string]bool{own.ToNonAD().String(): true})
	if len(people) != 1 || people[0].Name != "Budi" || people[0].Alias != "" {
		t.Fatalf("people = %+v", people)
	}
}

func countPNs(js []types.JID) int {
	n := 0
	for _, j := range js {
		if userServer(j) {
			n++
		}
	}
	return n
}

// The adapter's half-by-half availability is honest: an unpaired device lists
// no people, and a disconnected one lists no groups.
func TestDirectoryAvailability(t *testing.T) {
	ch := New(t.TempDir()+"/store.db", "test", nil, nil, FakeServer{}, nil)
	dir := ch.Directory(context.Background())
	if dir.PeopleError != "WhatsApp is not paired" || dir.GroupsError == "" {
		t.Fatalf("unpaired directory %+v", dir)
	}
}

// Directory: what the linked account's device store can list without a
// message — the address book's people and, while connected, the groups the
// account is in (ADR-0015 §1). A paired device keeps its contacts locally, so
// people are listed even while the socket is down; groups need the server.
package whatsapp

import (
	"context"
	"slices"
	"strings"

	"go.mau.fi/whatsmeow/types"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

var _ dservice.DirectorySource = (*Channel)(nil)

// Directory answers what the account can list now, with each half's own
// availability: not paired lists no people, disconnected lists no groups.
func (c *Channel) Directory(ctx context.Context) dservice.ChannelDirectory {
	var out dservice.ChannelDirectory
	client := c.clientCopy()
	if client == nil || client.Store == nil || client.Store.ID == nil {
		out.PeopleError = "WhatsApp is not paired"
	} else {
		contacts, err := client.Store.Contacts.GetAllContacts(ctx)
		if err != nil {
			out.PeopleError = err.Error()
		} else {
			own := c.ownIDs()
			out.People = directoryPeople(contacts,
				func(j types.JID) (types.JID, error) { return client.Store.LIDs.GetPNForLID(ctx, j) },
				func(js []types.JID) (map[types.JID]types.JID, error) {
					return client.Store.LIDs.GetManyLIDsForPNs(ctx, js)
				},
				own)
		}
	}
	groups, err := c.Groups(ctx)
	if err != nil {
		out.GroupsError = err.Error()
		return out
	}
	out.Groups = make([]dservice.DirectoryGroup, 0, len(groups))
	for _, g := range groups {
		out.Groups = append(out.Groups, dservice.DirectoryGroup{ChatID: g.JID, Name: g.Name, Participants: g.Participants})
	}
	return out
}

// directoryPeople maps the device store's contact list into the directory's
// people: the owner's own name for them, the name they gave themselves, and
// the other address the LID map knows for the same person (PN for a LID, LID
// for a PN). pnForLID resolves one LID; lidsForPN resolves a batch of phone
// numbers in one read. skip holds the linked account's own addresses, which
// are never someone the owner may meet. The answer is sorted by address, so
// two reads of the same store read the same.
func directoryPeople(contacts map[types.JID]types.ContactInfo, pnForLID func(types.JID) (types.JID, error),
	lidsForPN func([]types.JID) (map[types.JID]types.JID, error), skip map[string]bool) []dservice.DirectoryPerson {
	jids := make([]types.JID, 0, len(contacts))
	for jid := range contacts {
		jids = append(jids, jid)
	}
	slices.SortFunc(jids, func(a, b types.JID) int { return strings.Compare(a.ToNonAD().String(), b.ToNonAD().String()) })

	// One batch read for every phone number's LID, then one lookup per LID.
	var pns []types.JID
	for _, jid := range jids {
		if userServer(jid) {
			pns = append(pns, jid)
		}
	}
	lids := map[types.JID]types.JID{}
	if len(pns) > 0 && lidsForPN != nil {
		if m, err := lidsForPN(pns); err == nil {
			lids = m
		}
	}
	pnOf := map[types.JID]types.JID{}
	if pnForLID != nil {
		for _, jid := range jids {
			if userServer(jid) || jid.IsEmpty() {
				continue
			}
			if pn, err := pnForLID(jid); err == nil && !pn.IsEmpty() {
				pnOf[jid] = pn
			}
		}
	}

	out := make([]dservice.DirectoryPerson, 0, len(jids))
	for _, jid := range jids {
		external := jid.ToNonAD().String()
		if external == "" || skip[external] {
			continue
		}
		info := contacts[jid]
		name := strings.TrimSpace(info.FullName)
		if name == "" {
			name = strings.TrimSpace(info.FirstName)
		}
		if name == "" {
			name = strings.TrimSpace(info.BusinessName)
		}
		alias := ""
		if userServer(jid) {
			if lid, ok := lids[jid]; ok && !lid.IsEmpty() {
				alias = lid.ToNonAD().String()
			}
		} else if pn, ok := pnOf[jid]; ok {
			alias = pn.ToNonAD().String()
		}
		out = append(out, dservice.DirectoryPerson{
			ExternalID: external,
			Name:       name,
			PushName:   strings.TrimSpace(info.PushName),
			Alias:      alias,
		})
	}
	return out
}

// userServer reports whether a JID is a phone-number address (as opposed to a
// LID, a group, or one of the other address kinds).
func userServer(jid types.JID) bool {
	return jid.Server == types.DefaultUserServer || jid.Server == types.HostedServer
}

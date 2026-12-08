package aggregate

import (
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

package whatsapp

import (
	"errors"
	"slices"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

// mentionGroup is one group's participants for the mention tests: two members
// reachable by phone number and LID, and one who only has a phone number.
func mentionGroup(mode types.AddressingMode) *types.GroupInfo {
	first := types.NewJID("628111000001", types.DefaultUserServer)
	firstLID := types.NewJID("99887766", types.HiddenUserServer)
	second := types.NewJID("628111000002", types.DefaultUserServer)
	secondLID := types.NewJID("99887767", types.HiddenUserServer)
	noLID := types.NewJID("628111000003", types.DefaultUserServer)
	return &types.GroupInfo{AddressingMode: mode, Participants: []types.GroupParticipant{
		{JID: first, PhoneNumber: first, LID: firstLID},
		{JID: second, PhoneNumber: second, LID: secondLID},
		{JID: noLID, PhoneNumber: noLID},
	}}
}

// A marker naming a participant becomes the mention WhatsApp accepts for that
// group's addressing mode: the phone JID in a phone-addressed group, the LID
// JID with the LID digits written in the text in a lid-addressed group.
func TestMentionsFollowTheGroupsAddressingMode(t *testing.T) {
	phone := types.NewJID("628111000001", types.DefaultUserServer)
	lid := types.NewJID("99887766", types.HiddenUserServer)

	phoneGroup := mentionIndexes(mentionGroup(types.AddressingModePN), nil)
	text, jids := applyMentions("@628111000001 please check", phoneGroup)
	if text != "@628111000001 please check" || !slices.Equal(jids, []string{phone.String()}) {
		t.Fatalf("phone group mention = %q %v, want the phone marker and %s", text, jids, phone)
	}
	// Naming the LID digits in a phone-addressed group still reaches the
	// person, with the marker rewritten to the phone number.
	text, jids = applyMentions("cc @99887766", phoneGroup)
	if text != "cc @628111000001" || !slices.Equal(jids, []string{phone.String()}) {
		t.Fatalf("phone group LID mention = %q %v, want cc @628111000001 and %s", text, jids, phone)
	}

	lidGroup := mentionIndexes(mentionGroup(types.AddressingModeLID), nil)
	text, jids = applyMentions("@628111000001 please check", lidGroup)
	if text != "@99887766 please check" || !slices.Equal(jids, []string{lid.String()}) {
		t.Fatalf("lid group mention = %q %v, want @99887766 and %s", text, jids, lid)
	}
	// A marker already written as the LID user is left as it is.
	text, jids = applyMentions("cc @99887766", lidGroup)
	if text != "cc @99887766" || !slices.Equal(jids, []string{lid.String()}) {
		t.Fatalf("lid group LID mention = %q %v, want the marker untouched and %s", text, jids, lid)
	}
}

// A marker no participant answers to stays plain text, and the message marks
// nobody: a longer number, an unknown one, an email address, and a member a
// lid-addressed group cannot name.
func TestMentionsLeaveUnknownMarkersAlone(t *testing.T) {
	lidGroup := mentionIndexes(mentionGroup(types.AddressingModeLID), nil)
	for _, text := range []string{
		"@6281110000019 hello",        // a longer number that starts with one
		"@628999999999 hello",         // nobody in the group
		"mail me at budi@example.com", // an address, not a marker
		"@628111000003 hello",         // a member with no LID in a lid group
		"no marker here",
	} {
		got, jids := applyMentions(text, lidGroup)
		if got != text || len(jids) != 0 {
			t.Fatalf("applyMentions(%q) = %q %v, want it unchanged with no mention", text, got, jids)
		}
	}

	// One known and one unknown marker in the same text: the known one is
	// rewritten and named, the unknown one is left as typed.
	got, jids := applyMentions("@628999999999 and @628111000002", lidGroup)
	if got != "@628999999999 and @99887767" || !slices.Equal(jids, []string{"99887767@lid"}) {
		t.Fatalf("mixed markers = %q %v, want the unknown kept and 99887767@lid named", got, jids)
	}
}

// The linked account's own address is never a mention, and naming the same
// participant twice puts one JID on the message.
func TestMentionsSkipOwnAccountOncePerParticipant(t *testing.T) {
	info := mentionGroup(types.AddressingModeLID)
	own := map[string]bool{"628111000001": true}
	text, jids := applyMentions("@628111000001 ping @628111000001", mentionIndexes(info, own))
	if text != "@628111000001 ping @628111000001" || len(jids) != 0 {
		t.Fatalf("own mention = %q %v, want it left as text", text, jids)
	}

	text, jids = applyMentions("@628111000002 and again @628111000002", mentionIndexes(info, own))
	if text != "@99887767 and again @99887767" || !slices.Equal(jids, []string{"99887767@lid"}) {
		t.Fatalf("repeated mention = %q %v, want both markers rewritten and one JID", text, jids)
	}
}

// A group reply marking a participant goes out as an extended text message
// with the MentionedJID list and its marker rewritten; a reply that marks
// nobody, a direct chat, and a group whose participants cannot be read all go
// out as plain text. The participant list is fetched once per mentionCacheTTL,
// and a failed lookup is cached too rather than retried on every reply.
func TestReplyMessageMentionsOnlyInAGroup(t *testing.T) {
	ctx := t.Context()
	ch := testLookupChannel()
	fake := &fakeLookup{loggedIn: true, groupInfo: mentionGroup(types.AddressingModeLID)}
	group := types.NewJID("120363000000000001", types.GroupServer)

	msg := ch.replyMessage(ctx, fake, group, "@628111000001 please check")
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@99887766 please check" || !slices.Equal(ext.GetContextInfo().GetMentionedJID(), []string{"99887766@lid"}) {
		t.Fatalf("group reply = %+v, want an extended text marking 99887766@lid", msg)
	}
	if msg.GetConversation() != "" {
		t.Fatalf("group reply also carries conversation text: %+v", msg)
	}

	_ = ch.replyMessage(ctx, fake, group, "@628111000002 hi again")
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want the cached list reused", fake.groupCalls)
	}

	dm := types.NewJID("628111000001", types.DefaultUserServer)
	if got := ch.replyMessage(ctx, fake, dm, "@628111000001 hi"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "@628111000001 hi" {
		t.Fatalf("direct chat reply = %+v, want plain text", got)
	}
	if got := ch.replyMessage(ctx, fake, group, "nobody marked here"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "nobody marked here" {
		t.Fatalf("unmarked group reply = %+v, want plain text", got)
	}
	if got := ch.replyMessage(ctx, fake, group, "@628999999999 unknown"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "@628999999999 unknown" {
		t.Fatalf("unknown marker reply = %+v, want plain text", got)
	}
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want no lookup for a direct chat or an unmarked text", fake.groupCalls)
	}

	failing := &fakeLookup{loggedIn: true, groupErr: errors.New("group not readable")}
	ch2 := testLookupChannel()
	other := types.NewJID("120363000000000002", types.GroupServer)
	reply := ch2.replyMessage(ctx, failing, other, "@628111000001 hello")
	if reply.GetExtendedTextMessage() != nil || reply.GetConversation() != "@628111000001 hello" {
		t.Fatalf("unreadable group reply = %+v, want plain text", reply)
	}
	_ = ch2.replyMessage(ctx, failing, other, "@628111000001 hello")
	if failing.groupCalls != 1 {
		t.Fatalf("failed participant lookups = %d, want the failure cached", failing.groupCalls)
	}
}

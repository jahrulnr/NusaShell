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
func TestTextMessageMentionsOnlyInAGroup(t *testing.T) {
	ctx := t.Context()
	ch := testLookupChannel()
	fake := &fakeLookup{loggedIn: true, groupInfo: mentionGroup(types.AddressingModeLID)}
	group := types.NewJID("120363000000000001", types.GroupServer)

	msg := ch.textMessage(ctx, fake, group, "@628111000001 please check")
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@99887766 please check" || !slices.Equal(ext.GetContextInfo().GetMentionedJID(), []string{"99887766@lid"}) {
		t.Fatalf("group reply = %+v, want an extended text marking 99887766@lid", msg)
	}
	if msg.GetConversation() != "" {
		t.Fatalf("group reply also carries conversation text: %+v", msg)
	}

	_ = ch.textMessage(ctx, fake, group, "@628111000002 hi again")
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want the cached list reused", fake.groupCalls)
	}

	dm := types.NewJID("628111000001", types.DefaultUserServer)
	if got := ch.textMessage(ctx, fake, dm, "@628111000001 hi"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "@628111000001 hi" {
		t.Fatalf("direct chat reply = %+v, want plain text", got)
	}
	if got := ch.textMessage(ctx, fake, group, "nobody marked here"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "nobody marked here" {
		t.Fatalf("unmarked group reply = %+v, want plain text", got)
	}
	if got := ch.textMessage(ctx, fake, group, "@628999999999 unknown"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "@628999999999 unknown" {
		t.Fatalf("unknown marker reply = %+v, want plain text", got)
	}
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want no lookup for a direct chat or an unmarked text", fake.groupCalls)
	}

	failing := &fakeLookup{loggedIn: true, groupErr: errors.New("group not readable")}
	ch2 := testLookupChannel()
	other := types.NewJID("120363000000000002", types.GroupServer)
	reply := ch2.textMessage(ctx, failing, other, "@628111000001 hello")
	if reply.GetExtendedTextMessage() != nil || reply.GetConversation() != "@628111000001 hello" {
		t.Fatalf("unreadable group reply = %+v, want plain text", reply)
	}
	_ = ch2.textMessage(ctx, failing, other, "@628111000001 hello")
	if failing.groupCalls != 1 {
		t.Fatalf("failed participant lookups = %d, want the failure cached", failing.groupCalls)
	}
}

// Only the exact lowercase, standalone token is a group-wide mention. Similar
// spellings and words merely containing it stay plain text.
func TestMentionAllMarkedTokenBoundaries(t *testing.T) {
	for _, text := range []string{
		"@all please check",
		"please check @all",
		"please check @all.",
		"(@all) urgent",
		"line one\n@all line two",
	} {
		if !mentionAllMarked(text) {
			t.Fatalf("mentionAllMarked(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"@All please check",
		"@everyone please check",
		"hello@all",
		"@alliance meeting",
		"mail me at budi@all.example",
		"no marker here",
	} {
		if mentionAllMarked(text) {
			t.Fatalf("mentionAllMarked(%q) = true, want false", text)
		}
	}
}

// A group text carrying only "@all" becomes the native group-wide mention
// without reading the participant list. Mixed with a person mention, both
// signals share one ContextInfo; in a direct chat the token stays plain text.
func TestTextMessageMentionAll(t *testing.T) {
	ctx := t.Context()
	ch := testLookupChannel()
	fake := &fakeLookup{loggedIn: true, groupInfo: mentionGroup(types.AddressingModeLID)}
	group := types.NewJID("120363000000000001", types.GroupServer)

	msg := ch.textMessage(ctx, fake, group, "@all please check")
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@all please check" || ext.GetContextInfo().GetNonJIDMentions() != 1 || len(ext.GetContextInfo().GetMentionedJID()) != 0 {
		t.Fatalf("@all group text = %+v, want extended text with NonJIDMentions=1 only", msg)
	}
	if fake.groupCalls != 0 {
		t.Fatalf("participant lookups = %d, want none for @all alone", fake.groupCalls)
	}

	msg = ch.textMessage(ctx, fake, group, "@all @628111000001 please check")
	ext = msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@all @99887766 please check" || ext.GetContextInfo().GetNonJIDMentions() != 1 ||
		!slices.Equal(ext.GetContextInfo().GetMentionedJID(), []string{"99887766@lid"}) {
		t.Fatalf("mixed mention text = %+v, want @all plus 99887766@lid", msg)
	}
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want one for the mixed mention", fake.groupCalls)
	}

	dm := types.NewJID("628111000001", types.DefaultUserServer)
	if got := ch.textMessage(ctx, fake, dm, "@all hi"); got.GetExtendedTextMessage() != nil || got.GetConversation() != "@all hi" {
		t.Fatalf("direct chat @all = %+v, want plain text", got)
	}
	for _, text := range []string{"@All hi", "@everyone hi", "hello@all", "@alliance hi"} {
		if got := ch.textMessage(ctx, fake, group, text); got.GetExtendedTextMessage() != nil || got.GetConversation() != text {
			t.Fatalf("non-token %q = %+v, want plain text", text, got)
		}
	}
	if fake.groupCalls != 1 {
		t.Fatalf("participant lookups = %d, want no lookup for a direct chat or non-token", fake.groupCalls)
	}
}

// A manual quote and its mentions share one ContextInfo: adding a mention
// must not replace StanzaID, Participant, or the quoted message.
func TestQuotedTextMessageMergesMentionsAndQuote(t *testing.T) {
	ctx := t.Context()
	ch := testLookupChannel()
	fake := &fakeLookup{loggedIn: true, groupInfo: mentionGroup(types.AddressingModeLID)}
	group := types.NewJID("120363000000000001", types.GroupServer)

	msg := ch.quotedTextMessage(ctx, fake, group, "@all @628111000001 please check", "M1", "628111000009@s.whatsapp.net", "quoted text")
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@all @99887766 please check" {
		t.Fatalf("quoted mention text = %+v, want rewritten mention text", msg)
	}
	info := ext.GetContextInfo()
	if info.GetStanzaID() != "M1" || info.GetParticipant() != "628111000009@s.whatsapp.net" || info.GetQuotedMessage().GetConversation() != "quoted text" {
		t.Fatalf("quoted metadata = %+v, want the original quote preserved", info)
	}
	if info.GetNonJIDMentions() != 1 || !slices.Equal(info.GetMentionedJID(), []string{"99887766@lid"}) {
		t.Fatalf("mention metadata = %+v, want @all and 99887766@lid", info)
	}
}

// A participant lookup failure keeps person markers plain, but it does not
// strip "@all": the group-wide signal needs no participant expansion.
func TestMentionAllSurvivesParticipantLookupFailure(t *testing.T) {
	ctx := t.Context()
	ch := testLookupChannel()
	failing := &fakeLookup{loggedIn: true, groupErr: errors.New("group not readable")}
	group := types.NewJID("120363000000000002", types.GroupServer)

	msg := ch.textMessage(ctx, failing, group, "@all @628111000001 please check")
	ext := msg.GetExtendedTextMessage()
	if ext == nil || ext.GetText() != "@all @628111000001 please check" || ext.GetContextInfo().GetNonJIDMentions() != 1 || len(ext.GetContextInfo().GetMentionedJID()) != 0 {
		t.Fatalf("unreadable group mixed mention = %+v, want @all only with the text unchanged", msg)
	}
}

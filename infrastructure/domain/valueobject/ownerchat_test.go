package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ownerChatSource builds the chat provenance a channel asserts: the owner
// flag, the verified actor (nil Actor means the channel verified no chat),
// and whether that actor sits in a group.
func ownerChatSource(owner bool, actor *ChannelActor) *ChatSource {
	c := NewChatSource("wa", "", owner, "", 0)
	c.Actor = actor
	return &c
}

// OwnerChat is the one rule for "the owner's own words": web input with no
// chat source, or a channel line the channel verified as the owner's
// private chat. Every other origin — and a channel group or contact — is
// not counted.
func TestOwnerChat(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin enum.TurnOriginKind
		chat   *ChatSource
		want   bool
	}{
		{"web without chat", enum.TurnOriginWeb, nil, true},
		{"web with chat", enum.TurnOriginWeb, &ChatSource{Channel: "wa"}, false},
		{"channel owner-private", enum.TurnOriginChannel,
			ownerChatSource(true, &ChannelActor{ChatID: "dm-owner"}), true},
		{"channel owner in group", enum.TurnOriginChannel,
			ownerChatSource(true, &ChannelActor{ChatID: "group-1", Group: true}), false},
		{"channel group contact", enum.TurnOriginChannel,
			ownerChatSource(false, &ChannelActor{ChatID: "group-1", Group: true}), false},
		{"channel private contact", enum.TurnOriginChannel,
			ownerChatSource(false, &ChannelActor{ChatID: "dm-contact"}), false},
		{"channel without chat", enum.TurnOriginChannel, nil, false},
		{"automation", enum.TurnOriginAutomation, nil, false},
		{"conversation", enum.TurnOriginConversation, nil, false},
		{"board", enum.TurnOriginBoard, nil, false},
		{"event", enum.TurnOriginEvent, nil, false},
		{"unknown origin", enum.TurnOriginKind(""), nil, false},
	} {
		if got := OwnerChat(tc.origin, tc.chat); got != tc.want {
			t.Errorf("%s: OwnerChat(%q) = %v, want %v", tc.name, tc.origin, got, tc.want)
		}
	}
}

// UserInput.OwnerChat applies the same rule to a submission: only an
// ordinary user line counts, and an input with no origin of its own
// carries the turn's origin.
func TestUserInputOwnerChat(t *testing.T) {
	ownerPrivate := ownerChatSource(true, &ChannelActor{ChatID: "dm-owner"})
	groupContact := ownerChatSource(false, &ChannelActor{ChatID: "group-1", Group: true})
	privateContact := ownerChatSource(false, &ChannelActor{ChatID: "dm-contact"})

	for _, tc := range []struct {
		name       string
		input      UserInput
		turnOrigin enum.TurnOriginKind
		want       bool
	}{
		{"web input", UserInput{Origin: enum.TurnOriginWeb}, enum.TurnOriginWeb, true},
		{"owner-private channel input", UserInput{Origin: enum.TurnOriginChannel, Chat: ownerPrivate}, enum.TurnOriginChannel, true},
		{"group contact channel input", UserInput{Origin: enum.TurnOriginChannel, Chat: groupContact}, enum.TurnOriginChannel, false},
		{"private contact channel input", UserInput{Origin: enum.TurnOriginChannel, Chat: privateContact}, enum.TurnOriginChannel, false},
		{"relay input", UserInput{Relay: &Relay{}}, enum.TurnOriginWeb, false},
		{"dispatch input", UserInput{Dispatch: &Dispatch{}}, enum.TurnOriginWeb, false},
		{"event input", UserInput{Event: &SystemEvent{}}, enum.TurnOriginWeb, false},
		{"system payload", UserInput{SystemPayload: true}, enum.TurnOriginWeb, false},
		{"no origin, web turn", UserInput{}, enum.TurnOriginWeb, true},
		{"no origin, unknown turn", UserInput{}, enum.TurnOriginKind(""), false},
		{"no origin, channel turn", UserInput{}, enum.TurnOriginChannel, false},
	} {
		if got := tc.input.OwnerChat(tc.turnOrigin); got != tc.want {
			t.Errorf("%s: OwnerChat(%q) = %v, want %v", tc.name, tc.turnOrigin, got, tc.want)
		}
	}
}

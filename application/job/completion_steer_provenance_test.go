package job

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// A steered line is an owner carrier for pending completions only when its
// provenance is the owner's: web input or a verified owner-private channel
// line. A channel contact's steer folds into the turn as conversation, but
// the completion it would spend belongs to the owner — the record must
// stay pending for an owner carrier instead of riding a guest's words.
func TestSteerCompletionCarryFollowsProvenance(t *testing.T) {
	for _, tc := range []struct {
		name        string
		chat        *valueobject.ChatSource
		wantCarried bool
	}{
		{
			name:        "web steer carries",
			chat:        nil,
			wantCarried: true,
		},
		{
			name: "owner-private channel steer carries",
			chat: func() *valueobject.ChatSource {
				c := valueobject.NewChatSource("wa", "", true, "", 0)
				c.Actor = &valueobject.ChannelActor{ChatID: "dm-owner"}
				return &c
			}(),
			wantCarried: true,
		},
		{
			name: "group contact steer does not carry",
			chat: func() *valueobject.ChatSource {
				c := valueobject.NewChatSource("wa", "contact", false, "", 0)
				c.Actor = &valueobject.ChannelActor{ChatID: "group-1", Group: true}
				return &c
			}(),
			wantCarried: false,
		},
		{
			name: "private contact steer does not carry",
			chat: func() *valueobject.ChatSource {
				c := valueobject.NewChatSource("wa", "contact", false, "", 0)
				c.Actor = &valueobject.ChannelActor{ChatID: "dm-contact"}
				return &c
			}(),
			wantCarried: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			completions := &arrivalCompletions{
				// Read 1 is the turn-start snapshot (empty); read 2 is the
				// first boundary's pending read — the arrival lands between
				// them, so only a folded owner steer may spend it.
				injectAt: 2,
				inject: []dservice.Completion{{
					Source: "sidekick", ID: "c_side", Occurrence: "turn:t_late",
					Status: "completed", Detail: "conversationId c_side, reportSeq 9",
				}},
			}
			d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
				SummaryTool: mustSummaryTool(t),
				Convs:       repoconversation.NewConversationRepository(t.TempDir()),
				Config:      config.ConversationConfig{MaxTurnStep: 4},
				Completions: completions,
			}
			conv := seedRoom(t, d.Convs, "steerprov", "hi")
			svc := &headRecordingSvc{}

			steers := NewSteeringInput()
			steers.bindGate(func(valueobject.UserInput) bool { return true })
			in := valueobject.UserInput{Text: "steer words", Origin: enum.TurnOriginChannel}
			if tc.chat != nil {
				in.Chat = tc.chat
			} else {
				in.Origin = enum.TurnOriginWeb
			}
			if _, err := steers.SubmitBefore(in, 0, nil); err != nil {
				t.Fatalf("steer refused: %v", err)
			}

			u, err := entity.NewMessage(enum.RoleUser, "work")
			if err != nil {
				t.Fatal(err)
			}
			conv.Append(u)
			if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), u); err != nil {
				t.Fatal(err)
			}
			if err := d.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, steers, valueobject.TurnOrigin{}); err != nil {
				t.Fatal(err)
			}

			var reminders int
			for _, call := range svc.calls {
				for _, m := range call.msgs {
					if strings.Contains(m, "c_side") {
						reminders++
					}
				}
			}
			if tc.wantCarried {
				if reminders != 1 {
					t.Fatalf("owner steer carried the completion %d times, want 1", reminders)
				}
				if len(completions.pending) != 0 {
					t.Fatalf("pending after owner steer = %+v, want acknowledged", completions.pending)
				}
				return
			}
			if reminders != 0 {
				t.Fatalf("contact steer carried the completion %d times — a non-owner steer spent a held record", reminders)
			}
			if len(completions.pending) != 1 {
				t.Fatalf("pending after contact steer = %+v, want the record kept for an owner carrier", completions.pending)
			}
			if len(completions.cleared) != 0 {
				t.Fatalf("cleared = %v, want nothing — no carrier took the records", completions.cleared)
			}
		})
	}
}

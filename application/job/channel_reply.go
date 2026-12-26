package job

import (
	"context"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// stampNoReply marks a closing reply nothing will deliver: a chat turn that
// answered with a reserved word, or an event turn that answered NO_REPLY. A
// quiet event keeps its own acknowledgement, and a web turn that says the word
// is an ordinary message.
func stampNoReply(ctx context.Context, origin valueobject.TurnOrigin, m *entity.Message) {
	closing := m.Closing()
	if answersChat(ctx) && valueobject.IsQuietReply(closing) ||
		origin.Kind == enum.TurnOriginEvent && valueobject.IsNoReply(closing) {
		m.SetNoReply(true)
	}
}

// captureChannelReply fills the channel fact's reply fields with this
// turn's own answer — the closing text of the last assistant line after
// the input — so the channel delivers the answer that ran, never a later
// room tail. The scan stops at the input and at any guard line, so a
// replacement round reads its own answer, never the withheld one. Send
// and Resume share it: whoever ran the turn decides where its reply goes
// through the fact, and this is the one place the reply is chosen and
// checked.
//
// The guard's reply checkpoint (ADR-0015 §4) judges the exact reply
// before the channel sends it — the exfiltration stop. A denial
// withholds the reply and leaves the feedback in the room as history;
// the model gets one replacement round through rerun, and what it
// writes is checked the same way. Past that the fact stays declined and
// the channel sends its fixed refusal. rerun runs one more turn prompted
// by the guard line and must not save — the helper saves after it, as
// the turn's own executor always has. A reply that is only a reserved
// word leaves nothing to judge, so it skips the checkpoint.
func (d Deps) captureChannelReply(ctx context.Context, convID string, conv *aggregate.Conversation, f *valueobject.ChannelTurnFact, rerun func(line entity.Message) error) error {
	const replyRevisions = 1 // ADR-0015 §4: one replacement after a withheld reply
	for attempt := 0; ; attempt++ {
		f.ReplyID, f.ReplyText, f.ReplyMedia = "", "", nil
		for _, m := range slices.Backward(conv.Messages()) {
			if m.Role() == enum.RoleUser {
				if m.UserType().OwnerSide() {
					break
				}
				if _, guarded := m.GuardFeedback(); guarded {
					break
				}
				continue
			}
			if m.Role() == enum.RoleAssistant && (strings.TrimSpace(m.Closing()) != "" || len(m.Media()) > 0) {
				f.ReplyID = m.ID()
				f.ReplyText = valueobject.SpokenReply(m.Closing())
				f.ReplyMedia = slices.Clone(m.Media())
				break
			}
		}
		if f.ReplyID == "" {
			return nil
		}
		f.Declined = false
		if f.Silent() {
			return nil
		}
		scope := guardScopeFrom(ctx)
		if scope == nil || !scope.on(enum.GuardReply) {
			return nil
		}
		subject := f.ReplyText
		if len(f.ReplyMedia) > 0 {
			var b strings.Builder
			b.WriteString(subject)
			b.WriteString("\n\nfiles:")
			for _, att := range f.ReplyMedia {
				b.WriteString("\n- " + att.Name() + " (" + att.MediaType() + ")")
			}
			subject = b.String()
		}
		fb := d.guardDecide(ctx, scope, scope.query(enum.GuardReply, subject, scope.sensitive()))
		if fb == nil {
			return nil
		}
		// Nothing withheld is ever delivered, whatever follows.
		f.Declined = true
		fb.MessageID = f.ReplyID
		line, err := d.appendGuardFeedback(ctx, convID, conv, *fb)
		if err != nil {
			return err
		}
		if attempt == replyRevisions {
			return nil // exhausted: the channel sends its fixed refusal
		}
		if err := rerun(line); err != nil {
			return err
		}
		if err := d.Convs.Save(ctx, conv); err != nil {
			return err
		}
	}
}

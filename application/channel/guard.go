package appchannel

import (
	"context"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// AskOwnerGuard brings one guard escalation to the owner's own private
// chat (ADR-0015 §4): a poll when the chat has native polls, else a text
// pointer to the web. It never writes to the contact's chat. With no
// owner chat linked it sends nothing — the web still shows the request.
func (a *App) AskOwnerGuard(ctx context.Context, convID string, req valueobject.ApprovalRequest) {
	chat, ok := a.ownerDMChat(ctx, convID)
	if !ok {
		if a.log != nil {
			a.log.Info("guard escalation has no owner chat to reach; the web still shows it", "conversation", convID, "request", req.ID())
		}
		return
	}
	g, _ := req.GuardEscalation()
	options := map[string]string{}
	var labels []string
	for _, o := range req.Options() {
		label := pollLabel(firstNonEmpty(o.Name, o.ID), options)
		options[label] = o.ID
		labels = append(labels, label)
	}
	what := "Guard: " + g.Contact + " — " + string(g.Checkpoint) + ": " + g.Reason
	question := "🛡️ " + what
	if head := strings.TrimSpace(req.Input()); head != "" {
		question += "\n" + head
	}
	w := &pollWaiter{convID: convID, chat: chat, approval: req.ID(), options: options, ownerOnly: true}
	if !a.poll(ctx, w, question, labels, 1) {
		a.reply(ctx, chat, "🛡️ Guard needs you: "+what+"\nAnswer on the web.")
	}
}

// GuardResolved forgets a guard escalation's polls: the owner answered
// (or the wait lapsed), on whichever surface.
func (a *App) GuardResolved(requestID string) {
	a.dropPolls(func(w *pollWaiter) bool { return w.approval == requestID })
}

// ownerDMChat finds the owner's private chat to escalate to: the room's
// own channel first (from its links), then every other registered
// channel. A channel's DM chat id is the sender's identity external id —
// WhatsApp forms the chat ref from the sender JID without its device
// part, Telegram from the numeric user id, and identities store exactly
// those forms — so each owner identity names its DM candidate, and the
// first candidate with an existing link wins.
func (a *App) ownerDMChat(ctx context.Context, convID string) (valueobject.ChatRef, bool) {
	if a.contacts == nil {
		return valueobject.ChatRef{}, false
	}
	owners, err := a.contacts.OwnerIdentities(ctx)
	if err != nil || len(owners) == 0 {
		return valueobject.ChatRef{}, false
	}
	var channels []string
	if links, err := a.links.ListByConversation(ctx, convID); err == nil {
		for _, l := range links {
			if ch := l.Chat().Channel(); !slices.Contains(channels, ch) {
				channels = append(channels, ch)
			}
		}
	}
	ordered := make([]valueobject.ContactIdentity, 0, len(owners))
	for _, ch := range channels {
		for _, id := range owners {
			if id.Channel == ch {
				ordered = append(ordered, id)
			}
		}
	}
	for _, id := range owners {
		if !slices.Contains(channels, id.Channel) {
			ordered = append(ordered, id)
		}
	}
	for _, id := range ordered {
		if _, ok := a.Channel(id.Channel); !ok {
			continue
		}
		chat, err := valueobject.NewChatRef(id.Channel, id.ExternalID, "")
		if err != nil {
			continue
		}
		if _, err := a.links.Find(ctx, chat); err == nil {
			return chat, true
		}
	}
	return valueobject.ChatRef{}, false
}

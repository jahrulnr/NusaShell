package appcontact

import (
	"context"
	"slices"
	"strings"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// PurgeReport is what forgetting one channel removed.
type PurgeReport struct {
	Contacts int `json:"contacts"`
	Groups   int `json:"groups"`
	Requests int `json:"requests"`
	Chats    int `json:"chats"`
	Messages int `json:"messages"`
}

// ForgetChannel forgets what one unlinked channel showed and the owner never
// configured (ADR-0015 §1): its contacts and groups still on their imported
// defaults, the senders it turned away, and its archived chats of the people
// and groups no kept record names. A record the owner configured stays, with
// its archive and its requests. Every step is idempotent, so a failure
// part-way is safe to repeat.
func (a *App) ForgetChannel(ctx context.Context, channel string) (PurgeReport, error) {
	var out PurgeReport
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return out, apperror.New(400, "a channel is required", nil)
	}
	contacts, err := a.contacts.List(ctx)
	if err != nil {
		return out, err
	}
	groups, err := a.access.Groups(ctx)
	if err != nil {
		return out, err
	}
	requests, err := a.access.Requests(ctx)
	if err != nil {
		return out, err
	}
	a.mu.Lock()
	archive := a.archive
	a.mu.Unlock()

	keepIDs := map[string]bool{}
	keepGroups := map[string]bool{}
	for _, c := range contacts {
		onChannel := []string{}
		for _, id := range c.Identities() {
			if id.Channel == channel {
				onChannel = append(onChannel, id.ExternalID)
			}
		}
		if len(onChannel) == 0 {
			continue
		}
		if c.Owner() || c.Configured() {
			for _, ext := range onChannel {
				keepIDs[ext] = true
			}
			continue
		}
		if err := a.contacts.Delete(ctx, c.ID()); err != nil {
			return out, err
		}
		out.Contacts++
	}
	for _, g := range groups {
		if g.Channel() != channel {
			continue
		}
		if g.Configured() {
			keepGroups[g.ChatID()] = true
			continue
		}
		if err := a.access.DeleteGroup(ctx, channel, g.ChatID()); err != nil {
			return out, err
		}
		out.Groups++
	}
	for _, r := range requests {
		if r.Channel != channel {
			continue
		}
		if keepIDs[r.ExternalID] || (r.Group && keepGroups[r.ChatID]) {
			continue
		}
		if err := a.access.DeleteRequest(ctx, channel, r.ExternalID, r.ChatID); err != nil {
			return out, err
		}
		out.Requests++
	}
	if archive == nil {
		a.log.Warn("could not forget a channel's archived chats: no chat archive is wired", "channel", channel)
		return out, nil
	}
	keepSet := map[string]bool{}
	for ext := range keepIDs {
		keepSet[ext] = true
	}
	for chatID := range keepGroups {
		keepSet[chatID] = true
	}
	keep := make([]string, 0, len(keepSet))
	for id := range keepSet {
		keep = append(keep, id)
	}
	slices.Sort(keep)
	chats, messages, err := archive.DropChats(ctx, channel, keep)
	if err != nil {
		return out, err
	}
	out.Chats, out.Messages = int(chats), int(messages)
	return out, nil
}

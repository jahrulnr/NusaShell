package appchannel

import (
	"context"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseChatIndex sets where the channels keep their accounts' messages, so
// the owner can search them.
func (a *App) UseChatIndex(index drepo.ChatIndex) {
	a.mu.Lock()
	a.index = index
	a.mu.Unlock()
}

// Search pages through kept messages, newest first. An empty channel
// searches every channel's messages.
func (a *App) Search(ctx context.Context, f drepo.ChatSearch) (drepo.ChatSearchPage, error) {
	a.mu.Lock()
	index := a.index
	_, known := a.channels[f.Channel]
	a.mu.Unlock()
	if index == nil || (f.Channel != "" && !known) {
		return drepo.ChatSearchPage{}, apperror.NewNotFoundError("messages of channel "+f.Channel, nil)
	}
	return index.Search(ctx, f)
}

// ChatSummaries lists the chats the index has for a channel, newest
// activity first. An empty channel lists every channel's chats.
func (a *App) ChatSummaries(ctx context.Context, channel string, limit int) ([]drepo.ChatSummary, error) {
	a.mu.Lock()
	index := a.index
	_, known := a.channels[channel]
	a.mu.Unlock()
	if index == nil || (channel != "" && !known) {
		return nil, apperror.NewNotFoundError("chats of channel "+channel, nil)
	}
	return index.Chats(ctx, channel, limit)
}

// ChatCoverage reports what each channel's archive holds: how many
// messages, and the oldest and newest of them. An empty channel reports
// every channel.
func (a *App) ChatCoverage(ctx context.Context, channel string) ([]drepo.ChatStats, error) {
	a.mu.Lock()
	index := a.index
	_, known := a.channels[channel]
	a.mu.Unlock()
	if index == nil || (channel != "" && !known) {
		return nil, apperror.NewNotFoundError("chats of channel "+channel, nil)
	}
	return index.Coverage(ctx, channel)
}

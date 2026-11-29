package main

import (
	"context"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// bossSender lets NusaBoss write its reports through the channel app: a chat
// is reachable only while its channel runs.
type bossSender struct{ chats *appchannel.App }

func (s bossSender) Available(channel string) bool {
	ch, ok := s.chats.Channel(channel)
	if !ok {
		return false
	}
	st := ch.Status()
	return st.Enabled && st.Connected
}

func (s bossSender) Send(ctx context.Context, chat valueobject.ChatRef, text string) error {
	return s.chats.Send(ctx, chat, text)
}

package main

import (
	"context"
	"log/slog"

	appautomation "github.com/jahrulnr/nusashell/application/automation"
	appboss "github.com/jahrulnr/nusashell/application/boss"
	appchannel "github.com/jahrulnr/nusashell/application/channel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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

// runAlerts hands how an automation run ended to every listener: the desktop
// notification and NusaBoss.
type runAlerts []appautomation.Alerts

func (r runAlerts) AutomationRan(name string, status enum.RunStatus, note string) {
	for _, a := range r {
		a.AutomationRan(name, status, note)
	}
}

// turnEnds is where finished turns are heard: the hub.
type turnEnds interface {
	OnFinished(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact))
	OnFinishedInOrder(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact))
}

// startBoss brings NusaBoss up beside the hub: its room, its hearing of
// finished turns, and its loop. It hears turns in order — its failure streaks
// count turns in a row, and a success heard before the failures sealed ahead
// of it would be undone. It says whether NusaBoss runs. Its own function so
// the composition test drives the hookup serve makes.
func startBoss(ctx context.Context, ends turnEnds, boss *appboss.App) bool {
	if _, err := boss.Ensure(ctx); err != nil {
		slog.Error("NusaBoss is unavailable", "err", err)
		return false
	}
	ends.OnFinishedInOrder(boss.TurnFinished)
	boss.Start(ctx)
	return true
}

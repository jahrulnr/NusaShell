package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appboss "github.com/jahrulnr/nusashell/application/boss"
	appchannel "github.com/jahrulnr/nusashell/application/channel"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
)

type bossSenderTestChannel struct {
	name      string
	enabled   bool
	connected bool
}

func (c *bossSenderTestChannel) Name() string { return c.name }
func (c *bossSenderTestChannel) Start(context.Context, dservice.InboundHandler) error {
	return nil
}
func (c *bossSenderTestChannel) Stop() error { return nil }
func (c *bossSenderTestChannel) Status() dservice.ChannelStatus {
	return dservice.ChannelStatus{Name: c.name, Enabled: c.enabled, Connected: c.connected}
}
func (c *bossSenderTestChannel) Send(context.Context, valueobject.ChatRef, string) ([]string, error) {
	return nil, nil
}
func (c *bossSenderTestChannel) Typing(context.Context, valueobject.ChatRef) func() {
	return func() {}
}
func (c *bossSenderTestChannel) Connect(context.Context) error                     { return nil }
func (c *bossSenderTestChannel) Disconnect() error                                 { return nil }
func (c *bossSenderTestChannel) Logout(context.Context) error                      { return nil }
func (c *bossSenderTestChannel) QR(context.Context) ([]byte, error)                { return nil, nil }
func (c *bossSenderTestChannel) Settings(context.Context) (json.RawMessage, error) { return nil, nil }
func (c *bossSenderTestChannel) UpdateSettings(context.Context, json.RawMessage) error {
	return nil
}

func TestBossSenderAvailableRequiresAConnectedChannel(t *testing.T) {
	chats := appchannel.New(nil, nil, nil, nil, nil, nil, nil, nil)
	ch := &bossSenderTestChannel{name: "whatsapp"}
	chats.Register(ch)
	sender := bossSender{chats: chats}
	if sender.Available("whatsapp") {
		t.Fatal("a registered but disconnected channel is not available for delivery")
	}
	ch.connected = true
	if sender.Available("whatsapp") {
		t.Fatal("a connected but disabled channel is not available for delivery")
	}
	ch.enabled = true
	if !sender.Available("whatsapp") {
		t.Fatal("an enabled connected channel must be available for delivery")
	}
	if sender.Available("missing") {
		t.Fatal("an unregistered channel must stay unavailable")
	}
}

// hearing is the hub, counting how each listener asks to hear turns end.
type hearing struct {
	*wsconversation.Hub
	ordered, unordered int
}

func (h *hearing) OnFinished(fn func(string, string, valueobject.TurnOrigin, bool, error, valueobject.TurnFact)) {
	h.unordered++
	h.Hub.OnFinished(fn)
}

func (h *hearing) OnFinishedInOrder(fn func(string, string, valueobject.TurnOrigin, bool, error, valueobject.TurnFact)) {
	h.ordered++
	h.Hub.OnFinishedInOrder(fn)
}

// serve brings NusaBoss up through startBoss, and startBoss has it hear
// finished turns in order on the real hub: three failures in a room on a
// provider open the runtime incident, through the composed stores.
func TestStartBossHearsFinishedTurnsInOrder(t *testing.T) {
	raw, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	// This half of the wiring is deliberately textual: serve itself is not
	// executable here. The behavioral half is the ordered/unordered count
	// below; a more honest seam requires a boot/integration test.
	if !strings.Contains(string(raw), "if startBoss(ctx, hub, boss) {") {
		t.Fatal("serve.go does not bring NusaBoss up through startBoss")
	}

	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	eng, err := compose(cfg, nil, filepath.Join(t.TempDir(), "config.json"), t.TempDir(), testCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.conversations.Shutdown(context.Background()); eng.logger.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := &hearing{Hub: wsconversation.NewHub(ctx, nil)}
	t.Cleanup(hub.Shutdown)
	workspace := t.TempDir()
	boss := appboss.New(appboss.Deps{
		Rooms: eng.convs, Inbox: eng.conversations, Runner: hub.Hub,
		State: repoboss.New(filepath.Join(t.TempDir(), "state.json")),
		Settings: func() (config.BossConfig, error) {
			return config.BossConfig{Workspace: workspace, Heartbeat: "off", HeartbeatInterval: config.Duration(30 * time.Minute)}, nil
		},
		Route: func() appboss.Route { return appboss.Route{} },
	})
	t.Cleanup(func() { boss.Close(context.Background()) })
	if !startBoss(ctx, hub, boss) {
		t.Fatal("NusaBoss did not start")
	}
	if hub.ordered != 1 || hub.unordered != 0 {
		t.Fatalf("NusaBoss registered %d ordered and %d unordered listeners; want one, in order", hub.ordered, hub.unordered)
	}
	room, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	room.SetProviderID("p")
	room.SetModelID("m")
	if err := eng.convs.Save(ctx, room); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_, seal, turnID := hub.Open(room.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
		if !hub.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, ProviderID: "p", ModelID: "m"}) {
			t.Fatal("the hub refused the turn's fact")
		}
		seal(true, apperror.New(401, "invalid api key", nil))
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		found := false
		for _, in := range boss.Status().Incidents {
			found = found || in.Key == "runtime.failing.provider.p"
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("incidents = %+v; want the runtime incident three failures open", boss.Status().Incidents)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

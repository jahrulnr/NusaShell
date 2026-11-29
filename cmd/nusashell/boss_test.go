package main

import (
	"context"
	"encoding/json"
	"testing"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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

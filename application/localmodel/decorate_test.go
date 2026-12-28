package localmodel

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// pingInner is a TextModelService that may or may not carry the
// CachePinger capability.
type pingInner struct {
	pinger bool
	ans    bool
}

func (s pingInner) Send(context.Context, *aggregate.Conversation, *aggregate.Provider, string, string, entity.Model, event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	return tr, nil
}

func (s pingInner) CanPingCache(*aggregate.Provider, entity.Model) bool { return s.ans }

// plainInner is a TextModelService without the CachePinger capability.
type plainInner struct{}

func (plainInner) Send(context.Context, *aggregate.Conversation, *aggregate.Provider, string, string, entity.Model, event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	return tr, nil
}

// The decorator forwards the inner adapter's CachePinger answer; an inner
// adapter without the capability is never pinged.
func TestTextModelCanPingCache(t *testing.T) {
	prov, err := aggregate.NewProvider("test", "t", "https://api.example.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	model, err := entity.NewModel("m")
	if err != nil {
		t.Fatal(err)
	}
	pinger, ok := TextModel(pingInner{pinger: true, ans: true}, nil).(dservice.CachePinger)
	if !ok {
		t.Fatal("decorated pinger adapter lost the CachePinger capability")
	}
	if !pinger.CanPingCache(&prov, model) {
		t.Fatal("CanPingCache = false, want the inner adapter's true")
	}
	refuser, ok := TextModel(pingInner{pinger: true, ans: false}, nil).(dservice.CachePinger)
	if !ok {
		t.Fatal("decorated pinger adapter lost the CachePinger capability")
	}
	if refuser.CanPingCache(&prov, model) {
		t.Fatal("CanPingCache = true, want the inner adapter's false")
	}
	plain, ok := TextModel(plainInner{}, nil).(dservice.CachePinger)
	if !ok {
		t.Fatal("decorator must always answer CanPingCache")
	}
	if plain.CanPingCache(&prov, model) {
		t.Fatal("CanPingCache = true for an inner adapter without the capability")
	}
}

package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestDebugSidekickSend(t *testing.T) {
	svc := &streamFailSvc{text: "partial", err: nil}
	d := hydrationDeps(t, svc)
	surface := &factSurface{turnID: "t1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "do the work",
		ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{
			SidekickOf: "c_lead",
			Workspace:  t.TempDir(),
			Handoff:    func() *valueobject.Handoff { h := valueobject.NewHandoff(enum.HandoffFirst, "c_lead", "lead", "t"); return &h }(),
			Origin:     valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		}}
	j.Result = make(chan error, 1)
	j.Bind("c_side", nil)
	err := j.Execute(t.Context())
	t.Logf("execute err = %v", err)
	if err == nil {
		err = <-j.Result
		t.Logf("result err = %v", err)
	}
	conv, lerr := d.Convs.Load(t.Context(), "c_side")
	if lerr != nil {
		t.Logf("load err = %v", lerr)
	} else {
		t.Logf("sidekickOf=%q msgs=%d", conv.SidekickOf(), len(conv.Messages()))
		for i, m := range conv.Messages() {
			t.Logf("  msg %d role=%s handoff=%v usertype=%q content=%.40q", i, m.Role(), m.Handoff().Set(), m.UserType(), m.Content())
		}
	}
	for i, f := range surface.published {
		t.Logf("fact %d: sidekickTurn=%q reportSeq=%v reportID=%q res=%q runtime=%q agent=%q prov=%q model=%q", i, f.SidekickTurnID, f.SidekickReportSeq, f.SidekickReportID, f.Resolution, f.Runtime, f.AgentID, f.ProviderID, f.ModelID)
	}
}

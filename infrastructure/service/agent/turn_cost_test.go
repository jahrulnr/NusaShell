package agent

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// costTurn runs one prompt to its end on a sink bound to the session's cost
// watermark and answers the CostUSD its finished event carried. observed are
// the USD cumulatives the agent reported while the turn ran — what
// OnNotification feeds the watermark.
func costTurn(t *testing.T, cost *agentCost, observed ...float64) *float64 {
	t.Helper()
	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) }, nil)
	sink.cost = cost
	for _, amount := range observed {
		cost.observe(amount)
	}
	sink.update(usageUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`))
	if _, err := sink.finish(acp.PromptResult{StopReason: "end_turn"}, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventFinished {
			return ev.CostUSD()
		}
	}
	t.Fatal("finish emitted no finished event")
	return nil
}

func wantCost(t *testing.T, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("cost = nil, want %v", want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("cost = %v, want %v", *got, want)
	}
}

func wantNoCost(t *testing.T, got *float64) {
	t.Helper()
	if got != nil {
		t.Fatalf("cost = %v, want nil", *got)
	}
}

// The watermark's rules across turn boundaries: each close claims the growth
// of the cumulative since the last one. baseline is whether the session
// opened fresh (charged at 0) or resumed (no baseline until its first
// reporting turn closes).
func TestAgentCostWatermark(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name     string
		baseline bool
		turns    [][]float64 // USD cumulatives observed before each close; empty = none
		want     []*float64
	}{
		{
			name:     "cumulative reports charge their deltas",
			baseline: true,
			turns:    [][]float64{{0.00250916}, {0.00487282}},
			want:     []*float64{f(0.00250916), f(0.00236366)},
		},
		{
			name:     "a falling cumulative is a reset and rechains whole",
			baseline: true,
			turns:    [][]float64{{0.010}, {0.004}, {0.006}},
			want:     []*float64{f(0.010), f(0.004), f(0.002)},
		},
		{
			name:     "a turn with no new report charges zero",
			baseline: true,
			turns:    [][]float64{{0.010}, {}},
			want:     []*float64{f(0.010), f(0)},
		},
		{
			name:     "a session that never reported has no cost",
			baseline: true,
			turns:    [][]float64{{}, {}},
			want:     []*float64{nil, nil},
		},
		{
			name:     "a resumed session baselines on its first report",
			baseline: false,
			turns:    [][]float64{{0.5}, {0.7}},
			want:     []*float64{nil, f(0.2)},
		},
		{
			name:     "a resumed session with no report yet still baselines later",
			baseline: false,
			turns:    [][]float64{{}, {0.5}, {0.7}},
			want:     []*float64{nil, nil, f(0.2)},
		},
		{
			name:     "spend reported between turns lands on the next close",
			baseline: true,
			turns:    [][]float64{{0.010}, {0.013, 0.015}},
			want:     []*float64{f(0.010), f(0.005)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cost := &agentCost{baseline: tc.baseline}
			for i, observed := range tc.turns {
				got := costTurn(t, cost, observed...)
				want := tc.want[i]
				if want == nil {
					wantNoCost(t, got)
				} else {
					wantCost(t, got, *want)
				}
			}
		})
	}
}

// Only a USD cost moves the watermark: another currency, a missing cost, and
// an unusable amount all leave it where it was.
func TestSessionObserveCostOnlyCountsUSD(t *testing.T) {
	s := &session{cost: agentCost{baseline: true}}
	s.observeCost(&acp.Cost{Amount: 0.5, Currency: "EUR"})
	s.observeCost(nil)
	s.observeCost(&acp.Cost{Amount: -1, Currency: "USD"})
	s.observeCost(&acp.Cost{Amount: 0.25, Currency: "usd"})

	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) }, nil)
	sink.cost = &s.cost
	sink.update(usageUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`))
	if _, err := sink.finish(acp.PromptResult{StopReason: "end_turn"}, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventFinished {
			wantCost(t, ev.CostUSD(), 0.25)
			return
		}
	}
	t.Fatal("finish emitted no finished event")
}

// A usage_update that carries no cost changes nothing: the turn's cost still
// follows the watermark's rules.
func TestUsageUpdateWithoutCostLeavesTheWatermark(t *testing.T) {
	s := &session{cost: agentCost{baseline: true}}
	s.observeCost(&acp.Cost{Amount: 0.4, Currency: "USD"})

	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) }, nil)
	sink.cost = &s.cost
	sink.update(usageUpdate(t, `{"sessionUpdate":"usage_update","used":10,"size":100}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`))
	if _, err := sink.finish(acp.PromptResult{StopReason: "end_turn"}, nil, false); err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventFinished {
			wantCost(t, ev.CostUSD(), 0.4)
			return
		}
	}
	t.Fatal("finish emitted no finished event")
}

// The notification path is the observation point: a usage_update's cost lands
// on the session's watermark whether a turn is running or not, so spend
// reported between turns is claimed by the next turn that closes.
func TestUsageUpdateCostFeedsTheSessionWatermark(t *testing.T) {
	s := &session{convID: "c1", acpID: "s1", cost: agentCost{baseline: true}}
	p := &proc{sessions: map[string]*session{"s1": s}}
	h := &handler{runtime: New(Options{}), proc: p}
	send := func(body string) {
		h.OnNotification("session/update", "s1", json.RawMessage(body), 1)
	}
	close := func() *float64 {
		return costTurn(t, &s.cost)
	}

	send(`{"sessionUpdate":"usage_update","used":10,"size":100,"cost":{"amount":0.4,"currency":"USD"}}`)
	wantCost(t, close(), 0.4)

	// No turn is running: the next reports still move the watermark, and a
	// non-USD or costless report moves nothing.
	send(`{"sessionUpdate":"usage_update","used":20,"size":100,"cost":{"amount":0.55,"currency":"USD"}}`)
	send(`{"sessionUpdate":"usage_update","used":30,"size":100,"cost":{"amount":0.9,"currency":"EUR"}}`)
	send(`{"sessionUpdate":"usage_update","used":40,"size":100}`)
	wantCost(t, close(), 0.15)
}

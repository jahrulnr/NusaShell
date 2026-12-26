package wsconversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

func TestHeldHeadShowsRelayAndAutomationProvenance(t *testing.T) {
	relay, err := entity.NewAcceptedInput("in_relay", "c_q", "gen1", "app", "", "from thread", `{"kind":"send","relay":{"id":"c_pa","label":"hawk","title":"Lead"}}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	auto, err := entity.NewAcceptedInput("in_auto", "c_q", "gen1", "app", "", "run", `{"kind":"send","dispatch":{"source":"automation","id":"au_1","name":"nightly"}}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	owner, err := entity.NewAcceptedInput("in_owner", "c_q", "gen1", "app", "", "hello", `{"kind":"send"}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := heldInputFrame(relay); got.UserType != "relay" || got.Relay == nil || got.Relay.ID != "c_pa" {
		t.Fatalf("relay held = %+v", got)
	}
	if got := heldInputFrame(auto); got.UserType != "dispatch" || got.Dispatch == nil || got.Dispatch.ID != "au_1" {
		t.Fatalf("automation held = %+v", got)
	}
	if got := heldInputFrame(owner); got.UserType != "" || got.Relay != nil || got.Dispatch != nil {
		t.Fatalf("owner held = %+v", got)
	}
}

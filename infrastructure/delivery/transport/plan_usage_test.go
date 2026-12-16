package transport

import (
	"encoding/json"
	"testing"
	"time"

	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The billing-key money reading rides the same payload as the windows:
// balance carries amount/currency/asOf/tone, spend carries the two decimal
// strings and the currency — and a subject without them omits both keys.
func TestMarshalPlanUsageBalanceAndSpend(t *testing.T) {
	asOf := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	balance, err := valueobject.NewBalance("4.21", "USD", asOf)
	if err != nil {
		t.Fatal(err)
	}
	balance.Tone = valueobject.BalanceToneWarn
	spend, err := valueobject.NewSpend("0.30", "12.00", "USD")
	if err != nil {
		t.Fatal(err)
	}
	reading := appplanusage.Reading{
		Kind:   appplanusage.KindProvider,
		ID:     "openrouter",
		Name:   "OpenRouter",
		Usage:  valueobject.PlanUsage{Provider: "openrouter", Balance: balance, Spend: spend},
		ReadAt: asOf,
	}
	raw, err := json.Marshal(MarshalPlanUsage(reading))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	bal, ok := doc["balance"].(map[string]any)
	if !ok {
		t.Fatalf("balance missing from payload: %s", raw)
	}
	if bal["amount"] != "4.21" || bal["currency"] != "USD" || bal["tone"] != "warn" {
		t.Fatalf("balance payload = %v", bal)
	}
	if bal["asOf"] != asOf.Format(time.RFC3339) {
		t.Fatalf("balance asOf = %v, want %s", bal["asOf"], asOf.Format(time.RFC3339))
	}
	sp, ok := doc["spend"].(map[string]any)
	if !ok {
		t.Fatalf("spend missing from payload: %s", raw)
	}
	if sp["today"] != "0.30" || sp["month"] != "12.00" || sp["currency"] != "USD" {
		t.Fatalf("spend payload = %v", sp)
	}

	// A subscription reading carries neither key.
	windowOnly := appplanusage.Reading{
		Kind:   appplanusage.KindAgent,
		ID:     "claude",
		Name:   "Claude",
		Usage:  valueobject.PlanUsage{Provider: "claude", Primary: &valueobject.UsageWindow{UsedPercent: 16}},
		ReadAt: asOf,
	}
	raw, err = json.Marshal(MarshalPlanUsage(windowOnly))
	if err != nil {
		t.Fatal(err)
	}
	doc = map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"balance", "spend"} {
		if _, present := doc[key]; present {
			t.Fatalf("%s must be omitted when nil: %s", key, raw)
		}
	}
}

package transport

import (
	"math"
	"time"

	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// PlanUsageWindowPayload is one usage window/bucket on the plan.usage wire.
// WindowMinutes and ResetsAt are null when the provider did not say.
type PlanUsageWindowPayload struct {
	Label         string     `json:"label"`
	UsedPercent   float64    `json:"usedPercent"`
	WindowMinutes *int       `json:"windowMinutes"`
	ResetsAt      *time.Time `json:"resetsAt"`
}

// PlanUsageBalancePayload is the money-left reading of a billing-based key.
// Amount, Today-style decimals, and Currency are the provider's canonical
// decimal strings; Tone is the owner's threshold verdict ("neutral",
// "warn", "bad").
type PlanUsageBalancePayload struct {
	Amount   string    `json:"amount"`
	Currency string    `json:"currency"`
	AsOf     time.Time `json:"asOf"`
	Tone     string    `json:"tone"`
}

// PlanUsageSpendPayload is money spent today and this month, in the
// balance's currency.
type PlanUsageSpendPayload struct {
	Today    string `json:"today"`
	Month    string `json:"month"`
	Currency string `json:"currency"`
}

// PlanUsagePayload is the JSON shape shared by GET /api/usage,
// POST /api/usage/{kind}/{id}/refresh, and the plan.usage socket frame.
type PlanUsagePayload struct {
	Kind      string                   `json:"kind"`
	ID        string                   `json:"id"`
	Name      string                   `json:"name"`
	Provider  string                   `json:"provider"`
	Plan      string                   `json:"plan"`
	Primary   *PlanUsageWindowPayload  `json:"primary"`
	Secondary *PlanUsageWindowPayload  `json:"secondary"`
	Others    []PlanUsageWindowPayload `json:"others"`
	// Balance and Spend are the billing-key money reading — both omitted
	// when the subject has none (every subscription reading).
	Balance *PlanUsageBalancePayload `json:"balance,omitempty"`
	Spend   *PlanUsageSpendPayload   `json:"spend,omitempty"`
	ReadAt  *time.Time               `json:"readAt"`
	Error   string                   `json:"error"`
	Stale   bool                     `json:"stale"`
}

// MarshalPlanUsage projects one cached application reading onto the wire.
func MarshalPlanUsage(reading appplanusage.Reading) PlanUsagePayload {
	out := PlanUsagePayload{
		Kind:      string(reading.Kind),
		ID:        reading.ID,
		Name:      reading.Name,
		Provider:  reading.Usage.Provider,
		Plan:      reading.Usage.Plan,
		Primary:   marshalPlanWindow(reading.Usage.Primary),
		Secondary: marshalPlanWindow(reading.Usage.Secondary),
		Others:    make([]PlanUsageWindowPayload, 0, len(reading.Usage.Others)),
		Error:     reading.Error,
	}
	for _, window := range reading.Usage.Others {
		w := window
		if marshaled := marshalPlanWindow(&w); marshaled != nil {
			out.Others = append(out.Others, *marshaled)
		}
	}
	if b := reading.Usage.Balance; b != nil {
		out.Balance = &PlanUsageBalancePayload{
			Amount:   b.Amount,
			Currency: b.Currency,
			AsOf:     b.AsOf,
			Tone:     string(b.Tone),
		}
	}
	if s := reading.Usage.Spend; s != nil {
		out.Spend = &PlanUsageSpendPayload{
			Today:    s.Today,
			Month:    s.Month,
			Currency: s.Currency,
		}
	}
	if !reading.ReadAt.IsZero() {
		at := reading.ReadAt
		out.ReadAt = &at
	}
	out.Stale = reading.Error != "" && out.ReadAt != nil
	return out
}

func marshalPlanWindow(window *valueobject.UsageWindow) *PlanUsageWindowPayload {
	if window == nil {
		return nil
	}
	out := &PlanUsageWindowPayload{Label: window.Label, UsedPercent: window.UsedPercent}
	if window.Window != 0 {
		minutes := int(math.Round(window.Window.Minutes()))
		out.WindowMinutes = &minutes
	}
	if !window.ResetsAt.IsZero() {
		at := window.ResetsAt
		out.ResetsAt = &at
	}
	return out
}

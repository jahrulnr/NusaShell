package valueobject

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

// PlanUsage is how much of an agent's subscription allowance is spent, as the
// provider reports it. Primary is the short or headline window (a 5-hour
// session, or Cursor's Auto bucket); Secondary is the long one (a week or a
// billing cycle, or Cursor's API bucket). Either may be nil. Others are
// windows beyond those two rings, shown only in the detail text. Balance and
// Spend carry the money reading of a billing-based API key, which has no
// window; both stay nil for subscription readers.
type PlanUsage struct {
	Provider  string // "claude", "codex", "cursor", "opencode" — which reader produced it
	Plan      string // provider's plan label ("pro", "free", "Pro"); may be empty
	Primary   *UsageWindow
	Secondary *UsageWindow
	Others    []UsageWindow
	Balance   *Balance
	Spend     *Spend
}

type UsageWindow struct {
	Label       string        // set only when the window is a bucket, not a time span ("Auto", "API")
	UsedPercent float64       // clamped 0..100
	Window      time.Duration // 0 when unknown
	ResetsAt    time.Time     // zero when unknown
}

// Balance is money left on a billing-based key. Amount is a canonical decimal
// string such as "4.21" or "-0.50"; it is never a float. Tone is the owner's
// threshold verdict on the amount — set by the application at return time,
// never by the reader, and zero-valued in a cached reading.
type Balance struct {
	Amount   string
	Currency string // required when Amount is set: "USD", "CNY"
	AsOf     time.Time
	Tone     BalanceTone
}

// BalanceTone is the threshold verdict a balance reading carries.
type BalanceTone string

const (
	BalanceToneNeutral BalanceTone = "neutral"
	BalanceToneWarn    BalanceTone = "warn"
	BalanceToneBad     BalanceTone = "bad"
)

// BalanceThresholds are the owner's warn and bad levels in the balance's
// currency, as decimal strings. Both empty means none set.
type BalanceThresholds struct {
	Warn string
	Bad  string
}

// NewBalanceThresholds validates the owner's warn/bad pair: both empty is
// unset, otherwise each must be a positive decimal and bad must not exceed
// warn. Comparisons use math/big.Rat — money text is never a float.
func NewBalanceThresholds(warn, bad string) (BalanceThresholds, error) {
	if (warn == "") != (bad == "") {
		return BalanceThresholds{}, errors.New("set both warn and bad, or neither")
	}
	if warn == "" {
		return BalanceThresholds{}, nil
	}
	for _, amount := range []string{warn, bad} {
		rat, ok := new(big.Rat).SetString(amount)
		if !decimalAmount.MatchString(amount) || !ok || rat.Sign() <= 0 {
			return BalanceThresholds{}, errors.New("amounts must be positive decimals such as 5 or 1.50")
		}
	}
	w, _ := new(big.Rat).SetString(warn)
	b, _ := new(big.Rat).SetString(bad)
	if b.Cmp(w) > 0 {
		return BalanceThresholds{}, errors.New("bad must be less than or equal to warn")
	}
	return BalanceThresholds{Warn: warn, Bad: bad}, nil
}

// Unset reports whether no thresholds are configured.
func (t BalanceThresholds) Unset() bool { return t.Warn == "" && t.Bad == "" }

// ToneFor is the threshold verdict on this balance: bad at or under the bad
// level, warn at or under the warn level, neutral otherwise — and neutral
// when no thresholds are set. Amounts compare as decimals, never floats.
func (b Balance) ToneFor(t BalanceThresholds) BalanceTone {
	if t.Unset() {
		return BalanceToneNeutral
	}
	amount, ok := new(big.Rat).SetString(b.Amount)
	if !ok {
		return BalanceToneNeutral
	}
	bad, ok := new(big.Rat).SetString(t.Bad)
	if !ok {
		return BalanceToneNeutral
	}
	if amount.Cmp(bad) <= 0 {
		return BalanceToneBad
	}
	warn, ok := new(big.Rat).SetString(t.Warn)
	if !ok {
		return BalanceToneNeutral
	}
	if amount.Cmp(warn) <= 0 {
		return BalanceToneWarn
	}
	return BalanceToneNeutral
}

// Spend is money spent today and this month, decimal strings in the balance currency.
type Spend struct {
	Today    string
	Month    string
	Currency string
}

var decimalAmount = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// NewBalance builds a Balance from provider-reported decimal text. An empty
// amount with an empty currency is no balance and returns nil; an amount
// requires the canonical decimal form and a currency.
func NewBalance(amount, currency string, asOf time.Time) (*Balance, error) {
	if amount == "" {
		if currency != "" {
			return nil, fmt.Errorf("plan usage: balance currency %q without an amount", currency)
		}
		return nil, nil
	}
	if !decimalAmount.MatchString(amount) {
		return nil, fmt.Errorf("plan usage: balance amount %q is not a decimal", amount)
	}
	if currency == "" {
		return nil, errors.New("plan usage: balance amount requires a currency")
	}
	return &Balance{Amount: amount, Currency: currency, AsOf: asOf}, nil
}

// NewSpend builds a Spend from provider-reported decimal text; both amounts
// must be decimals and the currency is required.
func NewSpend(today, month, currency string) (*Spend, error) {
	for _, amount := range []string{today, month} {
		if !decimalAmount.MatchString(amount) {
			return nil, fmt.Errorf("plan usage: spend amount %q is not a decimal", amount)
		}
	}
	if currency == "" {
		return nil, errors.New("plan usage: spend requires a currency")
	}
	return &Spend{Today: today, Month: month, Currency: currency}, nil
}

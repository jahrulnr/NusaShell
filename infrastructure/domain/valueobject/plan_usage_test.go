package valueobject

import (
	"testing"
	"time"
)

func TestNewBalanceAcceptsCanonicalDecimals(t *testing.T) {
	for _, amount := range []string{"4.21", "-0.50", "0", "17.50", "1000"} {
		b, err := NewBalance(amount, "USD", time.Now())
		if err != nil {
			t.Fatalf("NewBalance(%q) err = %v", amount, err)
		}
		if b == nil || b.Amount != amount || b.Currency != "USD" || b.AsOf.IsZero() {
			t.Fatalf("NewBalance(%q) = %+v", amount, b)
		}
	}
}

func TestNewBalanceEmptyIsNoBalance(t *testing.T) {
	b, err := NewBalance("", "", time.Now())
	if err != nil || b != nil {
		t.Fatalf("NewBalance empty = %v, %v; want nil, nil", b, err)
	}
}

func TestNewBalanceRejectsBadAmounts(t *testing.T) {
	for _, tc := range []struct{ amount, currency string }{
		{"4.21", ""},   // amount without a currency
		{"1e3", "USD"}, // exponent is not a canonical decimal
		{"NaN", "USD"},
		{"", "USD"}, // currency without an amount
		{"abc", "USD"},
		{"4.21.5", "USD"},
	} {
		if b, err := NewBalance(tc.amount, tc.currency, time.Now()); err == nil || b != nil {
			t.Fatalf("NewBalance(%q, %q) = %v, %v; want an error", tc.amount, tc.currency, b, err)
		}
	}
}

func TestNewSpendValidatesDecimalsAndCurrency(t *testing.T) {
	s, err := NewSpend("0.30", "12.00", "USD")
	if err != nil {
		t.Fatal(err)
	}
	if s.Today != "0.30" || s.Month != "12.00" || s.Currency != "USD" {
		t.Fatalf("spend = %+v", s)
	}
	for _, tc := range []struct{ today, month, currency string }{
		{"", "12.00", "USD"},
		{"0.30", "1e3", "USD"},
		{"NaN", "12.00", "USD"},
		{"0.30", "12.00", ""},
	} {
		if got, err := NewSpend(tc.today, tc.month, tc.currency); err == nil || got != nil {
			t.Fatalf("NewSpend(%q, %q, %q) = %v, %v; want an error", tc.today, tc.month, tc.currency, got, err)
		}
	}
}

func TestPlanUsageCarriesBalanceAndSpend(t *testing.T) {
	b, err := NewBalance("4.21", "USD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSpend("0.30", "12.00", "USD")
	if err != nil {
		t.Fatal(err)
	}
	u := PlanUsage{Provider: "openrouter", Balance: b, Spend: s}
	if u.Balance.Amount != "4.21" || u.Spend.Month != "12.00" {
		t.Fatalf("usage = %+v", u)
	}
}

func TestNewBalanceThresholds(t *testing.T) {
	// Both empty is unset and valid.
	unset, err := NewBalanceThresholds("", "")
	if err != nil || !unset.Unset() {
		t.Fatalf("empty pair = %+v, %v; want unset, nil", unset, err)
	}
	// A valid pair round-trips and is not unset.
	set, err := NewBalanceThresholds("5", "1.50")
	if err != nil || set.Unset() || set.Warn != "5" || set.Bad != "1.50" {
		t.Fatalf("valid pair = %+v, %v", set, err)
	}
	// Equal warn and bad is valid.
	if eq, err := NewBalanceThresholds("5", "5"); err != nil || eq.Unset() {
		t.Fatalf("equal pair = %+v, %v", eq, err)
	}
	for _, tc := range []struct {
		name, warn, bad, want string
	}{
		{"only warn", "5", "", "set both warn and bad, or neither"},
		{"only bad", "", "1", "set both warn and bad, or neither"},
		{"non-decimal warn", "abc", "1", "amounts must be positive decimals such as 5 or 1.50"},
		{"exponent bad", "5", "1e3", "amounts must be positive decimals such as 5 or 1.50"},
		{"zero warn", "0", "1", "amounts must be positive decimals such as 5 or 1.50"},
		{"negative bad", "5", "-1", "amounts must be positive decimals such as 5 or 1.50"},
		{"bad above warn", "1", "5", "bad must be less than or equal to warn"},
	} {
		if _, err := NewBalanceThresholds(tc.warn, tc.bad); err == nil || err.Error() != tc.want {
			t.Fatalf("%s: NewBalanceThresholds(%q, %q) err = %v, want %q", tc.name, tc.warn, tc.bad, err, tc.want)
		}
	}
}

func TestBalanceToneFor(t *testing.T) {
	thresholds, err := NewBalanceThresholds("5", "1")
	if err != nil {
		t.Fatal(err)
	}
	balance := func(amount string) Balance {
		b, err := NewBalance(amount, "USD", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return *b
	}
	for _, tc := range []struct {
		name   string
		amount string
		thresh BalanceThresholds
		want   BalanceTone
	}{
		{"at warn is warn", "5", thresholds, BalanceToneWarn},
		{"at bad is bad", "1", thresholds, BalanceToneBad},
		{"under bad is bad", "0.99", thresholds, BalanceToneBad},
		{"negative under bad is bad", "-0.50", thresholds, BalanceToneBad},
		{"over warn is neutral", "6", thresholds, BalanceToneNeutral},
		{"unset is neutral", "0", BalanceThresholds{}, BalanceToneNeutral},
	} {
		if got := balance(tc.amount).ToneFor(tc.thresh); got != tc.want {
			t.Fatalf("%s: ToneFor = %q, want %q", tc.name, got, tc.want)
		}
	}
}

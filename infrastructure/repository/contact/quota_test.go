package repocontact

import (
	"context"
	"sync"
	"testing"
)

// The daily quota is one atomic counter per actor and day: parallel
// claims at a limit of two produce exactly two successes, a new day
// starts fresh, and a different actor never shares the count. An
// unlimited actor still accrues turns so a limit lowered the same day
// applies to the spend already made.
func TestContactTurnQuota(t *testing.T) {
	r, ctx := open(t)

	claim := func(actor, day string, limit int) bool {
		t.Helper()
		ok, err := r.ClaimTurn(ctx, actor, day, limit)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// Two parallel claims race for the last slot: exactly one wins it.
	var wg sync.WaitGroup
	won := make(chan bool, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won <- claim("contact:c1", "2025-01-01", 2)
		}()
	}
	wg.Wait()
	close(won)
	var successes int
	for ok := range won {
		if ok {
			successes++
		}
	}
	if successes != 2 {
		t.Fatalf("parallel claims at limit 2 succeeded %d times, want 2", successes)
	}
	if claim("contact:c1", "2025-01-01", 2) {
		t.Fatal("a third same-day claim must be refused")
	}
	if !claim("contact:c1", "2025-01-02", 2) {
		t.Fatal("the same actor must be allowed on a new day")
	}
	if !claim("contact:c2", "2025-01-01", 2) {
		t.Fatal("a different actor must not share the count")
	}

	// Unlimited claims always succeed but keep counting: lowering the
	// limit mid-day binds the spend already made.
	for i := 0; i < 3; i++ {
		if !claim("contact:c3", "2025-01-03", 0) {
			t.Fatalf("unlimited claim %d refused", i)
		}
	}
	if claim("contact:c3", "2025-01-03", 3) {
		t.Fatal("a limit lowered under the accrued count must refuse")
	}
}

// A refused claim leaves the counter untouched — the next allowed claim
// still sees the true spend.
func TestContactTurnQuotaRefusalDoesNotSpend(t *testing.T) {
	r, ctx := open(t)
	for i := 0; i < 2; i++ {
		ok, err := r.ClaimTurn(ctx, "contact:c1", "2025-01-01", 2)
		if err != nil || !ok {
			t.Fatalf("claim %d = %v, %v", i, ok, err)
		}
	}
	if ok, err := r.ClaimTurn(ctx, "contact:c1", "2025-01-01", 2); err != nil || ok {
		t.Fatalf("over-limit claim = %v, %v", ok, err)
	}
	var turns int
	if err := r.db.QueryRowContext(context.Background(),
		`SELECT turns FROM contact_turn_usage WHERE actor=? AND day=?`, "contact:c1", "2025-01-01").Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if turns != 2 {
		t.Fatalf("turns = %d, want 2 — a refused claim must not spend", turns)
	}
}

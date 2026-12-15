package service

import (
	"errors"
	"testing"
)

func TestWorkloadBudgetAdmitsWithinAggregate(t *testing.T) {
	b := NewWorkloadBudget(WorkloadLimits{PerJob: 100, Aggregate: 250})
	for i := 0; i < 2; i++ {
		if err := b.Admit(); err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
	}
	if b.Used() != 200 {
		t.Fatalf("used = %d, want 200", b.Used())
	}
}

func TestWorkloadBudgetRefusesPastAggregate(t *testing.T) {
	b := NewWorkloadBudget(WorkloadLimits{PerJob: 100, Aggregate: 250})
	if err := b.Admit(); err != nil {
		t.Fatal(err)
	}
	if err := b.Admit(); err != nil {
		t.Fatal(err)
	}
	// 200 used + 100 per job > 250 aggregate.
	if err := b.Admit(); !errors.Is(err, ErrWorkloadBudgetExhausted) {
		t.Fatalf("third admit = %v, want ErrWorkloadBudgetExhausted", err)
	}
	b.Release()
	if err := b.Admit(); err != nil {
		t.Fatalf("admit after release: %v", err)
	}
}

func TestWorkloadBudgetReleaseNeverGoesNegative(t *testing.T) {
	b := NewWorkloadBudget(WorkloadLimits{PerJob: 100, Aggregate: 100})
	b.Release()
	if b.Used() != 0 {
		t.Fatalf("used = %d after stray release, want 0", b.Used())
	}
}

func TestWorkloadModeValues(t *testing.T) {
	if WorkloadHard != "hard" || WorkloadUnavailable != "unavailable" {
		t.Fatal("mode values must stay the settled wire strings")
	}
}

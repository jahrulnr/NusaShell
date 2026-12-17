package service

import (
	"errors"
	"testing"
)

func TestWorkloadBudgetAdmitsUpToMax(t *testing.T) {
	b := NewWorkloadBudget(2)
	if err := b.Admit(); err != nil {
		t.Fatalf("admit 1: %v", err)
	}
	if b.Used() != 1 {
		t.Fatalf("used = %d, want 1", b.Used())
	}
	if err := b.Admit(); err != nil {
		t.Fatalf("admit 2: %v", err)
	}
}

func TestWorkloadBudgetRefusesPastMax(t *testing.T) {
	b := NewWorkloadBudget(2)
	if err := b.Admit(); err != nil {
		t.Fatal(err)
	}
	if err := b.Admit(); err != nil {
		t.Fatal(err)
	}
	if err := b.Admit(); !errors.Is(err, ErrWorkloadBudgetExhausted) {
		t.Fatalf("third admit = %v, want ErrWorkloadBudgetExhausted", err)
	}
	b.Release()
	if err := b.Admit(); err != nil {
		t.Fatalf("admit after release: %v", err)
	}
	if b.Used() != 2 {
		t.Fatalf("used = %d, want 2", b.Used())
	}
}

func TestWorkloadBudgetReleaseNeverGoesNegative(t *testing.T) {
	b := NewWorkloadBudget(1)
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

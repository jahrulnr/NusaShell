package main

import (
	"testing"
	"time"
)

func TestStallGap(t *testing.T) {
	prev := time.Now()
	if gap := stallGap(prev, prev.Add(time.Second)); gap != 0 {
		t.Fatalf("a one-second gap = %v, want none", gap)
	}
	if gap := stallGap(prev, prev.Add(stallAfter)); gap != stallAfter {
		t.Fatalf("a gap at stallAfter = %v, want %v", gap, stallAfter)
	}
	if gap := stallGap(prev, prev.Add(4*time.Second)); gap != 4*time.Second {
		t.Fatalf("a four-second gap = %v, want 4s", gap)
	}
}

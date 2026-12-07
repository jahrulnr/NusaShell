package network

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProbeEndpointUpWhenAnchorsDown(t *testing.T) {
	probe := NewProbeWithDialer(func(ctx context.Context, network, address string) error {
		if strings.HasPrefix(address, "example.test") {
			return nil
		}
		return errors.New("down")
	})
	if !probe.Online(t.Context(), "https://example.test/v1") {
		t.Fatal("reachable endpoint must mean online")
	}
}

func TestProbeAllDownOffline(t *testing.T) {
	probe := NewProbeWithDialer(func(ctx context.Context, network, address string) error {
		return errors.New("down")
	})
	if probe.Online(t.Context(), "https://example.test:8443/v1") {
		t.Fatal("no reachable address must mean offline")
	}
}

func TestProbeUnparsableEndpointUsesAnchors(t *testing.T) {
	var calls atomic.Int32
	probe := NewProbeWithDialer(func(ctx context.Context, network, address string) error {
		calls.Add(1)
		return errors.New("down")
	})
	probe.Online(t.Context(), "://bad")
	if calls.Load() != int32(len(anchors)) {
		t.Fatalf("calls = %d, want anchors only (%d)", calls.Load(), len(anchors))
	}
}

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

func TestEndpointResolvesRepeatsProviderLookup(t *testing.T) {
	probe := NewProbeWithDialer(func(context.Context, string, string) error { return errors.New("unused") })
	var lookups atomic.Int32
	probe.lookup = func(_ context.Context, host string) error {
		if host != "example.test" {
			t.Errorf("lookup host = %q, want provider hostname", host)
		}
		if lookups.Add(1) == 1 {
			return errors.New("resolver offline")
		}
		return nil
	}
	endpoint := "https://example.test/v1"
	if probe.EndpointResolves(t.Context(), endpoint) {
		t.Fatal("first DNS outage probe must report unresolved")
	}
	if !probe.EndpointResolves(t.Context(), endpoint) {
		t.Fatal("later successful DNS lookup must report resolved")
	}
	if lookups.Load() != 2 {
		t.Fatalf("lookup count = %d, want one lookup per probe", lookups.Load())
	}
}

func TestEndpointResolvesLiteralIPWithoutDNS(t *testing.T) {
	probe := NewProbeWithDialer(func(context.Context, string, string) error { return errors.New("unused") })
	probe.lookup = func(context.Context, string) error { t.Fatal("literal IP must not use DNS"); return nil }
	if !probe.EndpointResolves(t.Context(), "https://1.1.1.1/v1") {
		t.Fatal("literal IP endpoint is already resolvable")
	}
}

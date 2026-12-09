package apperror

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestAsUnwrapsAppError(t *testing.T) {
	err := fmt.Errorf("load: %w", NewNotFoundError("provider", errors.New("no file")))
	got := As(err)
	if got.StatusCode() != StatusNotFound || got.Error() != "provider not found" {
		t.Fatalf("As = %d %q", got.StatusCode(), got.Error())
	}
}

func TestTelemetryKindDistinguishesUpstream408FromCancellation(t *testing.T) {
	upstream := FromStatus(408, "provider timed out", errors.New("upstream read deadline"))
	if got := TelemetryKind(upstream); got != "upstream_timeout" {
		t.Fatalf("upstream 408 kind = %q, want upstream_timeout", got)
	}
	canceled := New(408, "request canceled", context.Canceled)
	if got := TelemetryKind(canceled); got != "request_canceled" {
		t.Fatalf("caller cancellation kind = %q, want request_canceled", got)
	}
	shutdown := NewCoded(408, "server_shutdown", "server shutting down", errors.New("nusashell restarted"))
	if got := TelemetryKind(shutdown); got != "server_shutdown" {
		t.Fatalf("server shutdown kind = %q, want server_shutdown", got)
	}
}

func TestAsFallbackHidesCause(t *testing.T) {
	got := As(errors.New("sql: password=abc leaked"))
	if got.StatusCode() != StatusInternalServerError || got.Error() != "internal error" {
		t.Fatalf("fallback leaked: %q", got.Error())
	}
	if got.Unwrap() == nil {
		t.Fatal("fallback should still wrap the cause")
	}
}

func TestFromStatus(t *testing.T) {
	e := FromStatus(429, "rate limited", errors.New("retry after 30s"))
	if e.StatusCode() != 429 || e.Error() != "rate limited" {
		t.Fatalf("FromStatus = %d %q", e.StatusCode(), e.Error())
	}
	if e := FromStatus(200, "weird", nil); e.StatusCode() != StatusBadGateway {
		t.Fatal("non-error status should map to 502")
	}
}

func TestInvalidCodeFallsBack(t *testing.T) {
	e := New(42, "x", nil)
	if e.StatusCode() != StatusInternalServerError {
		t.Fatal("invalid code should fall back to 500")
	}
}

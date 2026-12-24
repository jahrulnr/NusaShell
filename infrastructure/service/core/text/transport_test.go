package coretext

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestNewHTTPClientBoundsConnectionAndTLSWithoutTotalDeadline(t *testing.T) {
	connect, header := 25*time.Millisecond, 40*time.Millisecond
	client := NewHTTPClient(connect, header)
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", client.Transport)
	}
	if transport.DialContext == nil {
		t.Fatal("built-in transport has no bounded DialContext")
	}
	if transport.TLSHandshakeTimeout != connect {
		t.Fatalf("TLSHandshakeTimeout = %s, want %s", transport.TLSHandshakeTimeout, connect)
	}
	if transport.ResponseHeaderTimeout != header {
		t.Fatalf("ResponseHeaderTimeout = %s, want %s", transport.ResponseHeaderTimeout, header)
	}
	if client.Timeout != 0 {
		t.Fatalf("Client.Timeout = %s; slow progressing generations must have no total deadline", client.Timeout)
	}
}

func TestDoRequestBoundsBlackholedDial(t *testing.T) {
	const connectTimeout = 30 * time.Millisecond
	transport := newTransport(connectTimeout, time.Second, func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	client := &http.Client{Transport: transport}
	req, err := http.NewRequest(http.MethodGet, "http://provider.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	_, err = DoRequest(context.Background(), client, req)
	if err == nil {
		t.Fatal("blackholed dial unexpectedly succeeded")
	}
	if kind := apperror.TelemetryKind(err); kind != "connect_timeout" {
		t.Fatalf("failure kind = %q, want connect_timeout: %v", kind, err)
	}
	if elapsed := time.Since(started); elapsed < connectTimeout || elapsed > 500*time.Millisecond {
		t.Fatalf("blackholed dial took %s, want near %s and below 500ms", elapsed, connectTimeout)
	}
}

func TestDoRequestClassifiesResponseHeaderTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		time.Sleep(150 * time.Millisecond)
	}))
	defer server.Close()

	client := NewHTTPClient(time.Second, 25*time.Millisecond)
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DoRequest(context.Background(), client, req)
	if err == nil {
		t.Fatal("stalled response headers unexpectedly succeeded")
	}
	if kind := apperror.TelemetryKind(err); kind != "response_header_timeout" {
		t.Fatalf("failure kind = %q, want response_header_timeout: %v", kind, err)
	}
}

func TestTransportFailureClassifiesDNSKinds(t *testing.T) {
	if kind, _ := transportFailure(phaseConnect, &net.DNSError{IsTimeout: true}); kind != "dns_timeout" {
		t.Fatalf("DNS timeout kind = %q", kind)
	}
	if kind, _ := transportFailure(phaseConnect, &net.DNSError{IsNotFound: true}); kind != "dns_not_found" {
		t.Fatalf("DNS not-found kind = %q", kind)
	}
}

// A model call to a loopback provider must never ride HTTP_PROXY: the
// transport sets no Proxy, so environment proxies are ignored for every
// host — the local-models-only rule can trust that "on this machine" stays
// on this machine (ADR-0021).
func TestHTTPClientIgnoresEnvironmentProxy(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")

	client := NewHTTPClient(time.Second, time.Second)
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("loopback call through dead proxy env: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("status %d hits %d", res.StatusCode, hits)
	}
}

package whatsapp

import (
	"context"
	"net"
	"net/http"
)

// FakeServer redirects every WhatsApp connection of this process to a test
// double such as FakeChannels. The zero value is real WhatsApp.
type FakeServer struct {
	// Addr is the fake's plain TCP "host:port".
	Addr string
	// RootKey is the fake's certificate root public key.
	RootKey [32]byte
}

// httpClient dials Addr for every request, plain or TLS. Returning a plain
// connection from DialTLSContext makes net/http treat TLS as done, so the
// wss:// upgrade and media https:// requests travel to the fake unencrypted.
func (f FakeServer) httpClient() *http.Client {
	dialer := &net.Dialer{KeepAlive: -1}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", f.Addr)
	}
	return &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: dial, DialTLSContext: dial, ForceAttemptHTTP2: false}}
}

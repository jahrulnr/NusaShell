package network

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// publicIP is the one rule both the contact web tools and the chat browser
// proxy share: everything not global unicast, private, loopback, or
// link-local — plus the reserved ranges — is refused, however a name
// resolves.
func TestPublicIP(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "::1", "10.0.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "::ffff:127.0.0.1",
	} {
		ip := netip.MustParseAddr(s).Unmap()
		if publicIP(ip) {
			t.Errorf("publicIP(%s) = true, want false", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		ip := netip.MustParseAddr(s).Unmap()
		if !publicIP(ip) {
			t.Errorf("publicIP(%s) = false, want true", s)
		}
	}
}

// directDial is the test seam's dialer: no public-address rule, so a
// loopback test server answers through the proxy.
func directDial(ctx context.Context, network, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

func proxyClient(t *testing.T, p *PublicProxy) *http.Client {
	t.Helper()
	u, err := url.Parse(p.URL())
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}}
}

// With the real dialer the proxy refuses this computer however it is
// named: plain requests and CONNECT tunnels to a loopback listener get
// 502 and the listener never sees a connection.
func TestPublicProxyRefusesLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	p, err := StartPublicProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	client := proxyClient(t, p)
	for _, target := range []string{
		fmt.Sprintf("http://127.0.0.1:%d/", port),
		fmt.Sprintf("http://localhost:%d/", port),
	} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("GET %s = %d, want 502", target, resp.StatusCode)
		}
		if !strings.Contains(string(body), "public web addresses only") {
			t.Fatalf("GET %s body = %q", target, body)
		}
	}

	// CONNECT to the same port is refused the same way.
	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", port, port); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "502") {
		t.Fatalf("CONNECT status = %q, want 502", status)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("the refused target saw %d connections", got)
	}
}

// Through the test dialer a plain request and a CONNECT tunnel both reach
// the target. The forwarded request carries no X-Forwarded-For, and a
// streamed response arrives before the handler finishes.
func TestPublicProxyPlainAndTunnel(t *testing.T) {
	var sawForwarded atomic.Bool
	var part1 = make(chan struct{})
	var releaseOnce sync.Once
	release := make(chan struct{})
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["X-Forwarded-For"]; ok {
			sawForwarded.Store(true)
		}
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			fl := w.(http.Flusher)
			_, _ = io.WriteString(w, "part1\n")
			fl.Flush()
			close(part1)
			<-release
			_, _ = io.WriteString(w, "part2\n")
			return
		}
		_, _ = io.WriteString(w, "plain-ok")
	}))
	defer srv.Close()

	p, err := startPublicProxy(directDial)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	client := proxyClient(t, p)
	resp, err := client.Get(srv.URL + "/plain")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "plain-ok" {
		t.Fatalf("plain response = %q", body)
	}
	if sawForwarded.Load() {
		t.Fatal("the proxy added X-Forwarded-For")
	}

	// The stream's first part must arrive while the handler still runs.
	streamCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/stream", nil)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatal(err)
	}
	select {
	case <-part1:
	default:
		t.Fatal("part1 was not flushed before the handler finished")
	}
	if string(first) != "part1\n" {
		t.Fatalf("first bytes = %q", first)
	}
	free()
	rest, _ := io.ReadAll(resp.Body)
	if string(rest) != "part2\n" {
		t.Fatalf("rest = %q", rest)
	}

	// CONNECT tunnel to a TLS server: bytes flow both ways inside it.
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "tls-ok")
	}))
	defer tlsSrv.Close()
	tlsAddr := strings.TrimPrefix(tlsSrv.URL, "https://")

	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", tlsAddr, tlsAddr); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "200") {
		t.Fatalf("CONNECT status = %q, %v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // test tunnel to a test server
	if err := tlsConn.Handshake(); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(tlsConn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tlsAddr); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(tlsConn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "tls-ok") {
		t.Fatalf("tunneled response = %q", out)
	}
}

// Bytes the client writes in the same packet as the CONNECT request are
// not lost: they reach the target through the tunnel.
func TestPublicProxyTunnelKeepsBufferedBytes(t *testing.T) {
	var got atomic.Value
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		got.Store(string(buf[:n]))
	}()

	p, err := startPublicProxy(directDial)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	target := ln.Addr().String()
	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// One write: the CONNECT head and the tunneled bytes together.
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\nTUNNELED-PAYLOAD", target, target); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if v := got.Load(); v != nil && strings.Contains(v.(string), "TUNNELED-PAYLOAD") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("target never saw the payload, got %v", got.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Close ends an open tunnel.
func TestPublicProxyCloseEndsTunnel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(io.Discard, c)
			}(c)
		}
	}()

	p, err := startPublicProxy(directDial)
	if err != nil {
		t.Fatal(err)
	}
	target := ln.Addr().String()
	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "200") {
		t.Fatalf("CONNECT status = %q, %v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}

	p.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); err == nil {
		t.Fatal("the tunnel stayed open after Close")
	}
}

// A request that is not absolute-form is not a proxy request.
func TestPublicProxyRefusesOriginForm(t *testing.T) {
	p, err := startPublicProxy(directDial)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(p.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "GET /index.html HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.HasPrefix(text, "HTTP/1.1 400") || !strings.HasSuffix(text, "this is a proxy") {
		t.Fatalf("response = %q", text)
	}
}

package network

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// proxyRefusal answers every request the proxy cannot or must not carry:
// a non-public destination and one that did not answer read the same.
const proxyRefusal = "this chat's browser reaches public web addresses only, or the site did not answer"

// PublicProxy is an HTTP proxy on loopback whose every connection goes
// through DialPublic. A browser that sends all its traffic here cannot reach
// this computer, its network, or NusaShell's own API.
type PublicProxy struct {
	url     string
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
	forward *httputil.ReverseProxy
	srv     *http.Server

	mu      sync.Mutex
	tunnels map[net.Conn]struct{}
}

// StartPublicProxy listens on a free loopback port and serves until Close.
func StartPublicProxy() (*PublicProxy, error) {
	return startPublicProxy(DialPublic)
}

// startPublicProxy is StartPublicProxy around a dial function; tests swap
// the public-address rule for a plain dialer so a local server answers.
func startPublicProxy(dial func(ctx context.Context, network, address string) (net.Conn, error)) (*PublicProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dial
	p := &PublicProxy{
		url:     "http://" + ln.Addr().String(),
		dial:    dial,
		tunnels: map[net.Conn]struct{}{},
		forward: &httputil.ReverseProxy{
			// The inbound URL is already absolute — it is the target. Rewrite
			// mode, not Director, is what keeps client X-Forwarded-* headers
			// from riding the request.
			Rewrite:       func(*httputil.ProxyRequest) {},
			Transport:     transport,
			FlushInterval: -1,
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, proxyRefusal)
			},
		},
	}
	p.srv = &http.Server{Handler: serverlog.RecoverHTTP(p), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// URL is the proxy address a browser is given, e.g. http://127.0.0.1:41234.
func (p *PublicProxy) URL() string { return p.url }

// Close stops the listener and ends every open tunnel.
func (p *PublicProxy) Close() {
	_ = p.srv.Close()
	p.mu.Lock()
	for c := range p.tunnels {
		_ = c.Close()
	}
	p.tunnels = map[net.Conn]struct{}{}
	p.mu.Unlock()
}

func (p *PublicProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if !r.URL.IsAbs() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "this is a proxy")
		return
	}
	p.forward.ServeHTTP(w, r)
}

// tunnel answers CONNECT: dial the authority through the public rule,
// confirm, then splice the two connections both ways. Bytes the client
// already sent past the request head ride the buffered reader into the
// upstream copy.
func (p *PublicProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "the proxy cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	upstream, err := p.dial(ctx, "tcp", r.Host)
	cancel()
	if err != nil {
		body := proxyRefusal
		_, _ = rw.WriteString("HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: " +
			strconv.Itoa(len(body)) + "\r\n\r\n" + body)
		_ = rw.Flush()
		_ = client.Close()
		return
	}
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = client.Close()
		return
	}
	if err := rw.Flush(); err != nil {
		_ = upstream.Close()
		_ = client.Close()
		return
	}
	p.track(client, upstream)
	go func() {
		// rw reads the client's buffered bytes first, then the conn.
		_, _ = io.Copy(upstream, rw)
		_ = upstream.Close()
		_ = client.Close()
		p.untrack(client, upstream)
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
		_ = upstream.Close()
		p.untrack(client, upstream)
	}()
}

func (p *PublicProxy) track(conns ...net.Conn) {
	p.mu.Lock()
	for _, c := range conns {
		p.tunnels[c] = struct{}{}
	}
	p.mu.Unlock()
}

func (p *PublicProxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	for _, c := range conns {
		delete(p.tunnels, c)
	}
	p.mu.Unlock()
}

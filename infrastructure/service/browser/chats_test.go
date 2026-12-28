package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cdbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/network"
)

// testProxy is a loopback HTTP proxy that forwards anywhere — the stand-in
// for PublicProxy when a local test server must answer a chat browser. It
// answers CONNECT with a raw splice so WebSocket handshakes pass too.
type testProxy struct {
	url string
}

func startTestProxy(t *testing.T) *testProxy {
	t.Helper()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	rp := &httputil.ReverseProxy{
		Rewrite:       func(*httputil.ProxyRequest) {},
		Transport:     transport,
		FlushInterval: -1,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	open := map[net.Conn]struct{}{}
	track := func(conns ...net.Conn) {
		mu.Lock()
		for _, c := range conns {
			open[c] = struct{}{}
		}
		mu.Unlock()
	}
	untrack := func(conns ...net.Conn) {
		mu.Lock()
		for _, c := range conns {
			delete(open, c)
		}
		mu.Unlock()
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodConnect {
				hj, ok := w.(http.Hijacker)
				if !ok {
					return
				}
				client, rw, err := hj.Hijack()
				if err != nil {
					return
				}
				upstream, err := net.DialTimeout("tcp", r.Host, 10*time.Second)
				if err != nil {
					_, _ = rw.WriteString("HTTP/1.1 502 Bad Gateway\r\n\r\n")
					_ = rw.Flush()
					_ = client.Close()
					return
				}
				if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
					_ = upstream.Close()
					_ = client.Close()
					return
				}
				_ = rw.Flush()
				track(client, upstream)
				go func() {
					_, _ = io.Copy(upstream, rw)
					_ = upstream.Close()
					_ = client.Close()
					untrack(client, upstream)
				}()
				go func() {
					_, _ = io.Copy(client, upstream)
					_ = client.Close()
					_ = upstream.Close()
					untrack(client, upstream)
				}()
				return
			}
			if !r.URL.IsAbs() {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			rp.ServeHTTP(w, r)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		mu.Lock()
		for c := range open {
			_ = c.Close()
		}
		mu.Unlock()
	})
	return &testProxy{url: "http://" + ln.Addr().String()}
}

func skipNoChrome(t *testing.T) {
	t.Helper()
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
}

func chatManager(t *testing.T, proxyURL string, max int) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	return New(Options{ProfileDir: dir, Chats: &ChatOptions{Proxy: proxyURL, MaxBrowsers: max}}), dir
}

func evalString(t *testing.T, ctx context.Context, s dservice.BrowserSession, expr string) string {
	t.Helper()
	raw, err := s.Eval(ctx, expr)
	if err != nil {
		t.Fatal(err)
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("eval %q = %s: %v", expr, raw, err)
	}
	return out
}

// Two chats on the same site keep separate cookies: each runs in its own
// persistent profile under its own user-data-dir and browser process.
func TestChatBrowsersIsolateProfiles(t *testing.T) {
	skipNoChrome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>site</title>`))
	}))
	defer srv.Close()
	proxy := startTestProxy(t)
	m, dir := chatManager(t, proxy.url, 4)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	sA, err := m.Open(ctx, "chat-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := sA.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := sA.Eval(ctx, `document.cookie = "who=alpha; path=/"`); err != nil {
		t.Fatal(err)
	}

	sB, err := m.Open(ctx, "chat-beta")
	if err != nil {
		t.Fatal(err)
	}
	if err := sB.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if cookie := evalString(t, ctx, sB, "document.cookie"); strings.Contains(cookie, "alpha") {
		t.Fatalf("chat beta saw chat alpha's cookie: %q", cookie)
	}
	if cookie := evalString(t, ctx, sA, "document.cookie"); !strings.Contains(cookie, "who=alpha") {
		t.Fatalf("chat alpha lost its own cookie: %q", cookie)
	}
	for _, name := range []string{"chat-alpha", "chat-beta"} {
		if st, err := os.Stat(filepath.Join(dir, name)); err != nil || !st.IsDir() {
			t.Fatalf("profile folder %s: %v", name, err)
		}
	}
}

// A chat's persistent cookie survives a manager restart on the same
// profile folder.
func TestChatBrowserProfileSurvivesRestart(t *testing.T) {
	skipNoChrome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>site</title>`))
	}))
	defer srv.Close()
	proxy := startTestProxy(t)
	dir := t.TempDir()
	newManager := func() *Manager {
		return New(Options{ProfileDir: dir, Chats: &ChatOptions{Proxy: proxy.url, MaxBrowsers: 4}})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	m1 := newManager()
	s, err := m1.Open(ctx, "chat-persist")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Eval(ctx, `document.cookie = "persist=yes; Max-Age=3600; path=/"`); err != nil {
		t.Fatal(err)
	}
	m1.Shutdown()

	m2 := newManager()
	defer m2.Shutdown()
	s2, err := m2.Open(ctx, "chat-persist")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if cookie := evalString(t, ctx, s2, "document.cookie"); !strings.Contains(cookie, "persist=yes") {
		t.Fatalf("cookie after restart = %q, want persist=yes", cookie)
	}
}

// Behind the real PublicProxy a chat browser cannot reach this computer:
// navigations land on the proxy's refusal page, and fetch and WebSocket to
// a loopback listener stay unanswered. A chat browser on a pass-through
// proxy proves the same probes do reach it — the confinement is what
// silences them.
func TestChatBrowserRealProxyRefusesLocal(t *testing.T) {
	skipNoChrome(t)
	var hits, wsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			wsHits.Add(1)
		} else {
			hits.Add(1)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>site</title>`))
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	p, err := network.StartPublicProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	m, _ := chatManager(t, p.URL(), 4)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	s, err := m.Open(ctx, "chat-iota")
	if err != nil {
		t.Fatal(err)
	}
	// The navigation to 127.0.0.1 lands on the proxy's own refusal page —
	// proof the request travelled through the proxy. The fetch and
	// WebSocket probes run from that page, whose origin is the listener's
	// own address, so a working probe would reach it.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: fmt.Sprintf("http://127.0.0.1:%d/", port), Wait: true}); err != nil {
		t.Fatal(err)
	}
	text := evalString(t, ctx, s, "document.body ? document.body.innerText : ''")
	if !strings.Contains(text, "this chat's browser reaches public web addresses only") {
		t.Fatalf("navigation to 127.0.0.1 did not show the proxy refusal: %.120q", text)
	}
	if _, err := s.Eval(ctx, fmt.Sprintf(`fetch('http://127.0.0.1:%d/probe').catch(() => 'refused')`, port)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Eval(ctx, fmt.Sprintf(`(() => { new WebSocket('ws://127.0.0.1:%d/probe'); return 'ws-started' })()`, port)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	// localhost is refused the same way.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: fmt.Sprintf("http://localhost:%d/", port), Wait: true}); err != nil {
		t.Fatal(err)
	}
	text = evalString(t, ctx, s, "document.body ? document.body.innerText : ''")
	if !strings.Contains(text, "this chat's browser reaches public web addresses only") {
		t.Fatalf("navigation to localhost did not show the proxy refusal: %.120q", text)
	}
	time.Sleep(time.Second)
	if got := hits.Load(); got != 0 {
		t.Fatalf("the loopback listener saw %d requests through the chat browser", got)
	}
	if got := wsHits.Load(); got != 0 {
		t.Fatalf("the loopback listener saw %d websocket upgrades through the chat browser", got)
	}

	// Control: the same probes from the same page — the listener's own
	// address serving a real page — on a chat browser whose proxy forwards
	// anywhere reach it.
	proxy := startTestProxy(t)
	m2, _ := chatManager(t, proxy.url, 4)
	defer m2.Shutdown()
	s2, err := m2.Open(ctx, "chat-ctrl")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Navigate(ctx, dservice.BrowserLoad{URL: fmt.Sprintf("http://127.0.0.1:%d/", port), Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Eval(ctx, fmt.Sprintf(`fetch('http://127.0.0.1:%d/probe').catch(() => 'refused')`, port)); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Eval(ctx, fmt.Sprintf(`(() => { new WebSocket('ws://127.0.0.1:%d/probe'); return 'ws-started' })()`, port)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for (hits.Load() == 0 || wsHits.Load() == 0) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if hits.Load() == 0 || wsHits.Load() == 0 {
		t.Fatalf("the control probes reached the listener only partially: %d fetches, %d websockets",
			hits.Load(), wsHits.Load())
	}
}

// Script-driven navigation to file: URLs from about:blank never yields a
// page with the file's text.
func TestChatBrowserCannotOpenFileURLs(t *testing.T) {
	skipNoChrome(t)
	proxy := startTestProxy(t)
	m, _ := chatManager(t, proxy.url, 4)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	s, err := m.Open(ctx, "chat-kappa")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: "about:blank", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Eval(ctx, `location.href = 'file:///etc/passwd'`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := s.Eval(ctx, `window.open('file:///etc/passwd')`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)

	m.mu.Lock()
	set := m.sessions["chat-kappa"]
	var tabs []*Session
	if set != nil {
		tabs = liveLocked(set)
	}
	m.mu.Unlock()
	if len(tabs) == 0 {
		t.Fatal("the chat browser has no live tab")
	}
	for _, tab := range tabs {
		if addr := tab.Page().Address(); strings.HasPrefix(addr, "file:") {
			t.Fatalf("a tab reached %s", addr)
		}
		text := evalString(t, ctx, tab, "document.documentElement ? document.documentElement.innerText : ''")
		if strings.Contains(text, "root:") {
			t.Fatalf("a tab shows file content: %.80q", text)
		}
	}

	// Control: a DevTools navigation to the same file does show it — the
	// probe can see such a page; the confinement is what keeps the
	// script-driven attempts out.
	if len(tabs) > 0 {
		if err := tabs[0].Navigate(ctx, dservice.BrowserLoad{URL: "file:///etc/passwd", Wait: true}); err != nil {
			t.Fatalf("DevTools navigation to file:///etc/passwd: %v", err)
		}
		text := evalString(t, ctx, tabs[0], "document.documentElement ? document.documentElement.innerText : ''")
		if !strings.Contains(text, "root:") {
			t.Fatalf("the control page did not show file content: %.80q", text)
		}
	}
}

// A page's RTCPeerConnection cannot send STUN packets to a local UDP
// listener: the WebRTC policies keep non-proxied UDP from leaving.
func TestChatBrowserWebRTCStaysProxied(t *testing.T) {
	skipNoChrome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>rtc</title>`))
	}))
	defer srv.Close()
	proxy := startTestProxy(t)
	m, _ := chatManager(t, proxy.url, 4)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// The page itself comes over the proxy; the STCP target is a local
	// UDP listener that must stay silent.
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()

	s, err := m.Open(ctx, "chat-rtc")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Eval(ctx, fmt.Sprintf(`(() => {
		const pc = new RTCPeerConnection({iceServers: [{urls: 'stun:%s'}]});
		pc.createDataChannel('x');
		pc.createOffer().then(o => pc.setLocalDescription(o)).catch(() => {});
		window.__rtc = pc;
		return 'rtc-started';
	})()`, udp.LocalAddr().String())); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	if _, _, err := udp.ReadFrom(buf); err == nil {
		t.Fatalf("a packet reached the local UDP listener: %q", buf)
	}

	// Control: the owner's browser, unconfined, running the same script
	// does send the STUN packet to the listener.
	m2 := New(Options{ProfileDir: t.TempDir()})
	defer m2.Shutdown()
	s2, err := m2.Open(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Eval(ctx, fmt.Sprintf(`(() => {
		const pc = new RTCPeerConnection({iceServers: [{urls: 'stun:%s'}]});
		pc.createDataChannel('x');
		pc.createOffer().then(o => pc.setLocalDescription(o)).catch(() => {});
		window.__rtc2 = pc;
		return 'rtc-started';
	})()`, udp.LocalAddr().String())); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, _, err := udp.ReadFrom(buf); err != nil || n == 0 {
		t.Fatalf("the owner's browser sent no STUN packet to the listener: %v", err)
	}
}

// A download-attribute click saves nothing: not in the profile folder,
// not in the process working folder, not in ~/Downloads. The owner's
// browser with downloads allowed into a temp folder saves it — the
// confinement is what denies it.
func TestChatBrowserDownloadIsDenied(t *testing.T) {
	skipNoChrome(t)
	proxy := startTestProxy(t)
	m, dir := chatManager(t, proxy.url, 4)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	name := fmt.Sprintf("nusashell-chat-dl-%d.bin", time.Now().UnixNano())
	clickDownload := func(s dservice.BrowserSession) error {
		_, err := s.Eval(ctx, fmt.Sprintf(`(() => {
			const a = document.createElement('a');
			a.href = URL.createObjectURL(new Blob(['x'], {type: 'application/octet-stream'}));
			a.download = %q;
			document.body.appendChild(a);
			a.click();
			return 'clicked';
		})()`, name))
		return err
	}

	s, err := m.Open(ctx, "chat-dl")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: "about:blank", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if err := clickDownload(s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	var landed []string
	for _, root := range []string{filepath.Join(dir, "chat-dl"), wd, filepath.Join(home, "Downloads")} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && d.Name() == name {
				landed = append(landed, path)
			}
			return nil
		})
	}
	if len(landed) > 0 {
		t.Fatalf("the download landed despite the denial: %v", landed)
	}

	// Control: the owner's browser, unconfined, with downloads allowed
	// into a temp folder saves the same click's file there.
	dlDir := t.TempDir()
	m2 := New(Options{ProfileDir: t.TempDir()})
	defer m2.Shutdown()
	s2, err := m2.Open(ctx, "owner-dl")
	if err != nil {
		t.Fatal(err)
	}
	m2.mu.Lock()
	p2 := m2.browsers["default"]
	m2.mu.Unlock()
	if p2 == nil {
		t.Fatal("the owner's browser is not running")
	}
	if _, err := chromedp.CallBrowser(p2.ctx, cdbrowser.SetDownloadBehavior, cdbrowser.SetDownloadBehaviorParams{
		Behavior:     cdbrowser.SetDownloadBehaviorBehaviorAllow,
		DownloadPath: dlDir,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s2.Navigate(ctx, dservice.BrowserLoad{URL: "about:blank", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if err := clickDownload(s2); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var saved []string
		_ = filepath.WalkDir(dlDir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				saved = append(saved, path)
			}
			return nil
		})
		if len(saved) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the control download never landed in the allowed folder")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The chats browser refuses what its contract forbids before any process
// starts: no profile switch, no default profile, no missing proxy.
func TestChatBrowserRefusals(t *testing.T) {
	m, _ := chatManager(t, "", 1)
	defer m.Shutdown()
	ctx := context.Background()

	if _, err := m.SwitchProfile(ctx, "chat-x", "other"); apperror.As(err).StatusCode() != 403 {
		t.Fatalf("SwitchProfile = %v, want 403", err)
	}
	if _, err := m.Open(ctx, DefaultProfile); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("Open(default) = %v, want 400", err)
	}
	if _, err := m.Open(ctx, "chat-x"); apperror.As(err).StatusCode() != 503 ||
		err.Error() != "chat browsers have no proxy" {
		t.Fatalf("Open without proxy = %v, want 503 chat browsers have no proxy", err)
	}
	m.mu.Lock()
	n := len(m.browsers)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d browser processes started despite refusals", n)
	}
}

// MaxBrowsers bounds running chat browsers: a full house refuses the next
// chat until a tabless one ages out, then evicts it for the new launch.
func TestChatBrowserMaxBrowsersEvictsTabless(t *testing.T) {
	skipNoChrome(t)
	proxy := startTestProxy(t)
	m, _ := chatManager(t, proxy.url, 1)
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	if _, err := m.Open(ctx, "chat-one"); err != nil {
		t.Fatal(err)
	}
	_, err := m.Open(ctx, "chat-two")
	if apperror.As(err).StatusCode() != 503 ||
		err.Error() != "every chat browser is in use; try again in a few minutes" {
		t.Fatalf("second chat = %v, want the in-use 503", err)
	}

	// A closes its tab; once the grace passes its process is evictable.
	m.Close("chat-one")
	m.mu.Lock()
	pA := m.browsers["chat-one"]
	if pA == nil {
		m.mu.Unlock()
		t.Fatal("chat one's browser is gone before eviction")
	}
	pA.used = time.Now().Add(-2 * tablessGrace)
	m.mu.Unlock()

	if _, err := m.Open(ctx, "chat-two"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	_, aUp := m.browsers["chat-one"]
	_, bUp := m.browsers["chat-two"]
	m.mu.Unlock()
	if aUp {
		t.Fatal("chat one's browser survived eviction")
	}
	if !bUp {
		t.Fatal("chat two's browser did not launch")
	}
	if pA.ctx.Err() == nil {
		t.Fatal("chat one's process still runs after eviction")
	}
}

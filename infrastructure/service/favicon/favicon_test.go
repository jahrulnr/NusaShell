package favicon

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var pngBytes = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}

func testClient(srv *httptest.Server) *http.Client {
	target := srv.Listener.Addr().String()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}
	return &http.Client{Transport: transport}
}

func fetchWith(t *testing.T, handler http.Handler, endpoint string) ([]byte, string, error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	icon, err := New(testClient(srv)).Fetch(context.Background(), endpoint)
	return icon.Bytes, icon.MIME, err
}

func TestFaviconICOHit(t *testing.T) {
	body, mime, err := fetchWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/favicon.ico" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Write(pngBytes)
	}), "http://api.example.test/v1")
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" || len(body) != len(pngBytes) {
		t.Fatalf("mime=%q bytes=%d", mime, len(body))
	}
}

func TestHTMLLinkIconIsFetched(t *testing.T) {
	body, mime, err := fetchWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico":
			http.NotFound(w, r)
		case "/":
			fmt.Fprint(w, `<html><head><link rel="shortcut icon" href="/assets/icon.png"></head>`)
		case "/assets/icon.png":
			w.Write(pngBytes)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}), "http://api.example.test/v1")
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" || len(body) != len(pngBytes) {
		t.Fatalf("mime=%q bytes=%d", mime, len(body))
	}
}

func TestParentDomainFallback(t *testing.T) {
	var parentHTML atomic.Int32
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.TrimSuffix(r.Host, ":80")
		switch {
		case r.URL.Path == "/favicon.ico":
			http.NotFound(w, r)
		case r.URL.Path == "/" && host == "api.example.test":
			fmt.Fprint(w, `<html><head><title>api</title></head>`)
		case r.URL.Path == "/" && host == "example.test":
			parentHTML.Add(1)
			fmt.Fprint(w, `<html><head><link rel="icon" href="/parent.ico"></head>`)
		case r.URL.Path == "/parent.ico" && host == "example.test":
			w.Write(pngBytes)
		default:
			t.Errorf("unexpected %s host %q", r.URL.Path, r.Host)
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	icon, err := New(testClient(srv)).Fetch(context.Background(), "http://api.example.test/v1")
	if err != nil {
		t.Fatal(err)
	}
	if icon.MIME != "image/png" || parentHTML.Load() != 1 {
		t.Fatalf("icon=%q parent HTML calls=%d", icon.MIME, parentHTML.Load())
	}
}

func TestNonImageIsRefused(t *testing.T) {
	_, _, err := fetchWith(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<html>not an icon</html>`)
	}), "http://api.example.test/v1")
	if err == nil || !strings.Contains(err.Error(), "not a supported image") && !strings.Contains(err.Error(), "no icon") {
		t.Fatalf("err = %v", err)
	}
}

func TestOversizeImageIsRefused(t *testing.T) {
	oversize := append([]byte(nil), pngBytes...)
	for len(oversize) <= imageCap {
		oversize = append(oversize, 0)
	}
	_, _, err := fetchWith(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(oversize)
	}), "http://api.example.test/v1")
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v", err)
	}
}

func TestAtMostThreeRedirects(t *testing.T) {
	var calls atomic.Int32
	_, _, err := fetchWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/favicon.ico") {
			calls.Add(1)
			http.Redirect(w, r, "/favicon.ico"+strings.Repeat("x", int(calls.Load())), http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}), "http://example.test/v1")
	if err == nil {
		t.Fatal("redirect loop unexpectedly produced an icon")
	}
	if calls.Load() != 4 {
		t.Fatalf("redirect chain made %d requests, want the first request plus three redirects", calls.Load())
	}
}

func TestSniffedMIMETypes(t *testing.T) {
	for _, tc := range []struct {
		body []byte
		want string
	}{
		{[]byte{0, 0, 1, 0, 1}, "image/vnd.microsoft.icon"},
		{[]byte("GIF89a123"), "image/gif"},
		{[]byte{0xff, 0xd8, 0xff, 1}, "image/jpeg"},
		{[]byte("RIFFxxxxWEBP123"), "image/webp"},
		{[]byte("  <svg xmlns='x'></svg>"), "image/svg+xml"},
		{[]byte("plain"), ""},
	} {
		if got := sniff(tc.body); got != tc.want {
			t.Errorf("sniff(%q) = %q, want %q", tc.body, got, tc.want)
		}
	}
}

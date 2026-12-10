package whatsapp

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow"
)

// The redirect client sends every request — the wss:// upgrade's https and
// the media host's https alike — to the fake's plain TCP address,
// unencrypted, whatever host the URL names.
func TestFakeServerHTTPClientDialsTheFake(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	fake := FakeServer{Addr: srv.Listener.Addr().String()}
	client := fake.httpClient()
	for _, url := range []string{"https://web.whatsapp.com/ws/chat", "https://mmg.whatsapp.net/x"} {
		resp, err := client.Get(url)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", url, resp.StatusCode)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths[0] != "/ws/chat" || paths[1] != "/x" {
		t.Fatalf("the fake saw %v, want /ws/chat then /x", paths)
	}
}

// New with a FakeServer trusts the fake's certificate root process-wide and
// keeps the redirect on the channel; the zero value is real WhatsApp and
// touches neither.
func TestNewFakeServerTrustsItsRootKey(t *testing.T) {
	orig := whatsmeow.WACertPubKey
	t.Cleanup(func() { whatsmeow.WACertPubKey = orig })

	ch := New("", "test", nil, nil, FakeServer{}, nil)
	if ch.fake.Addr != "" || whatsmeow.WACertPubKey != orig {
		t.Fatal("a zero FakeServer changed the channel or the certificate root")
	}

	key := [32]byte{1, 2, 3}
	ch = New("", "test", nil, nil, FakeServer{Addr: "127.0.0.1:11120", RootKey: key}, nil)
	if ch.fake.Addr != "127.0.0.1:11120" {
		t.Fatalf("channel fake = %+v", ch.fake)
	}
	if whatsmeow.WACertPubKey != key {
		t.Fatalf("WACertPubKey = %x, want the fake's root key", whatsmeow.WACertPubKey)
	}
}

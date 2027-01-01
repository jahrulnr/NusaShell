package neighbour

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestFindsOnlyLlamaServersOfSomeoneElse(t *testing.T) {
	serve := func(body string) int {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(srv.Close)
		_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
		n, _ := strconv.Atoi(port)
		return n
	}
	llama := `{"data":[{"id":"a","owned_by":"llamacpp"},{"id":"b","owned_by":"llamacpp"}]}`
	theirs, own := serve(llama), serve(llama)
	was := Ports
	Ports = []int{serve(`{"data":[{"id":"x","owned_by":"someone"}]}`), serve("a web page"), theirs, own}
	t.Cleanup(func() { Ports = was })
	got := Find(t.Context(), own)
	if len(got) != 1 || got[0].Models != 2 || !strings.Contains(got[0].Endpoint, strconv.Itoa(theirs)) {
		t.Fatalf("%+v", got)
	}
}

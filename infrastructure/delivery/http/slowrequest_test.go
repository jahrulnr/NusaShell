package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// A request answered past slowRequestAfter leaves one WARN naming its
// route; a fast one leaves nothing.
func TestSlowRequests(t *testing.T) {
	old := slowRequestAfter
	slowRequestAfter = 25 * time.Millisecond
	t.Cleanup(func() { slowRequestAfter = old })

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r := gin.New()
	r.Use(slowRequests())
	r.GET("/slow", func(c *gin.Context) {
		time.Sleep(60 * time.Millisecond)
		c.Status(http.StatusNoContent)
	})
	r.GET("/fast", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	serve := func(path string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	serve("/fast")
	if buf.Len() != 0 {
		t.Fatalf("a fast request logged: %q", buf.String())
	}
	serve("/slow")
	logs := buf.String()
	if n := strings.Count(logs, "slow request"); n != 1 {
		t.Fatalf("slow request records = %d, want 1: %q", n, logs)
	}
	for _, want := range []string{`method=GET`, `path=/slow`, `status=204`, "elapsed="} {
		if !strings.Contains(logs, want) {
			t.Fatalf("log missing %q: %q", want, logs)
		}
	}
}

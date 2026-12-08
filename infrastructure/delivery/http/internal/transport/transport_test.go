package transport

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestRespondErrorLogs5xx(t *testing.T) {
	var logBuf bytes.Buffer
	previousLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLog) })
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		err    error
		status int
		level  string
	}{
		{"internal", apperror.New(500, "internal broken", errors.New("nil pointer")), 500, "level=ERROR"},
		{"upstream", apperror.FromStatus(502, "provider unavailable", errors.New("connect refused")), 502, "level=WARN"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logBuf.Reset()
			r := gin.New()
			r.GET("/x", func(c *gin.Context) { RespondError(c, tc.err) })
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
			if rec.Code != tc.status {
				t.Fatalf("response status = %d, want %d", rec.Code, tc.status)
			}
			logged := logBuf.String()
			for _, want := range []string{"request failed", tc.level, "method=GET", "path=/x", "status=" + strconv.Itoa(tc.status)} {
				if !strings.Contains(logged, want) {
					t.Fatalf("log lacks %q: %s", want, logged)
				}
			}
		})
	}
}

func TestRespondErrorDoesNotLog4xx(t *testing.T) {
	var logBuf bytes.Buffer
	previousLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLog) })
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/x", func(c *gin.Context) { RespondError(c, apperror.New(400, "bad input", nil)) })
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != 400 {
		t.Fatalf("response status = %d, want 400", rec.Code)
	}
	if logged := logBuf.String(); strings.Contains(logged, "request failed") {
		t.Fatalf("4xx was logged as a server failure: %s", logged)
	}
}

package http

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// A handler panic still answers the contract's 500 problem — and the
// panic now reaches panic.log under its recovery site instead of only
// gin's stderr trace.
func TestRecoverProblemReportsPanicAndKeeps500(t *testing.T) {
	panicDir := t.TempDir()
	t.Cleanup(func() { _ = serverlog.ClosePanicFile() })
	if err := serverlog.OpenPanicFile(panicDir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(recoverProblem())
	r.GET("/boom", func(*gin.Context) { panic("handler boom") })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("content type = %q, want problem+json", ct)
	}
	b, err := os.ReadFile(filepath.Join(panicDir, "panic.log"))
	if err != nil {
		t.Fatalf("read panic.log: %v", err)
	}
	if got := string(b); !strings.Contains(got, "http.recoverProblem") || !strings.Contains(got, "handler boom") {
		t.Fatalf("panic.log lacks the site record:\n%s", got)
	}
}

// recoverProblem must wrap slowRequests: a panic in the timing
// middleware's own frame still answers the contract's 500 instead of
// killing the connection. The chain order is the contract — assert it on
// the registered handlers.
func TestRecoverProblemRunsBeforeSlowRequests(t *testing.T) {
	h := NewHandler(Deps{})
	index := map[string]int{}
	for i, fn := range h.Handlers {
		name := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()).Name()
		for _, want := range []string{"recoverProblem", "slowRequests"} {
			if strings.Contains(name, want) && index[want] == 0 {
				index[want] = i + 1 // 1-based: 0 means not found
			}
		}
	}
	if index["recoverProblem"] == 0 || index["slowRequests"] == 0 {
		t.Fatalf("middleware chain lacks recoverProblem or slowRequests: %v", index)
	}
	if index["recoverProblem"] > index["slowRequests"] {
		t.Fatalf("recoverProblem (%d) must run before slowRequests (%d)", index["recoverProblem"], index["slowRequests"])
	}
}

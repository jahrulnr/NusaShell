package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

// updateRecorder proves rejection happens at the HTTP boundary, before the
// application use case, while the embedded app keeps real file storage.
type updateRecorder struct {
	*appprofile.App
	updates atomic.Int32
}

func (r *updateRecorder) Update(ctx context.Context, e appprofile.Edit) (appprofile.View, error) {
	r.updates.Add(1)
	return r.App.Update(ctx, e)
}

// A valid sibling would be written if binding ignored the unknown field. The
// real HTTP request must therefore leave both files byte-identical and never
// reach App.Update.
func TestPutRejectsUnknownFieldsBeforeUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	before := map[string][]byte{
		valueobject.OwnerUserFile: []byte("  I am the owner.\n"),
		valueobject.OwnerSoulFile: []byte("Be brief.\n\n"),
	}
	for name, raw := range before {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app := &updateRecorder{App: appprofile.New(repoprofile.New(dir), dir)}
	r := gin.New()
	Register(r.Group("/api"), app)
	srv := httptest.NewServer(r)
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, srv.URL+"/api/profile",
		strings.NewReader(`{"soul":"MUST NOT LAND","bogus":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400; body = %s", resp.StatusCode, raw)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Errorf("Content-Type = %q, want application/problem+json", got)
	}
	var problem struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("problem body = %q: %v", raw, err)
	}
	if problem.Code != "invalid_argument" {
		t.Errorf("code = %q, want invalid_argument", problem.Code)
	}
	if problem.Detail != "body must be a single JSON document matching the schema" {
		t.Errorf("detail = %q, want the shared strict-decoder message", problem.Detail)
	}
	if got := app.updates.Load(); got != 0 {
		t.Errorf("App.Update calls = %d, want 0", got)
	}
	for name, want := range before {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s changed after rejection: got %q, want %q", name, got, want)
		}
	}
}

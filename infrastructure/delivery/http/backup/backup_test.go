package backup

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type stubSource struct {
	units []drepo.BackupUnit
}

func (s *stubSource) Units(context.Context, drepo.BackupSelection) ([]drepo.BackupUnit, error) {
	return s.units, nil
}
func (s *stubSource) Snapshot(_ context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
	return drepo.BackupUnitInfo{}, add(u.Category, "storage/"+u.ID+".txt", strings.NewReader("data-"+u.ID))
}
func (s *stubSource) MigrationNumber(context.Context) (int, error) { return 3, nil }

type stubThreads struct{}

func (stubThreads) BusyThreads(context.Context) ([]valueobject.BusyThread, error) { return nil, nil }

func newServer(t *testing.T) (*gin.Engine, *appbackup.App) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("TMPDIR", t.TempDir())
	app := appbackup.New(appbackup.Deps{
		Source: &stubSource{units: []drepo.BackupUnit{
			{ID: "file:a", Category: valueobject.BackupUploads, Size: 4},
		}},
		Threads: stubThreads{}, AppVersion: "test", Lifetime: context.Background(),
		Expiry: time.Minute,
	})
	r := gin.New()
	api := r.Group("/api")
	Register(api, Deps{Backup: app})
	return r, app
}

func do(t *testing.T, r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPreflightRoute(t *testing.T) {
	r, _ := newServer(t)

	w := do(t, r, "GET", "/api/backup/preflight", "")
	if w.Code != 400 {
		t.Fatalf("missing categories = %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "backup_no_categories") {
		t.Fatalf("body = %s", w.Body)
	}

	w = do(t, r, "GET", "/api/backup/preflight?categories=uploads,bogus", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_argument") {
		t.Fatalf("unknown = %d %s", w.Code, w.Body)
	}

	w = do(t, r, "GET", "/api/backup/preflight?categories=uploads,credentials", "")
	if w.Code != 200 {
		t.Fatalf("preflight = %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{`"whole":false`, `"includesCredentials":true`, `"category":"uploads"`, `"units":1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestStartAndProgressRoutes(t *testing.T) {
	r, app := newServer(t)

	w := do(t, r, "POST", "/api/backup", `{"categories":["uploads","uploads"]}`)
	if w.Code != 202 {
		t.Fatalf("start = %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"state":"running"`) {
		t.Fatalf("body = %s", w.Body)
	}

	// Progress eventually reports succeeded.
	deadline := time.Now().Add(5 * time.Second)
	for {
		w = do(t, r, "GET", "/api/backup", "")
		if strings.Contains(w.Body.String(), `"state":"succeeded"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never succeeded: %s", w.Body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(w.Body.String(), `"fileName":"nusashell-backup-`) ||
		!strings.Contains(w.Body.String(), `"sealed":false`) {
		t.Fatalf("progress body = %s", w.Body)
	}

	// Second start while ready is 409 backup_busy.
	w = do(t, r, "POST", "/api/backup", `{"categories":["uploads"]}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "backup_busy") {
		t.Fatalf("busy = %d %s", w.Code, w.Body)
	}

	// A scoped settings selection is a real export now — 202, and the
	// job it starts is discarded before the validation checks below.
	w = do(t, r, "DELETE", "/api/backup", "")
	if w.Code != 204 {
		t.Fatalf("delete = %d", w.Code)
	}
	w = do(t, r, "POST", "/api/backup", `{"categories":["settings"]}`)
	if w.Code != 202 {
		t.Fatalf("scoped settings = %d %s", w.Code, w.Body)
	}
	w = do(t, r, "DELETE", "/api/backup", "")
	if w.Code != 204 {
		t.Fatalf("delete = %d", w.Code)
	}
	w = do(t, r, "POST", "/api/backup", `{"categories":[]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "backup_no_categories") {
		t.Fatalf("empty = %d %s", w.Code, w.Body)
	}
	w = do(t, r, "POST", "/api/backup", `{"categories":["uploads"],"bogus":1}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_argument") {
		t.Fatalf("unknown field = %d %s", w.Code, w.Body)
	}
	_ = app
}

func TestDownloadRoute(t *testing.T) {
	r, _ := newServer(t)

	// Nothing ready yet.
	w := do(t, r, "GET", "/api/backup/download", "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "backup_not_ready") {
		t.Fatalf("not ready = %d %s", w.Code, w.Body)
	}

	if w := do(t, r, "POST", "/api/backup", `{"categories":["uploads"]}`); w.Code != 202 {
		t.Fatalf("start = %d", w.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		p := do(t, r, "GET", "/api/backup", "")
		if strings.Contains(p.Body.String(), `"state":"succeeded"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never succeeded")
		}
		time.Sleep(10 * time.Millisecond)
	}

	w = do(t, r, "GET", "/api/backup/download", "")
	if w.Code != 200 {
		t.Fatalf("download = %d %s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("content-type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="nusashell-backup-`) || !strings.HasSuffix(cd, `.zip"`) {
		t.Fatalf("content-disposition = %q", cd)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control = %q", w.Header().Get("Cache-Control"))
	}
	if w.Header().Get("Content-Length") != "" && w.Body.Len() == 0 {
		t.Fatal("empty body")
	}
	// Full delivery ran Done: state is idle and a second download is 409.
	p := do(t, r, "GET", "/api/backup", "")
	if !strings.Contains(p.Body.String(), `"state":"idle"`) {
		t.Fatalf("state after download = %s", p.Body)
	}
	w = do(t, r, "GET", "/api/backup/download", "")
	if w.Code != 409 {
		t.Fatalf("second download = %d", w.Code)
	}
}

// TestDownloadAbortReleases exercises the incomplete-download path: a
// partial read followed by Release keeps the archive downloadable.
func TestDownloadAbortReleases(t *testing.T) {
	_, app := newServer(t)
	if _, err := app.Start(appbackup.Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for app.Progress().State != appbackup.StateSucceeded && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if app.Progress().State != appbackup.StateSucceeded {
		t.Fatalf("state = %s", app.Progress().State)
	}

	d, err := app.Open()
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err := d.File.Read(buf); err != nil {
		t.Fatal(err)
	}
	d.Release()
	if app.Progress().State != appbackup.StateSucceeded {
		t.Fatalf("state after Release = %s", app.Progress().State)
	}
	if _, err := app.Open(); err != nil {
		t.Fatal("Open after Release failed")
	}
}

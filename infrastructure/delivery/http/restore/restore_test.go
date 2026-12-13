package restore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apprestore "github.com/jahrulnr/nusashell/application/restore"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

type fakeService struct {
	uploadIntake  apprestore.Intake
	uploadErr     error
	unlockIntake  apprestore.Intake
	unlockErr     error
	stateIntake   apprestore.Intake
	statePreview  *apprestore.Preview
	stateErr      error
	confirmReq    apprestore.ConfirmRequest
	confirmProg   apprestore.Progress
	confirmErr    error
	lastResult    *reporestore.ResultRecord
	lastResultErr error
	cleared       bool
	lastName      string
	lastPassword  string
	body          io.Reader
	discarded     bool
}

func (f *fakeService) Upload(_ context.Context, name string, body io.Reader) (apprestore.Intake, error) {
	f.lastName = name
	f.body = body
	return f.uploadIntake, f.uploadErr
}
func (f *fakeService) Unlock(_ context.Context, password string) (apprestore.Intake, error) {
	f.lastPassword = password
	return f.unlockIntake, f.unlockErr
}
func (f *fakeService) State(context.Context) (apprestore.Intake, *apprestore.Preview, error) {
	return f.stateIntake, f.statePreview, f.stateErr
}
func (f *fakeService) Discard() { f.discarded = true }
func (f *fakeService) Confirm(_ context.Context, req apprestore.ConfirmRequest) (apprestore.Progress, error) {
	f.confirmReq = req
	return f.confirmProg, f.confirmErr
}
func (f *fakeService) ConfirmProgress() apprestore.Progress { return f.confirmProg }
func (f *fakeService) LastResult() (*reporestore.ResultRecord, error) {
	return f.lastResult, f.lastResultErr
}
func (f *fakeService) ClearResult() error {
	f.cleared = true
	return nil
}

func newServer(svc Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	Register(api, Deps{Restore: svc})
	return r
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

func TestUploadRoute(t *testing.T) {
	svc := &fakeService{uploadIntake: apprestore.Intake{
		State: apprestore.StateLocked, Name: "b.nsbak", Size: 42, Sealed: true,
	}}
	r := newServer(svc)
	// raw octet-stream body, name via query
	req := httptest.NewRequest("POST", "/api/restore/upload?name=b.nsbak", strings.NewReader("SEALEDBYTES"))
	req.Header.Set("Content-Type", "application/octet-stream")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	var dto map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto["state"] != "locked" || dto["sealed"] != true || dto["name"] != "b.nsbak" || dto["size"] != float64(42) {
		t.Fatalf("dto = %v", dto)
	}
	if svc.lastName != "b.nsbak" {
		t.Fatalf("name = %q", svc.lastName)
	}
	// the handler must hand the raw body through, not a buffered copy
	if svc.body == nil {
		t.Fatal("body not passed through")
	}
}

func TestUploadProblems(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{apprestore.ErrStagingUnavailable, http.StatusConflict, "restore_unavailable"},
		{apprestore.ErrTooLarge, http.StatusRequestEntityTooLarge, "restore_too_large"},
		{errors.New("boom"), http.StatusInternalServerError, ""},
	} {
		svc := &fakeService{uploadErr: tc.err}
		w := do(t, newServer(svc), "POST", "/api/restore/upload?name=x", "data")
		if w.Code != tc.status {
			t.Fatalf("err %v: status = %d want %d (body %s)", tc.err, w.Code, tc.status, w.Body)
		}
		if tc.code != "" && !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("body missing %s: %s", tc.code, w.Body)
		}
	}
}

func TestUnlockRoute(t *testing.T) {
	svc := &fakeService{unlockIntake: apprestore.Intake{State: apprestore.StateReady, Name: "b.nsbak", Sealed: true}}
	r := newServer(svc)
	w := do(t, r, "POST", "/api/restore/unlock", `{"password":"pw"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	if svc.lastPassword != "pw" {
		t.Fatalf("password = %q", svc.lastPassword)
	}

	svc.unlockErr = apprestore.ErrWrongPassword
	w = do(t, r, "POST", "/api/restore/unlock", `{"password":"bad"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "restore_wrong_password") {
		t.Fatalf("wrong pw: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "bad") || strings.Contains(w.Body.String(), "pw") {
		t.Fatal("password echoed")
	}

	svc.unlockErr = apprestore.ErrNotLocked
	w = do(t, r, "POST", "/api/restore/unlock", `{"password":"x"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "restore_not_locked") {
		t.Fatalf("not locked: %d %s", w.Code, w.Body)
	}
}

func TestStateRoute(t *testing.T) {
	svc := &fakeService{
		stateIntake: apprestore.Intake{State: apprestore.StateReady, Name: "b.zip", Size: 10},
		statePreview: &apprestore.Preview{
			Archive: apprestore.ArchiveInfo{
				Name: "b.zip", Size: 9, Whole: true, HasOwnerPassword: true,
				Categories: []apprestore.CategoryCount{{Category: valueobject.BackupSettings, Files: 2, Bytes: 9}},
			},
			Modes:        []string{"replace", "extend"},
			MissingPaths: []string{"/missing"},
			Interrupted:  nil,
			Login:        apprestore.LoginPreview{Outcome: "kept", Message: "stay"},
			StagingPath:  "/tmp/staging",
			Threads: apprestore.ThreadsPreview{
				InArchive: 1, Current: 2, Added: 1,
				Overwritten: []valueobject.ThreadRef{{ID: "c1", Title: "T"}},
				Removed:     []valueobject.ThreadRef{{ID: "c2", Title: "U"}},
			},
		},
	}
	w := do(t, newServer(svc), "GET", "/api/restore", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var dto stateDTO
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Intake.State != "ready" || dto.Preview == nil {
		t.Fatalf("dto = %+v", dto)
	}
	if dto.Preview.Login.Outcome != "kept" || dto.Preview.Threads.Added != 1 ||
		dto.Preview.MissingPaths[0] != "/missing" || len(dto.Preview.Modes) != 2 {
		t.Fatalf("preview dto = %+v", dto.Preview)
	}
	// idle: preview must be null
	svc.statePreview = nil
	svc.stateIntake = apprestore.Intake{State: apprestore.StateIdle}
	w = do(t, newServer(svc), "GET", "/api/restore", "")
	var raw map[string]any
	json.Unmarshal(w.Body.Bytes(), &raw)
	if raw["preview"] != nil {
		t.Fatalf("idle preview = %v", raw["preview"])
	}
}

func TestDiscardRoute(t *testing.T) {
	svc := &fakeService{}
	w := do(t, newServer(svc), "DELETE", "/api/restore", "")
	if w.Code != http.StatusNoContent || !svc.discarded {
		t.Fatalf("status=%d discarded=%v", w.Code, svc.discarded)
	}
}

func TestConfirmRoutes(t *testing.T) {
	svc := &fakeService{confirmProg: apprestore.Progress{
		State: "running", Phase: apprestore.PhaseRestart, Restart: "service",
	}}
	r := newServer(svc)
	w := do(t, r, "POST", "/api/restore/confirm",
		`{"mode":"replace","categories":["settings","chats"],"restoreOwnerPassword":true}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("confirm status = %d body=%s", w.Code, w.Body)
	}
	if svc.confirmReq.Mode != "replace" || !svc.confirmReq.RestoreOwnerPassword ||
		len(svc.confirmReq.Categories) != 2 {
		t.Fatalf("confirmReq = %+v", svc.confirmReq)
	}
	var prog map[string]any
	json.Unmarshal(w.Body.Bytes(), &prog)
	if prog["state"] != "running" || prog["phase"] != string(apprestore.PhaseRestart) {
		t.Fatalf("progress dto = %v", prog)
	}

	w = do(t, r, "GET", "/api/restore/confirm", "")
	if w.Code != http.StatusOK {
		t.Fatalf("progress status = %d", w.Code)
	}

	// every typed failure maps to its problem code
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{apprestore.ErrBusy, http.StatusConflict, "restore_busy"},
		{apprestore.ErrNotReady, http.StatusConflict, "restore_not_ready"},
		{apprestore.ErrModeUnavailable, http.StatusBadRequest, "restore_mode_unavailable"},
		{apprestore.ErrInvalidChoice, http.StatusBadRequest, "restore_invalid_choice"},
	} {
		svc.confirmErr = tc.err
		w = do(t, r, "POST", "/api/restore/confirm", `{"mode":"replace"}`)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%v: %d %s", tc.err, w.Code, w.Body)
		}
	}
	svc.confirmErr = nil
}

func TestStateRouteIncludesResultAndConfirm(t *testing.T) {
	svc := &fakeService{
		stateIntake:   apprestore.Intake{State: apprestore.StateIdle},
		confirmProg:   apprestore.Progress{State: "succeeded", Phase: apprestore.PhaseRestart},
		lastResult:    &reporestore.ResultRecord{State: reporestore.ResultSucceeded, Login: "kept"},
		lastResultErr: nil,
	}
	w := do(t, newServer(svc), "GET", "/api/restore", "")
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	lr, ok := raw["lastResult"].(map[string]any)
	if !ok || lr["state"] != "succeeded" || lr["login"] != "kept" {
		t.Fatalf("lastResult = %v", raw["lastResult"])
	}
	cf, ok := raw["confirm"].(map[string]any)
	if !ok || cf["state"] != "succeeded" {
		t.Fatalf("confirm = %v", raw["confirm"])
	}

	svc.lastResult = nil
	w = do(t, newServer(svc), "GET", "/api/restore", "")
	json.Unmarshal(w.Body.Bytes(), &raw)
	if raw["lastResult"] != nil {
		t.Fatalf("absent result must be null, got %v", raw["lastResult"])
	}
}

func TestClearResultRoute(t *testing.T) {
	svc := &fakeService{}
	w := do(t, newServer(svc), "DELETE", "/api/restore/result", "")
	if w.Code != http.StatusNoContent || !svc.cleared {
		t.Fatalf("status=%d cleared=%v", w.Code, svc.cleared)
	}
}

// TestUploadMidStreamError proves the handler streams r.Body through —
// a body that dies mid-read surfaces as an upload error and the staging
// area is cleaned by the use case, not buffered by the handler.
func TestUploadMidStreamError(t *testing.T) {
	storage := t.TempDir()
	app := apprestore.New(apprestore.Deps{
		StorageDir:      storage,
		BinaryMigration: 100,
		Lifetime:        context.Background(),
	})
	r := newServer(app)

	pr, pw := io.Pipe()
	go func() {
		pw.Write([]byte("partial-bytes"))
		pw.CloseWithError(errors.New("client went away"))
	}()
	req := httptest.NewRequest("POST", "/api/restore/upload?name=big.bin", pr)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("mid-stream error answered 200: %s", w.Body)
	}
	// staging must not keep a partial intake
	if _, err := os.Stat(storage + ".restore-staging"); !os.IsNotExist(err) {
		// dir may exist empty only if Ensure ran; the intake file must be gone
		entries, _ := os.ReadDir(storage + ".restore-staging")
		for _, e := range entries {
			if e.Name() == "incoming.bin" {
				t.Fatal("partial incoming.bin survived mid-stream error")
			}
		}
	}
}

package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// fakeImportSurface records what the transport forwards and answers
// canned results; it proves the routes parse, gate, and project without
// needing a room store.

// testCredentials resolves bearer material the way the production seam
// does for these fixtures — the stored api key or oauth access token,
// never a refresh.
type testCredentials struct{}

func (testCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	if t, ok := c.OAuth(); ok {
		return appprovider.Bearer{Token: t.AccessToken, AccountID: t.Account.ID}, nil
	}
	return appprovider.Bearer{}, nil
}

type fakeImportSurface struct {
	preview     appconversation.ImportPreview
	result      appconversation.ImportResult
	err         error
	previewErr  error
	previewCall int
	importCall  int
	gotDoc      appconversation.ImportDocument
	gotState    string
	gotFP       appconversation.ImportHistoryFingerprint
}

func (f *fakeImportSurface) PreviewImport(_ context.Context, doc appconversation.ImportDocument, fp appconversation.ImportHistoryFingerprint) (appconversation.ImportPreview, error) {
	f.previewCall++
	f.gotDoc = doc
	f.gotFP = fp
	return f.preview, f.previewErr
}

func (f *fakeImportSurface) Import(_ context.Context, doc appconversation.ImportDocument, expectedState string, fp appconversation.ImportHistoryFingerprint) (appconversation.ImportResult, error) {
	f.importCall++
	f.gotDoc = doc
	f.gotState = expectedState
	f.gotFP = fp
	return f.result, f.err
}

// importRouter mounts the two routes the way Register does, with a
// shrinkable body cap for the limit tests.
func importRouter(svc ImportSurface, maxBytes int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	h := &importHandler{svc: svc, maxBytes: maxBytes}
	api.POST("/conversations/import/preview", h.preview)
	api.POST("/conversations/import", h.confirm)
	return r
}

func postImport(t *testing.T, r http.Handler, target string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func importProblemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p transport.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body: %v (%q)", err, rec.Body.String())
	}
	return p.Code
}

// importRequestDoc is a small valid export document for transport tests.
func importRequestDoc(t *testing.T) []byte {
	t.Helper()
	return importDoc(t, importTestTime, importConvDTO(), importMessages(t))
}

func TestImportPreviewRoute(t *testing.T) {
	fake := &fakeImportSurface{preview: appconversation.ImportPreview{
		ID: "c_import1", State: "appstate", MessageCount: 2,
		Renames: []appconversation.ImportRename{}, Fallbacks: []appconversation.ImportFallback{},
		Warnings: []string{},
	}}
	r := importRouter(fake, importBodyLimit)
	body := importRequestDoc(t)
	rec := postImport(t, r, "/api/conversations/import/preview", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	sum := sha256.Sum256(body)
	wantState := "appstate." + hex.EncodeToString(sum[:])
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.State != wantState {
		t.Fatalf("state = %q, want %q", prev.State, wantState)
	}
	if fake.previewCall != 1 || fake.importCall != 0 {
		t.Fatalf("calls preview=%d import=%d", fake.previewCall, fake.importCall)
	}
	if fake.gotDoc.ID != "c_import1" || len(fake.gotDoc.Messages) != 2 {
		t.Fatalf("doc = %+v", fake.gotDoc)
	}
	if fake.gotFP == nil {
		t.Fatal("fingerprint not supplied")
	}
}

func TestImportConfirmRoute(t *testing.T) {
	fake := &fakeImportSurface{
		preview: appconversation.ImportPreview{ID: "c_import1", State: "appstate123"},
		result: appconversation.ImportResult{ImportPreview: appconversation.ImportPreview{
			ID: "c_import1", State: "appstate456", NoOp: true,
		}},
	}
	r := importRouter(fake, importBodyLimit)
	body := importRequestDoc(t)

	// Preview to mint the real token.
	rec := postImport(t, r, "/api/conversations/import/preview", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d", rec.Code)
	}
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}

	rec = postImport(t, r, "/api/conversations/import", body,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	sum := sha256.Sum256(body)
	wantState := "appstate456." + hex.EncodeToString(sum[:])
	var res appconversation.ImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.State != wantState {
		t.Fatalf("state = %q, want %q", res.State, wantState)
	}
	if !res.NoOp {
		t.Fatal("noOp not carried through")
	}
	if fake.gotState != "appstate123" {
		t.Fatalf("expectedState = %q, want the bare application state", fake.gotState)
	}
}

func TestImportConfirmIfMatch(t *testing.T) {
	fake := &fakeImportSurface{preview: appconversation.ImportPreview{State: "s"}}
	r := importRouter(fake, importBodyLimit)
	body := importRequestDoc(t)

	if rec := postImport(t, r, "/api/conversations/import", body, nil); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("missing If-Match status = %d", rec.Code)
	} else if code := importProblemCode(t, rec); code != "conversation_import_preview_required" {
		t.Fatalf("code = %q", code)
	}

	for _, h := range []string{`*`, `W/"abc.def"`, `"a", "b"`, `abc.def`, `"unclosed`, `""`} {
		rec := postImport(t, r, "/api/conversations/import", body, map[string]string{"If-Match": h})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("If-Match %q status = %d", h, rec.Code)
		}
		if code := importProblemCode(t, rec); code != "conversation_import_bad_state" {
			t.Fatalf("If-Match %q code = %q", h, code)
		}
	}
	// Well-formed quote, malformed token payloads.
	for _, tok := range []string{"nodot", "app.nothex!!", "." + strings.Repeat("a", 64), "app." + strings.Repeat("g", 64)} {
		rec := postImport(t, r, "/api/conversations/import", body, map[string]string{"If-Match": `"` + tok + `"`})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("token %q status = %d", tok, rec.Code)
		}
		if code := importProblemCode(t, rec); code != "conversation_import_bad_state" {
			t.Fatalf("token %q code = %q", tok, code)
		}
	}
	if fake.importCall != 0 {
		t.Fatal("application called despite refused If-Match")
	}
}

func TestImportConfirmStaleBytes(t *testing.T) {
	fake := &fakeImportSurface{preview: appconversation.ImportPreview{State: "s"}}
	r := importRouter(fake, importBodyLimit)
	bodyA := importRequestDoc(t)

	rec := postImport(t, r, "/api/conversations/import/preview", bodyA, nil)
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}

	// Same token, different bytes — even one trailing space changes it.
	bodyB := append(append([]byte{}, bodyA...), ' ')
	rec = postImport(t, r, "/api/conversations/import", bodyB,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if code := importProblemCode(t, rec); code != "conversation_import_stale" {
		t.Fatalf("code = %q", code)
	}
	if fake.importCall != 0 {
		t.Fatal("application called on stale bytes")
	}
}

func TestImportRouteRejects(t *testing.T) {
	fake := &fakeImportSurface{}
	good := importRequestDoc(t)
	r := importRouter(fake, int64(len(good)))

	// Wrong content type.
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/import/preview", bytes.NewReader(good))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("content-type status = %d", rec.Code)
	}
	// application/json with parameters is accepted.
	req = httptest.NewRequest(http.MethodPost, "/api/conversations/import/preview", bytes.NewReader(good))
	req.Header.Set("Content-Type", `application/json; charset=utf-8`)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("parameterized content-type status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Content-Length precheck fires before any read.
	req = httptest.NewRequest(http.MethodPost, "/api/conversations/import/preview", bytes.NewReader(good))
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(good)) + 1
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d", rec.Code)
	}

	// Mid-decode overflow: valid prefix, then bytes past the cap.
	padded := append(append([]byte{}, good...), bytes.Repeat([]byte(" "), 600)...)
	rec = postImport(t, r, "/api/conversations/import/preview", padded, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("mid-body oversize status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Invalid document and trailing data are 400s naming the problem.
	big := importRouter(fake, importBodyLimit)
	rec = postImport(t, big, "/api/conversations/import/preview", []byte(`{"exportedAt":`), nil)
	if rec.Code != http.StatusBadRequest || importProblemCode(t, rec) != "conversation_import_invalid_document" {
		t.Fatalf("invalid doc status = %d code = %q", rec.Code, importProblemCode(t, rec))
	}
	two := append(append([]byte{}, good...), '\n')
	two = append(two, good...)
	rec = postImport(t, big, "/api/conversations/import/preview", two, nil)
	if rec.Code != http.StatusBadRequest || importProblemCode(t, rec) != "conversation_import_invalid_document" {
		t.Fatalf("jsonl status = %d code = %q", rec.Code, importProblemCode(t, rec))
	}
}

func TestImportRouteAppError(t *testing.T) {
	fake := &fakeImportSurface{
		previewErr: apperror.NewCoded(409, "conversation_import_busy",
			"the room is busy; wait for its turn to finish", nil),
		err: apperror.NewCoded(409, "conversation_import_busy",
			"the room is busy; wait for its turn to finish", nil),
	}
	r := importRouter(fake, importBodyLimit)
	body := importRequestDoc(t)

	rec := postImport(t, r, "/api/conversations/import/preview", body, nil)
	if rec.Code != http.StatusConflict || importProblemCode(t, rec) != "conversation_import_busy" {
		t.Fatalf("preview error status = %d code = %q", rec.Code, importProblemCode(t, rec))
	}

	// The coded app refusal reaches the confirm unchanged — the token's
	// byte digest must match this body to get past the stale check.
	sum := sha256.Sum256(body)
	rec = postImport(t, r, "/api/conversations/import", body,
		map[string]string{"If-Match": `"s.` + hex.EncodeToString(sum[:]) + `"`})
	if rec.Code != http.StatusConflict || importProblemCode(t, rec) != "conversation_import_busy" {
		t.Fatalf("confirm error status = %d code = %q", rec.Code, importProblemCode(t, rec))
	}
}

func TestFingerprintImportHistory(t *testing.T) {
	build := func(zone *time.Location, content string) entity.Message {
		m, err := entity.NewMessage(enum.RoleUser, content)
		if err != nil {
			t.Fatal(err)
		}
		m.SetID("m1")
		m.SetCreatedAt(time.Date(2026, 1, 2, 10, 0, 0, 0, zone))
		return m
	}
	plus7 := time.FixedZone("UTC+7", 7*3600)
	a := build(plus7, "same instant, different zone") // 10:00+07:00 == 03:00Z
	b2, err := entity.NewMessage(enum.RoleUser, "same instant, different zone")
	if err != nil {
		t.Fatal(err)
	}
	b2.SetID("m1")
	b2.SetCreatedAt(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))

	fa, err := fingerprintImportHistory([]entity.Message{a})
	if err != nil {
		t.Fatal(err)
	}
	fb, err := fingerprintImportHistory([]entity.Message{b2})
	if err != nil {
		t.Fatal(err)
	}
	if fa != fb {
		t.Fatal("same instant in different zones must fingerprint equal")
	}

	other, err := entity.NewMessage(enum.RoleUser, "different content")
	if err != nil {
		t.Fatal(err)
	}
	other.SetID("m1")
	other.SetCreatedAt(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))
	fc, err := fingerprintImportHistory([]entity.Message{other})
	if err != nil {
		t.Fatal(err)
	}
	if fa == fc {
		t.Fatal("different content must fingerprint differently")
	}
}

// importAppRoute mounts the routes over a real conversation app backed by
// scratch repositories — the roundtrip exercises decode, plan, reserve,
// publish, and projection together.
func importAppRoute(t *testing.T) (*gin.Engine, *repoconversation.ConversationRepository) {
	t.Helper()
	repo := repoconversation.NewConversationRepository(t.TempDir())
	envs := map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
	}}
	app := appconversation.New(repo, repoprovider.NewProviderRepository(t.TempDir(), nil),
		envs, config.NewConfig(), nil, "", nil, nil, appconversation.WithCredentials(testCredentials{}))
	r := gin.New()
	registerImport(r.Group("/api"), app)
	return r, repo
}

// seedImportRoom stores one harness room with a short thread and answers
// its export-shaped document.
func seedImportRoom(t *testing.T, repo *repoconversation.ConversationRepository, id string) []byte {
	t.Helper()
	ctx := context.Background()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "hello there")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "hi!")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	conv.Append(reply)
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if _, err := repo.AppendMessage(ctx, id, m); err != nil {
			t.Fatal(err)
		}
	}
	info, err := repo.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := repo.LoadAt(ctx, id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	dtos := make([]messageDTO, 0, len(msgs))
	for _, m := range msgs {
		dtos = append(dtos, toMessage(m, nil))
	}
	convDTO := conversationDTO{
		ID:          info.ID,
		Title:       info.Title,
		Label:       info.Label,
		ProviderID:  info.ProviderID,
		ModelID:     info.ModelID,
		ProjectID:   info.ProjectID,
		Pinned:      info.Pinned,
		Routing:     info.Routing,
		Environment: info.Environment,
		Runtime:     info.Runtime,
		Workspace:   info.Workspace,
		Usage:       transport.MarshalUsage(info.Usage),
		CreatedAt:   info.CreatedAt,
		UpdatedAt:   info.UpdatedAt,
	}
	return importDoc(t, time.Now(), convDTO, dtos)
}

func TestImportRoundTripNoOp(t *testing.T) {
	r, repo := importAppRoute(t)
	ctx := context.Background()
	body := seedImportRoom(t, repo, "c1")
	infoBefore, err := repo.Info(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}

	// Preview plans without writing.
	rec := postImport(t, r, "/api/conversations/import/preview", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body %s", rec.Code, rec.Body.String())
	}
	if _, err := repo.Info(ctx, "c_new"); err == nil {
		t.Fatal("preview wrote a room")
	}

	// Confirm the identical document: a no-op keeps the generation.
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if !prev.NoOp || !prev.Existing {
		t.Fatalf("preview = %+v, want an existing no-op", prev)
	}
	rec = postImport(t, r, "/api/conversations/import", body,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res appconversation.ImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.NoOp || res.Overwritten {
		t.Fatalf("result = %+v, want noOp without overwrite", res)
	}
	infoAfter, err := repo.Info(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if infoAfter.Generation != infoBefore.Generation {
		t.Fatal("no-op rewrote the room generation")
	}
}

func TestImportRoundTripCreate(t *testing.T) {
	r, repo := importAppRoute(t)
	ctx := context.Background()
	body := seedImportRoom(t, repo, "c_seed")

	// A document for a room that does not exist yet.
	var doc struct {
		ExportedAt   time.Time       `json:"exportedAt"`
		Conversation conversationDTO `json:"conversation"`
		Messages     []messageDTO    `json:"messages"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Conversation.ID = "c_fresh"
	doc.Conversation.CreatedAt = time.Now().Add(-time.Hour)
	doc.Conversation.UpdatedAt = time.Now()
	fresh, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	rec := postImport(t, r, "/api/conversations/import/preview", fresh, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body %s", rec.Code, rec.Body.String())
	}
	if _, err := repo.Info(ctx, "c_fresh"); err == nil {
		t.Fatal("preview wrote the new room")
	}
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.Existing || prev.WillOverwrite {
		t.Fatalf("preview = %+v, want a create", prev)
	}

	rec = postImport(t, r, "/api/conversations/import", fresh,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res appconversation.ImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Existing || !res.Overwritten && res.NoOp {
		t.Fatalf("result = %+v, want a created room", res)
	}
	info, err := repo.Info(ctx, "c_fresh")
	if err != nil {
		t.Fatalf("created room missing: %v", err)
	}
	if info.ID != "c_fresh" || info.MessageCount != 2 {
		t.Fatalf("info = %+v", info)
	}
}

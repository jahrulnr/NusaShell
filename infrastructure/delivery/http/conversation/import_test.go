package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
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
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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
	agent, session string
	caughtUp       []string
	preview        appconversation.ImportPreview
	result         appconversation.ImportResult
	err            error
	previewErr     error
	previewCall    int
	importCall     int
	gotDoc         appconversation.ImportDocument
	gotState       string
}

func (f *fakeImportSurface) CatchUp(_ context.Context, convID string, again bool) (appconversation.CatchUpView, error) {
	f.caughtUp = append(f.caughtUp, fmt.Sprint(convID, again))
	return appconversation.CatchUpView{State: "added", Messages: 2}, nil
}

func (f *fakeImportSurface) PreviewImport(_ context.Context, doc appconversation.ImportDocument) (appconversation.ImportPreview, error) {
	f.previewCall++
	f.gotDoc = doc
	return f.preview, f.previewErr
}

func (f *fakeImportSurface) Import(_ context.Context, doc appconversation.ImportDocument, expectedState string) (appconversation.ImportResult, error) {
	f.importCall++
	f.gotDoc = doc
	f.gotState = expectedState
	return f.result, f.err
}

func (f *fakeImportSurface) AgentSessions(_ context.Context, agentID string) (appconversation.AgentSessionsView, error) {
	f.agent = agentID
	return appconversation.AgentSessionsView{Supported: true, Sessions: []appconversation.AgentSessionView{{ID: "s/1", Title: "One"}}}, nil
}

func (f *fakeImportSurface) ImportAgentSession(_ context.Context, agentID, sessionID string) (appconversation.SessionImport, error) {
	f.agent, f.session = agentID, sessionID
	return appconversation.SessionImport{ID: "c_1", Title: "One", MessageCount: 2}, nil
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

// importRatings is the rating store the app takes: one room's ratings in
// memory, keyed by message id. The export reads it, so the document a test
// previews carries a feedback object the import never restores.
type importRatings struct {
	byConv map[string]map[string]valueobject.MessageFeedback
}

func newImportRatings() *importRatings {
	return &importRatings{byConv: map[string]map[string]valueobject.MessageFeedback{}}
}

func (r *importRatings) Set(_ context.Context, key drepo.MessageFeedbackKey, fb valueobject.MessageFeedback) error {
	if r.byConv[key.ConversationID] == nil {
		r.byConv[key.ConversationID] = map[string]valueobject.MessageFeedback{}
	}
	r.byConv[key.ConversationID][key.MessageID] = fb
	return nil
}

func (r *importRatings) Get(_ context.Context, key drepo.MessageFeedbackKey) (valueobject.MessageFeedback, error) {
	fb, ok := r.byConv[key.ConversationID][key.MessageID]
	if !ok {
		return valueobject.MessageFeedback{}, drepo.ErrMessageFeedbackNotFound
	}
	return fb, nil
}

func (r *importRatings) Delete(_ context.Context, key drepo.MessageFeedbackKey) error {
	delete(r.byConv[key.ConversationID], key.MessageID)
	return nil
}

func (r *importRatings) ForConversation(_ context.Context, id string) (map[string]valueobject.MessageFeedback, error) {
	out := map[string]valueobject.MessageFeedback{}
	maps.Copy(out, r.byConv[id])
	return out, nil
}

func (r *importRatings) DeleteConversation(_ context.Context, id string) (int64, error) {
	n := int64(len(r.byConv[id]))
	delete(r.byConv, id)
	return n, nil
}

func (r *importRatings) Pending(context.Context, int) ([]drepo.MessageFeedbackRow, error) {
	return nil, nil
}

func (r *importRatings) MarkProcessed(context.Context, []drepo.MessageFeedbackKey, time.Time) error {
	return nil
}

// importAppRoute mounts the read and import routes over a real conversation
// app backed by scratch repositories — the roundtrip exercises decode, plan,
// reserve, publish, and projection together, and the export route the
// document comes from.
func importAppRoute(t *testing.T) (*gin.Engine, *repoconversation.ConversationRepository, *appconversation.ConversationApp) {
	t.Helper()
	repo := repoconversation.NewConversationRepository(t.TempDir())
	envs := map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
	}}
	app := appconversation.New(repo, repoprovider.NewProviderRepository(t.TempDir(), nil),
		envs, config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(testCredentials{}),
		appconversation.WithMessageFeedbacks(newImportRatings()))
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: app, Imports: app})
	return r, repo, app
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
	r, repo, _ := importAppRoute(t)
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
	r, repo, _ := importAppRoute(t)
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

// exportImportDoc downloads one room's export through the route the client
// uses, answering the exact bytes it served.
func exportImportDoc(t *testing.T, r *gin.Engine, id string) []byte {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/conversations/"+id+"/export", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d, body %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes()
}

// seedHistoryRoom stores one harness room whose history holds everything the
// read projection adds to a line: a rated assistant reply with a tool call
// and its output, and a user line with an attachment and a reference.
func seedHistoryRoom(t *testing.T, r *gin.Engine, repo *repoconversation.ConversationRepository, app *appconversation.ConversationApp, id string) []byte {
	t.Helper()
	ctx := context.Background()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "look at a.png now")
	if err != nil {
		t.Fatal(err)
	}
	att, err := valueobject.NewAttachment("https://example.com/a.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	att.SetName("a.png")
	user.AddAttachment(att)
	ref, err := valueobject.NewReference("file", "/w/a.png", "a.png", "", 8, 13)
	if err != nil {
		t.Fatal(err)
	}
	if err := user.SetReferences([]valueobject.Reference{ref}); err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "I read the file")
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("call_1", "read_file", `{"path":"/w/a.png"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetCallAt(time.Now().Add(-time.Minute))
	call.SetStoredOutput("png bytes", "")
	if err := reply.AddToolCall(call); err != nil {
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
	if _, err := app.RateMessage(ctx, id, reply.ID(), "like", "read the file I asked for"); err != nil {
		t.Fatalf("rate the reply: %v", err)
	}
	return exportImportDoc(t, r, id)
}

// The export of a room with a rating, a tool call with its output, an
// attachment, and a reference imports back as a no-op: what the response
// projection adds takes no part in equality. One changed word is a real
// difference and plans a write.
func TestImportRoundTripKeepsDerivedProjectionOutOfEquality(t *testing.T) {
	r, repo, app := importAppRoute(t)
	body := seedHistoryRoom(t, r, repo, app, "c_hist")

	// The document the export serves carries the derived fields.
	var doc struct {
		Messages []struct {
			Role     string `json:"role"`
			Content  string `json:"content"`
			Editable *bool  `json:"editable"`
			Feedback *struct {
				Verdict string `json:"verdict"`
			} `json:"feedback"`
			ToolCalls []struct {
				Description string  `json:"description"`
				Status      string  `json:"status"`
				Output      *string `json:"output"`
			} `json:"toolCalls"`
			Attachments []struct {
				Name string `json:"name"`
			} `json:"attachments"`
			References []struct {
				Label string `json:"label"`
			} `json:"references"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	rated, activity, toolOutput, attachment, reference, editable := false, false, false, false, false, false
	for _, m := range doc.Messages {
		if m.Role == "user" && m.Editable != nil && *m.Editable {
			editable = true
		}
		if m.Feedback != nil && m.Feedback.Verdict == "like" {
			rated = true
		}
		for _, tc := range m.ToolCalls {
			if tc.Description != "" {
				activity = true
			}
			if tc.Status == "completed" && tc.Output != nil && *tc.Output == "png bytes" {
				toolOutput = true
			}
		}
		for _, a := range m.Attachments {
			if a.Name == "a.png" {
				attachment = true
			}
		}
		for _, ref := range m.References {
			if ref.Label == "a.png" {
				reference = true
			}
		}
	}
	for name, ok := range map[string]bool{
		"rated reply": rated, "tool call activity line": activity, "tool call output": toolOutput,
		"attachment": attachment, "reference": reference, "editable owner line": editable,
	} {
		if !ok {
			t.Fatalf("fixture: the export carries no %s", name)
		}
	}

	// Preview: the room is what the document says — a no-op.
	rec := postImport(t, r, "/api/conversations/import/preview", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body %s", rec.Code, rec.Body.String())
	}
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if !prev.Existing || !prev.NoOp || prev.WillOverwrite {
		t.Fatalf("preview = %+v, want an existing no-op", prev)
	}

	// Confirm: nothing is replaced.
	rec = postImport(t, r, "/api/conversations/import", body,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res appconversation.ImportResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Overwritten || !res.NoOp {
		t.Fatalf("result = %+v, want noOp without overwrite", res)
	}

	// One changed word in the reply is a real difference.
	var edited map[string]any
	if err := json.Unmarshal(body, &edited); err != nil {
		t.Fatal(err)
	}
	changed := false
	for _, raw := range edited["messages"].([]any) {
		m := raw.(map[string]any)
		if m["role"] == enum.RoleAssistant.String() {
			m["content"] = "I read the file again"
			changed = true
		}
	}
	if !changed {
		t.Fatal("fixture: no assistant message to change")
	}
	editedBody, err := json.Marshal(edited)
	if err != nil {
		t.Fatal(err)
	}
	rec = postImport(t, r, "/api/conversations/import/preview", editedBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("edited preview status = %d, body %s", rec.Code, rec.Body.String())
	}
	var editedPrev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &editedPrev); err != nil {
		t.Fatal(err)
	}
	if editedPrev.NoOp || !editedPrev.WillOverwrite {
		t.Fatalf("edited preview = %+v, want a planned write", editedPrev)
	}
}

// The export carries editable; the import decoder accepts the key and the
// import ignores it, so a WhatsApp line that claims editable: true reads back
// without the key while the owner line keeps its own.
func TestImportIgnoresEditableInTheDocument(t *testing.T) {
	r, repo, _ := importAppRoute(t)
	body := seedImportRoom(t, repo, "c_ed_src")

	var doc struct {
		ExportedAt   time.Time        `json:"exportedAt"`
		Conversation map[string]any   `json:"conversation"`
		Messages     []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	ownerEditable := false
	for _, m := range doc.Messages {
		if m["role"] == "user" && m["chat"] == nil {
			if v, _ := m["editable"].(bool); v {
				ownerEditable = true
			}
		}
	}
	if !ownerEditable {
		t.Fatal("fixture: the export's owner line carries no editable")
	}

	doc.Conversation["id"] = "c_ed_new"
	doc.Conversation["label"] = "ednew"
	doc.Messages = append(doc.Messages, map[string]any{
		"id": "m_chat", "role": "user", "content": "ship it",
		"createdAt": doc.Conversation["createdAt"],
		"userType":  "origin",
		"chat":      map[string]any{"channel": "whatsapp", "sender": "Ana", "owner": false, "quote": "", "lost": 0},
		"editable":  true,
	})
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	rec := postImport(t, r, "/api/conversations/import/preview", raw, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body %s", rec.Code, rec.Body.String())
	}
	var prev appconversation.ImportPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.Existing || prev.NoOp {
		t.Fatalf("preview = %+v, want a new room", prev)
	}
	rec = postImport(t, r, "/api/conversations/import", raw,
		map[string]string{"If-Match": `"` + prev.State + `"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Reading the room back: the domain answers editable, never the document.
	req := httptest.NewRequest(http.MethodGet, "/api/conversations/c_ed_new/messages", nil)
	list := httptest.NewRecorder()
	r.ServeHTTP(list, req)
	if list.Code != http.StatusOK {
		t.Fatalf("messages status = %d, body %s", list.Code, list.Body.String())
	}
	var page struct {
		Messages []struct {
			ID       string `json:"id"`
			Role     string `json:"role"`
			Editable *bool  `json:"editable"`
			Chat     *struct {
				Channel string `json:"channel"`
			} `json:"chat"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	sawChat, sawOwner := false, false
	for _, m := range page.Messages {
		if m.ID == "m_chat" {
			sawChat = true
			if m.Chat == nil || m.Chat.Channel != "whatsapp" {
				t.Fatalf("imported chat line lost its chat record: %+v", m)
			}
			if m.Editable != nil {
				t.Fatalf("imported WhatsApp line carries editable = %v, want the key absent", *m.Editable)
			}
		}
		if m.Role == "user" && m.ID != "m_chat" && m.Chat == nil && m.Editable != nil && *m.Editable {
			sawOwner = true
		}
	}
	if !sawChat {
		t.Fatal("the imported WhatsApp line is missing from the room")
	}
	if !sawOwner {
		t.Fatal("the imported owner line lost its editable answer")
	}
}

func TestAgentSessionRoutes(t *testing.T) {
	fake := &fakeImportSurface{}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerImport(router.Group("/api"), fake)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := call("GET", "/api/agents/codex/sessions", ""); rec.Code != 200 || fake.agent != "codex" ||
		!strings.Contains(rec.Body.String(), `"sessions":[{"id":"s/1","title":"One","folder":"","updatedAt":null}]`) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/agents/codex/sessions/import", `{"sessionId":"s/1"}`); rec.Code != 201 || fake.session != "s/1" ||
		rec.Body.String() != `{"id":"c_1","title":"One","messageCount":2}` {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/agents/codex/sessions/import", `{}`); rec.Code != 400 {
		t.Fatalf("an import without a session answered %d", rec.Code)
	}
	if rec := call("POST", "/api/conversations/c_1/catch-up", `{}`); rec.Code != 200 || rec.Body.String() != `{"state":"added","messages":2,"results":0}` {
		t.Fatalf("catch up = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/conversations/c_1/catch-up", `{"again":true}`); rec.Code != 200 || strings.Join(fake.caughtUp, ",") != "c_1false,c_1true" {
		t.Fatalf("catch up again = %d, asked %v", rec.Code, fake.caughtUp)
	}
}

package conversation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeInputs is the InputSurface double: canned open records plus the
// recall/resume calls the routes must deliver.
type fakeInputs struct {
	open   []entity.AcceptedInput
	err    error
	recall []string
	resume []string
	// queue answers QueueInput: position, created, err — the 201/200/4xx
	// matrix POST /inputs must render.
	queuePos     int
	queueCreated bool
	queueErr     error
	queued       []string
	// restore answers InputRestore; nil returns an empty restorable.
	restoreFn func(context.Context, string, appjob.InputDoc) (*appconversation.StoredInput, error)
}

func (f *fakeInputs) AcceptedInputs(context.Context, string) ([]entity.AcceptedInput, error) {
	return f.open, f.err
}
func (f *fakeInputs) RecallAcceptedInput(_ context.Context, convID, inputID string) error {
	f.recall = append(f.recall, convID+"/"+inputID)
	return f.err
}
func (f *fakeInputs) ResumeAcceptedInput(_ context.Context, convID, inputID string) error {
	f.resume = append(f.resume, convID+"/"+inputID)
	return f.err
}
func (f *fakeInputs) InputQueueProjection(_ context.Context, _ string) (appconversation.InputQueueState, error) {
	var out appconversation.InputQueueState
	for _, rec := range f.open {
		switch rec.Status() {
		case enum.InputStatusWaiting:
			out.Waiting++
		case enum.InputStatusHeld:
			if out.Held == nil {
				held := rec
				out.Held = &held
			}
		}
	}
	return out, f.err
}
func (f *fakeInputs) QueueInput(_ context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions, inputID string) (int, bool, error) {
	f.queued = append(f.queued, convID+"/"+inputID+"/"+text)
	return f.queuePos, f.queueCreated, f.queueErr
}
func (f *fakeInputs) Uploaded(context.Context, []string) ([]valueobject.Attachment, error) {
	return nil, nil
}
func (f *fakeInputs) Annotated(context.Context, string, []appconversation.AnnotationInput) ([]valueobject.Annotation, []valueobject.Attachment, error) {
	return nil, nil, nil
}
func (f *fakeInputs) Recorded(context.Context, string, string) (*valueobject.RecordingRef, error) {
	return nil, nil
}
func (f *fakeInputs) InputRestore(ctx context.Context, convID string, doc appjob.InputDoc) (*appconversation.StoredInput, error) {
	if f.restoreFn != nil {
		return f.restoreFn(ctx, convID, doc)
	}
	return &appconversation.StoredInput{}, nil
}

func testInput(t *testing.T, inputID, text string, held bool) entity.AcceptedInput {
	t.Helper()
	rec, err := entity.NewAcceptedInput(inputID, "c_q", "gen1", "app", "", text, `{"kind":"send"}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if held {
		if err := rec.Hold(time.Now(), enum.InputHoldReasonAged); err != nil {
			t.Fatal(err)
		}
	}
	return rec
}

// The queue routes answer the durable acceptance surface: list projects
// the open records, recall and resume reach the use case by name, and a
// use-case conflict maps to 409.
func TestAcceptedInputRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	inputs := &fakeInputs{open: []entity.AcceptedInput{
		testInput(t, "in_wait1", "first words", false),
		testInput(t, "in_held1", "held words", true),
	}}
	r := gin.New()
	Register(r.Group("/api"), Deps{Inputs: inputs})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/c_q/inputs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 2 {
		t.Fatalf("inputs = %s", rec.Body.String())
	}
	if body.Data[0]["inputId"] != "in_wait1" || body.Data[0]["status"] != "waiting" || body.Data[0]["text"] != "first words" {
		t.Fatalf("first input = %v", body.Data[0])
	}
	if body.Data[1]["status"] != "held" || body.Data[1]["heldAt"] == nil {
		t.Fatalf("held input = %v", body.Data[1])
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/c_q/inputs/in_wait1/recall", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("recall = %d %s", rec.Code, rec.Body.String())
	}
	if len(inputs.recall) != 1 || inputs.recall[0] != "c_q/in_wait1" {
		t.Fatalf("recall calls = %v", inputs.recall)
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/c_q/inputs/in_held1/resume", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body.String())
	}
	if len(inputs.resume) != 1 || inputs.resume[0] != "c_q/in_held1" {
		t.Fatalf("resume calls = %v", inputs.resume)
	}

	inputs.err = apperror.New(409, "accepted input already consumed", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/c_q/inputs/in_wait1/recall", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("consumed recall = %d, want 409", rec.Code)
	}
}

// The room projection carries the queue state phase 2 needs: the waiting
// count and the held head, on detail and on list rows alike.
func TestRoomProjectionCarriesInputQueueState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	room := &liveRoom{info: drepo.ConversationInfo{ID: "c_q"}}
	inputs := &fakeInputs{open: []entity.AcceptedInput{
		testInput(t, "in_wait1", "first words", false),
		testInput(t, "in_wait2", "second words", false),
		testInput(t, "in_held1", "held words", true),
	}}
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room, Inputs: inputs})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/c_q", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail = %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Inputs struct {
			Waiting int `json:"waiting"`
			Held    *struct {
				InputID string `json:"inputId"`
				Status  string `json:"status"`
			} `json:"held"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Inputs.Waiting != 2 {
		t.Fatalf("waiting = %d, want 2", detail.Inputs.Waiting)
	}
	if detail.Inputs.Held == nil || detail.Inputs.Held.InputID != "in_held1" || detail.Inputs.Held.Status != "held" {
		t.Fatalf("held = %+v", detail.Inputs.Held)
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rows := listRowsByID(t, rec)
	row := rows["c_q"]
	var rowInputs struct {
		Waiting int `json:"waiting"`
	}
	if err := json.Unmarshal(row["inputs"], &rowInputs); err != nil {
		t.Fatalf("list row inputs = %v", row["inputs"])
	}
	if rowInputs.Waiting != 2 {
		t.Fatalf("list waiting = %d, want 2", rowInputs.Waiting)
	}
}

// POST /inputs answers the acceptance contract: 201 on a new record, 200
// on an idempotent retry, and the use case's own 409/429/410 pass through.
func TestQueueInputRouteStatuses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	post := func(t *testing.T, inputs *fakeInputs, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := gin.New()
		Register(r.Group("/api"), Deps{Inputs: inputs})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/c_q/inputs", strings.NewReader(body)))
		return rec
	}
	body := `{"content":"queued words","inputId":"in_client1"}`

	inputs := &fakeInputs{queuePos: 3, queueCreated: true}
	rec := post(t, inputs, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("new acceptance = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var out struct {
		Data struct {
			InputID  string `json:"inputId"`
			Position int    `json:"position"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.InputID != "in_client1" || out.Data.Position != 3 {
		t.Fatalf("answer = %+v", out.Data)
	}
	if len(inputs.queued) != 1 || inputs.queued[0] != "c_q/in_client1/queued words" {
		t.Fatalf("QueueInput calls = %v", inputs.queued)
	}

	inputs = &fakeInputs{queuePos: 1, queueCreated: false}
	rec = post(t, inputs, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("dedupe = %d %s, want 200", rec.Code, rec.Body.String())
	}

	inputs = &fakeInputs{queueErr: apperror.New(409, "accepted input conflicts with a different payload", nil)}
	rec = post(t, inputs, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict = %d, want 409", rec.Code)
	}

	inputs = &fakeInputs{queueErr: apperror.New(429, "accepted input queue full", nil)}
	rec = post(t, inputs, body)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("queue full = %d, want 429", rec.Code)
	}

	inputs = &fakeInputs{queueErr: apperror.NewNotFoundError("conversation c_q", nil)}
	rec = post(t, inputs, body)
	if rec.Code != http.StatusGone {
		t.Fatalf("deleted room = %d, want 410", rec.Code)
	}

	inputs = &fakeInputs{}
	rec = post(t, inputs, `{"content":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing inputId = %d, want 400", rec.Code)
	}
}

// A browser_tab reference's url rides the queue payload; a url on any
// other kind is a 400 before the use case is asked.
func TestQueueInputBrowserTabReference(t *testing.T) {
	gin.SetMode(gin.TestMode)
	post := func(t *testing.T, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := gin.New()
		Register(r.Group("/api"), Deps{Inputs: &fakeInputs{queuePos: 1, queueCreated: true}})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/c_q/inputs", strings.NewReader(body)))
		return rec
	}
	rec := post(t, `{"content":"summarize this tab","inputId":"in_tab1","references":[{"kind":"browser_tab","id":"t2","label":"this tab","url":"https://tab.example","start":10,"end":18}]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("browser_tab = %d %s, want 201", rec.Code, rec.Body.String())
	}
	rec = post(t, `{"content":"see /a.go","inputId":"in_bad1","references":[{"kind":"file","id":"/w/a.go","label":"/a.go","url":"https://x","start":4,"end":9}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("file url = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

// A held item names its hold reason and carries the restorable input —
// the references and resolved fields a recalled draft puts back.
func TestInputItemCarriesHoldReasonAndRestorableInput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := `{"kind":"send","references":[{"kind":"file","id":"f_1","label":"spec.txt","start":0,"end":9}],"attachments":[{"uri":"file:///up/a.txt","mediaType":"text/plain","name":"a.txt"}],"annotations":[{"Marker":1,"Comment":"here"}],"recording":{"ID":"rec_1","Status":"done"}}`
	rec, err := entity.NewAcceptedInput("in_rest", "c_q", "gen1", "app", "", "look at this", payload, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Hold(time.Now(), enum.InputHoldReasonFailed); err != nil {
		t.Fatal(err)
	}
	inputs := &fakeInputs{open: []entity.AcceptedInput{rec}}
	inputs.restoreFn = func(_ context.Context, _ string, doc appjob.InputDoc) (*appconversation.StoredInput, error) {
		if len(doc.References) != 1 || len(doc.Attachments) != 1 || len(doc.Annotations) != 1 || doc.Recording == nil {
			t.Fatalf("stored doc did not reach InputRestore: %+v", doc)
		}
		return &appconversation.StoredInput{
			References:  doc.References,
			Attachments: []appconversation.Upload{{ID: "u_1", Name: "a.txt", MediaType: "text/plain", Size: 12}},
			Notes:       []appconversation.InputNote{{Text: "[1] here"}},
			Recording:   &appconversation.RecordingRestore{ID: "rec_1", Status: "done"},
		}, nil
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Inputs: inputs})

	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/conversations/c_q/inputs", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("list = %d %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		Data []struct {
			HoldReason string `json:"holdReason"`
			Input      struct {
				References []struct {
					ID    string `json:"id"`
					Label string `json:"label"`
				} `json:"references"`
				Attachments []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"attachments"`
				Notes []struct {
					Text string `json:"text"`
				} `json:"notes"`
				Recording struct {
					ID string `json:"id"`
				} `json:"recording"`
			} `json:"input"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 {
		t.Fatalf("items = %s", recorder.Body.String())
	}
	item := body.Data[0]
	if item.HoldReason != "failed" {
		t.Fatalf("holdReason = %q, want failed", item.HoldReason)
	}
	if len(item.Input.References) != 1 || item.Input.References[0].ID != "f_1" || item.Input.References[0].Label != "spec.txt" {
		t.Fatalf("references = %+v", item.Input.References)
	}
	if len(item.Input.Attachments) != 1 || item.Input.Attachments[0].ID != "u_1" {
		t.Fatalf("attachments = %+v", item.Input.Attachments)
	}
	if len(item.Input.Notes) != 1 || item.Input.Notes[0].Text != "[1] here" {
		t.Fatalf("notes = %+v", item.Input.Notes)
	}
	if item.Input.Recording.ID != "rec_1" {
		t.Fatalf("recording = %+v", item.Input.Recording)
	}
}

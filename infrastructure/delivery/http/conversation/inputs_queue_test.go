package conversation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
)

// #554: the durable queue's refusals are the documented HTTP statuses —
// 409 conflict, 429 queue_full, 410 recalled — answered by the real
// repository behind the real use case, not a fake's canned error. A held
// record heads room_q's queue so nothing ever drains: every POST waits
// behind it and no job runs.
func TestQueueInputRealStoreStatuses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	convs := repoconversation.NewConversationRepository(t.TempDir())
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	queue := repoinputqueue.New(db)
	app := appconversation.New(convs, repoprovider.NewProviderRepository(t.TempDir(), nil),
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithCredentials(testCredentials{}),
		appconversation.WithInputs(queue))
	t.Cleanup(func() { _ = app.Shutdown(ctx) })

	seedRoom := func(id string) {
		t.Helper()
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		conv.SetProviderID("gw1")
		conv.SetModelID("m1")
		if err := convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	seedRoom("room_q")
	seedRoom("room_full")

	// The held head: accepted then held, it blocks the drain for the
	// life of the test — POSTs queue behind it, nothing runs.
	gen, err := convs.RoomGeneration(ctx, "room_q")
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := entity.NewAcceptedInput("in_block", "room_q", gen, "app", "", "held head", `{"kind":"send"}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := queue.Accept(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.HoldRoom(ctx, "room_q", gen, enum.InputHoldReasonAged, time.Now()); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	Register(r.Group("/api"), Deps{Inputs: app})
	post := func(room, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/"+room+"/inputs", strings.NewReader(body)))
		return rec
	}
	problemCode := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var p struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("problem body %s: %v", rec.Body.String(), err)
		}
		return p.Code
	}

	// First acceptance waits behind the held head — 201, created.
	rec := post("room_q", `{"content":"first words","inputId":"in_c"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first acceptance = %d %s, want 201", rec.Code, rec.Body.String())
	}
	// Same id, different payload: the repository's conflict is the
	// documented 409 — before this mapping it surfaced as a 500.
	rec = post("room_q", `{"content":"different words","inputId":"in_c"}`)
	if rec.Code != http.StatusConflict || problemCode(rec) != "conflict" {
		t.Fatalf("payload conflict = %d %s, want 409 conflict", rec.Code, rec.Body.String())
	}

	// A waiting record the owner recalls, then the identical retry:
	// the recalled status refuses the dedupe — 410, never a second 201.
	rec = post("room_q", `{"content":"recall me","inputId":"in_rc"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("recallable acceptance = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if err := queue.Recall(ctx, "in_rc", time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = post("room_q", `{"content":"recall me","inputId":"in_rc"}`)
	if rec.Code != http.StatusGone || problemCode(rec) != "gone" {
		t.Fatalf("recalled retry = %d %s, want 410 gone", rec.Code, rec.Body.String())
	}

	// The caps are the room generation's: 128 open records fill it, and
	// the next acceptance is the documented 429 queue_full.
	genFull, err := convs.RoomGeneration(ctx, "room_full")
	if err != nil {
		t.Fatal(err)
	}
	for i := range entity.MaxQueuedInputs {
		rec, err := entity.NewAcceptedInput(fmt.Sprintf("in_full_%03d", i), "room_full", genFull, "app", "", "x", `{"kind":"send"}`, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := queue.Accept(ctx, rec); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	rec = post("room_full", `{"content":"one too many","inputId":"in_over"}`)
	if rec.Code != http.StatusTooManyRequests || problemCode(rec) != "queue_full" {
		t.Fatalf("queue full = %d %s, want 429 queue_full", rec.Code, rec.Body.String())
	}
}

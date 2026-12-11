package notify

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	appnotify "github.com/jahrulnr/nusashell/application/notify"
)

type fakeService struct{ status appnotify.Status }

func (f fakeService) Status() appnotify.Status   { return f.status }
func (f fakeService) Test(context.Context) error { return nil }

func TestStatusCarriesSidekickAndCategories(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), fakeService{status: appnotify.Status{
		Enabled: true, Available: true, Backend: "notify-send", Sidekick: true,
		Categories: []appnotify.StatusCategory{
			{ID: "reply_ready", On: true},
			{ID: "approval", On: false},
		},
	}})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/api/notifications", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/notifications = %d: %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		Sidekick   bool `json:"sidekick"`
		Categories []struct {
			ID string `json:"id"`
			On bool   `json:"on"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Sidekick || len(doc.Categories) != 2 || doc.Categories[0].ID != "reply_ready" || !doc.Categories[0].On || doc.Categories[1].On {
		t.Fatalf("status = %s", rec.Body.String())
	}
}

package conversation

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestQueueListShowsRelayAndAutomationProvenance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	dispatch := valueobject.NewAutomationDispatch("au_1", "nightly")
	relayRec, err := entity.NewAcceptedInput("in_relay", "c_q", "gen1", "app", "", "from thread", `{"kind":"send","relay":{"id":"c_pa","label":"hawk","title":"Lead"}}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	autoRec, err := entity.NewAcceptedInput("in_auto", "c_q", "gen1", "app", "", "run", `{"kind":"send","dispatch":{"source":"automation","id":"au_1","name":"nightly"}}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ownerRec, err := entity.NewAcceptedInput("in_owner", "c_q", "gen1", "app", "", "hello", `{"kind":"send"}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_ = relay
	_ = dispatch
	r := gin.New()
	Register(r.Group("/api"), Deps{Inputs: &fakeInputs{open: []entity.AcceptedInput{relayRec, autoRec, ownerRec}}})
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
	if len(body.Data) != 3 {
		t.Fatalf("rows = %d", len(body.Data))
	}
	if body.Data[0]["userType"] != "relay" || body.Data[0]["relay"] == nil {
		t.Fatalf("relay row = %+v", body.Data[0])
	}
	if body.Data[1]["userType"] != "dispatch" || body.Data[1]["dispatch"] == nil {
		t.Fatalf("automation row = %+v", body.Data[1])
	}
	if _, ok := body.Data[2]["userType"]; ok {
		t.Fatalf("owner row carried userType: %+v", body.Data[2])
	}
	if _, ok := body.Data[2]["relay"]; ok {
		t.Fatalf("owner row carried a record: %+v", body.Data[2])
	}
}

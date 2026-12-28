package conversation

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mustBuild(t *testing.T, source string) valueobject.SkillBuild {
	t.Helper()
	b, err := valueobject.NewSkillBuild(source, "")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func skillBuildListFixture(t *testing.T) *liveRoom {
	t.Helper()
	extra := make([]drepo.ConversationInfo, 0, 5)
	for i := 0; i < 12; i++ {
		extra = append(extra, drepo.ConversationInfo{
			ID:    fmt.Sprintf("c_build%02d", i),
			Title: fmt.Sprintf("Skill build · topic %02d", i),
			Build: mustBuild(t, valueobject.SkillBuildOwner),
		})
	}
	extra = append(extra,
		drepo.ConversationInfo{ID: "c_plain", Title: "Skill build · plain decoy"},
		drepo.ConversationInfo{ID: "c_review", Title: "Skill build · review decoy", ReviewOf: "conv:src"},
	)
	return &liveRoom{info: drepo.ConversationInfo{ID: "c_head", Title: "Skill build · head"}, extra: extra}
}

// skillBuilds=true answers the builder rooms through the ordinary paged
// path: offset, limit, total, and hasMore all work.
func TestSkillBuildsPagesLikeTheOrdinaryList(t *testing.T) {
	room := skillBuildListFixture(t)
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=true&offset=0&limit=10", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("skillBuilds page = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Page struct {
			Offset  int  `json:"offset"`
			Limit   int  `json:"limit"`
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"page"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer is not JSON: %v — %s", err, rec.Body.String())
	}
	if len(out.Data) != 10 || out.Page.Total != 12 || !out.Page.HasMore || out.Page.Offset != 0 || out.Page.Limit != 10 {
		t.Fatalf("page rows=%d meta=%+v, want 10 of 12 with more", len(out.Data), out.Page)
	}
	for _, row := range out.Data {
		if !strings.HasPrefix(row.ID, "c_build") {
			t.Fatalf("skillBuilds carried a non-build row: %+v", row)
		}
	}

	rec = serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=true&offset=10&limit=10", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("second page is not JSON: %v", err)
	}
	if len(out.Data) != 2 || out.Page.Total != 12 || out.Page.HasMore {
		t.Fatalf("second page rows=%d meta=%+v, want the last 2 of 12", len(out.Data), out.Page)
	}
}

// q narrows the build set by title words, like the ordinary list.
func TestSkillBuildsQueryNarrowsTheSet(t *testing.T) {
	room := skillBuildListFixture(t)
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=true&q=topic%2001", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("skillBuilds q = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Page struct {
			Total int `json:"total"`
		} `json:"page"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer is not JSON: %v", err)
	}
	if out.Page.Total != 1 || len(out.Data) != 1 || out.Data[0].ID != "c_build01" {
		t.Fatalf("q='topic 01' rows=%+v total=%d, want only c_build01", out.Data, out.Page.Total)
	}
	for _, row := range out.Data {
		if !strings.HasPrefix(row.ID, "c_build") {
			t.Fatalf("q carried a non-build row: %+v", row)
		}
	}
}

// The filters that narrow a different question refuse to combine.
func TestSkillBuildsRefusesNarrowing(t *testing.T) {
	room := skillBuildListFixture(t)
	for _, q := range []string{"projectId=p_x", "channelLinked=true", "automationRooms=true", "workerOf=c_p"} {
		rec := serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=true&"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("skillBuilds&%s = %d, want 400: %s", q, rec.Code, rec.Body.String())
		}
		if want := "skillBuilds cannot be combined with projectId, channelLinked, automationRooms, or workerOf"; !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("skillBuilds&%s body = %s, want the exact refusal %q", q, rec.Body.String(), want)
		}
	}
}

// Only the literal true selects the set; any other value is a 400.
func TestSkillBuildsRejectsBadValues(t *testing.T) {
	room := skillBuildListFixture(t)
	for _, q := range []string{"skillBuilds=1", "skillBuilds=false", "skillBuilds=yes"} {
		rec := serveRoom(t, room, http.MethodGet, "/api/conversations?"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400: %s", q, rec.Code, rec.Body.String())
		}
		if want := "skillBuilds must be true"; !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s body = %s, want the exact refusal %q", q, rec.Body.String(), want)
		}
	}
}

// An empty skillBuilds is absent: the request is the ordinary list.
func TestEmptySkillBuildsIsTheOrdinaryList(t *testing.T) {
	room := skillBuildListFixture(t)
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("skillBuilds= = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Page struct {
			Total int `json:"total"`
		} `json:"page"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer is not JSON: %v", err)
	}
	if out.Page.Total != 15 || len(out.Data) != 15 {
		t.Fatalf("ordinary list = %d rows (total %d), want every room unfiltered", len(out.Data), out.Page.Total)
	}
}

// The builds list carries each room's recorded outcome inside its build
// object; a room with none omits the field, and the ordinary list — which
// never carries builder rooms — has nothing to show.
func TestSkillBuildsRowCarriesOutcome(t *testing.T) {
	at := time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)
	room := skillBuildListFixture(t)
	room.extra[0].BuildOutcome = &drepo.SkillBuildOutcome{
		RoomID: room.extra[0].ID, Result: enum.SkillBuildRefused, Skill: "md-to-csv",
		Reason: "the learned library is full", At: at,
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?skillBuilds=true&limit=3", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data []struct {
			ID    string `json:"id"`
			Build *struct {
				Source  string `json:"source"`
				Outcome *struct {
					Result   string `json:"result"`
					Skill    string `json:"skill"`
					Reason   string `json:"reason"`
					ChangeID string `json:"changeId"`
					At       string `json:"at"`
				} `json:"outcome"`
			} `json:"build"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 3 {
		t.Fatalf("rows = %d, want 3", len(out.Data))
	}
	first := out.Data[0]
	if first.Build == nil || first.Build.Outcome == nil {
		t.Fatalf("first row's build lacks outcome: %+v", first.Build)
	}
	o := first.Build.Outcome
	if o.Result != "refused" || o.Skill != "md-to-csv" || o.Reason != "the learned library is full" || o.At == "" {
		t.Fatalf("outcome = %+v", o)
	}
	for _, row := range out.Data[1:] {
		if row.Build != nil && row.Build.Outcome != nil {
			t.Fatalf("row %s carries an outcome it was never given", row.ID)
		}
	}

	// The ordinary list renders the same build object minus the outcome:
	// the field is omitempty, and only the builds list decorates it.
	plain := skillBuildListFixture(t)
	rec = serveRoom(t, plain, http.MethodGet, "/api/conversations?limit=50", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("ordinary list status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"outcome"`) {
		t.Fatal("a build object without a recorded outcome must omit the field")
	}
}

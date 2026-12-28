package conversation

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

type automationListRow struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	ProjectID      string `json:"projectId"`
	AutomationRoom bool   `json:"automationRoom"`
}

func automationListFixture() *liveRoom {
	extra := make([]drepo.ConversationInfo, 0, 64)
	for i := 0; i < 31; i++ {
		extra = append(extra, drepo.ConversationInfo{ID: fmt.Sprintf("c_plain%02d", i), Title: fmt.Sprintf("Plain thread %02d", i)})
	}
	for i := 0; i < 31; i++ {
		extra = append(extra, drepo.ConversationInfo{ID: fmt.Sprintf("c_auto%02d", i), Title: fmt.Sprintf("Automation thread %02d", i), AutomationID: "au_1"})
	}
	extra = append(extra,
		drepo.ConversationInfo{ID: "c_projectauto", Title: "Project automation", AutomationID: "au_1", ProjectID: "p_1"},
		drepo.ConversationInfo{ID: "c_unmarked", Title: "Automation thread unmarked"},
	)
	return &liveRoom{info: drepo.ConversationInfo{ID: "c_plain_head", Title: "Plain head"}, extra: extra}
}

func automationRows(t *testing.T, body []byte) ([]automationListRow, struct {
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Total   int  `json:"total"`
	HasMore bool `json:"hasMore"`
}) {
	t.Helper()
	var out struct {
		Data []automationListRow `json:"data"`
		Page struct {
			Offset  int  `json:"offset"`
			Limit   int  `json:"limit"`
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"page"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("answer is not JSON: %v — %s", err, body)
	}
	return out.Data, out.Page
}

func TestAutomationRoomsFilterPagesEveryReachableRow(t *testing.T) {
	room := automationListFixture()
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?automationRooms=true&offset=0&limit=30", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("first automation page = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rows, page := automationRows(t, rec.Body.Bytes())
	if len(rows) != 30 || page.Total != 31 || !page.HasMore || page.Offset != 0 || page.Limit != 30 {
		t.Fatalf("first page rows=%d meta=%+v, want 30 of 31 with more", len(rows), page)
	}
	for _, row := range rows {
		if !row.AutomationRoom || !strings.HasPrefix(row.ID, "c_auto") {
			t.Fatalf("first page carried a non-automation row: %+v", row)
		}
	}

	rec = serveRoom(t, room, http.MethodGet, "/api/conversations?automationRooms=true&offset=30&limit=30", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second automation page = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rows, page = automationRows(t, rec.Body.Bytes())
	if len(rows) != 1 || rows[0].ID != "c_auto30" || page.Total != 31 || page.HasMore {
		t.Fatalf("second page rows=%+v meta=%+v, want c_auto30 as the last row", rows, page)
	}
}

func TestAutomationRoomsQueryFindsLaterRowsAndProjectPrecedence(t *testing.T) {
	room := automationListFixture()
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?automationRooms=true&q=automation%20thread%2030", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("automation q = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rows, page := automationRows(t, rec.Body.Bytes())
	if len(rows) != 1 || rows[0].ID != "c_auto30" || page.Total != 1 {
		t.Fatalf("q rows=%+v meta=%+v, want only c_auto30", rows, page)
	}

	rec = serveRoom(t, room, http.MethodGet, "/api/conversations?automationRooms=true&q=project%20automation", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("project q = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rows, page = automationRows(t, rec.Body.Bytes())
	if len(rows) != 0 || page.Total != 0 {
		t.Fatalf("project member rows=%+v meta=%+v, want project precedence to exclude it", rows, page)
	}
}

// The retired workerOf filter is an unknown query parameter now: the list
// route ignores it and answers the ordinary page.
func TestRetiredWorkerOfQueryIsIgnored(t *testing.T) {
	room := automationListFixture()
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?workerOf=c_p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("workerOf query = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestAutomationRoomsRejectsBadValuesAndConflictingFilters(t *testing.T) {
	room := automationListFixture()
	for _, query := range []string{
		"automationRooms=false",
		"automationRooms=1",
		"automationRooms=true&projectId=p_1",
		"automationRooms=true&channelLinked=true",
	} {
		rec := serveRoom(t, room, http.MethodGet, "/api/conversations?"+query, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400: %s", query, rec.Code, rec.Body.String())
		}
	}
}

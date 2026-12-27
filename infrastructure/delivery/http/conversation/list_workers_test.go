package conversation

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// workerOf answers the parent's complete worker set — list-row shape, no
// paging — while paging and narrowing parameters refuse with 400.
func TestWorkerOfListsTheCompleteWorkerSet(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{ID: "c_p", Title: "parent"},
		extra: []drepo.ConversationInfo{
			{ID: "w_1", Title: "one", WorkerOf: "c_p"},
			{ID: "w_2", Title: "two", WorkerOf: "c_p"},
			{ID: "w_q", Title: "other parent's", WorkerOf: "c_q"},
			{ID: "c_plain", Title: "plain"},
		},
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?workerOf=c_p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("workerOf = %d, want 200: %s", rec.Code, rec.Body.String())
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
	got := map[string]bool{}
	for _, row := range out.Data {
		got[row.ID] = true
	}
	if len(out.Data) != 2 || !got["w_1"] || !got["w_2"] {
		t.Fatalf("workerOf data = %+v, want exactly w_1 and w_2", out.Data)
	}
	if out.Page.Offset != 0 || out.Page.Limit != 2 || out.Page.Total != 2 || out.Page.HasMore {
		t.Fatalf("page meta = %+v, want offset 0 / limit 2 / total 2 / hasMore false", out.Page)
	}
}

// Paging parameters do not apply to workerOf — the set is always complete.
func TestWorkerOfRefusesPaging(t *testing.T) {
	room := &liveRoom{info: drepo.ConversationInfo{ID: "c_p"}}
	for _, q := range []string{"offset=0", "limit=5"} {
		rec := serveRoom(t, room, http.MethodGet, "/api/conversations?workerOf=c_p&"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("workerOf&%s = %d, want 400: %s", q, rec.Code, rec.Body.String())
		}
		if want := "workerOf answers every worker of the room; offset and limit do not apply"; !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("workerOf&%s body = %s, want the exact refusal %q", q, rec.Body.String(), want)
		}
	}
}

// projectId and channelLinked narrow a different question — combining them
// with workerOf is a 400, not a silent precedence.
func TestWorkerOfRefusesNarrowing(t *testing.T) {
	room := &liveRoom{info: drepo.ConversationInfo{ID: "c_p"}}
	for _, q := range []string{"projectId=p_x", "channelLinked=true", "automationRooms=true"} {
		rec := serveRoom(t, room, http.MethodGet, "/api/conversations?workerOf=c_p&"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("workerOf&%s = %d, want 400: %s", q, rec.Code, rec.Body.String())
		}
		if want := "workerOf cannot be combined with projectId, channelLinked, or automationRooms"; !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("workerOf&%s body = %s, want the exact refusal %q", q, rec.Body.String(), want)
		}
	}
}

// q matches every word against the title, case-insensitively, and total
// counts the matches — the page envelope is the unfiltered one.
func TestListQueryMatchesTitleWords(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{ID: "c_growth1", Title: "Growth thread 04999"},
		extra: []drepo.ConversationInfo{
			{ID: "c_growth2", Title: "Growth thread 00042"},
			{ID: "c_alpha", Title: "Alpha"},
		},
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?q=00042", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("q = %d, want 200: %s", rec.Code, rec.Body.String())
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
		t.Fatalf("answer is not JSON: %v — %s", err, rec.Body.String())
	}
	if len(out.Data) != 1 || out.Data[0].ID != "c_growth2" || out.Page.Total != 1 {
		t.Fatalf("q=00042 data = %+v total %d, want only c_growth2 and total 1", out.Data, out.Page.Total)
	}
}

// Every word of q must appear in the title; a word the title lacks drops
// the thread even when another word matches.
func TestListQueryRequiresEveryWord(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{ID: "c_growth1", Title: "Growth thread 04999"},
		extra: []drepo.ConversationInfo{
			{ID: "c_growth2", Title: "Growth thread 00042"},
			{ID: "c_alpha", Title: "Alpha"},
		},
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?q=growth%20thread", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("q = %d, want 200: %s", rec.Code, rec.Body.String())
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
		t.Fatalf("answer is not JSON: %v — %s", err, rec.Body.String())
	}
	got := map[string]bool{}
	for _, row := range out.Data {
		got[row.ID] = true
	}
	if len(out.Data) != 2 || !got["c_growth1"] || !got["c_growth2"] || out.Page.Total != 2 {
		t.Fatalf("q='growth thread' data = %+v total %d, want the two Growth threads and total 2", out.Data, out.Page.Total)
	}
}

// No q is the unfiltered list: every room, in the repository's order.
func TestListWithoutQueryIsUnchanged(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{ID: "c_growth1", Title: "Growth thread 04999"},
		extra: []drepo.ConversationInfo{
			{ID: "c_growth2", Title: "Growth thread 00042"},
			{ID: "c_alpha", Title: "Alpha"},
		},
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d, want 200: %s", rec.Code, rec.Body.String())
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
		t.Fatalf("answer is not JSON: %v — %s", err, rec.Body.String())
	}
	want := []string{"c_growth1", "c_growth2", "c_alpha"}
	if len(out.Data) != len(want) || out.Page.Total != len(want) {
		t.Fatalf("unfiltered list = %d rows total %d, want %d", len(out.Data), out.Page.Total, len(want))
	}
	for i, id := range want {
		if out.Data[i].ID != id {
			t.Fatalf("unfiltered order[%d] = %s, want %s", i, out.Data[i].ID, id)
		}
	}
}

// workerOf= empty is absent: the request is the ordinary list.
func TestEmptyWorkerOfIsTheOrdinaryList(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{ID: "c_p"},
		extra: []drepo.ConversationInfo{
			{ID: "w_1", WorkerOf: "c_p"},
		},
	}
	rec := serveRoom(t, room, http.MethodGet, "/api/conversations?workerOf=", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("workerOf= = %d, want 200: %s", rec.Code, rec.Body.String())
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
	if out.Page.Total != 2 || len(out.Data) != 2 {
		t.Fatalf("ordinary list = %d rows (total %d), want both rooms unfiltered", len(out.Data), out.Page.Total)
	}
}

package conversation

import (
	"net/http"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// autoContinue is the room's resume pick: the route parses the tri-state
// and hands it to the application, and an unknown word is refused before
// any write.
func TestPatchAutoContinue(t *testing.T) {
	room := &liveRoom{info: drepo.ConversationInfo{ID: "c_room", AutoContinue: enum.AutoContinueInherit}}

	for _, body := range []string{`{"autoContinue":"bogus"}`, `{"autoContinue":""}`, `{"autoContinue":3}`} {
		if rec := serveRoom(t, room, http.MethodPatch, "/api/conversations/c_room", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400: %s", body, rec.Code, rec.Body.String())
		}
	}
	if room.annotateSeen.AutoContinue != nil {
		t.Fatal("a refused pick still reached the application")
	}

	for _, tc := range []struct {
		body string
		want enum.AutoContinue
	}{
		{`{"autoContinue":"on"}`, enum.AutoContinueOn},
		{`{"autoContinue":"off"}`, enum.AutoContinueOff},
		{`{"autoContinue":"inherit"}`, enum.AutoContinueInherit},
	} {
		rec := serveRoom(t, room, http.MethodPatch, "/api/conversations/c_room", tc.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", tc.body, rec.Code, rec.Body.String())
		}
		got := room.annotateSeen.AutoContinue
		if got == nil || *got != tc.want {
			t.Fatalf("%s delivered pick %v, want %q", tc.body, got, tc.want)
		}
	}
}

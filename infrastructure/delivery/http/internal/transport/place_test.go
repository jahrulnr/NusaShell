package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
)

// TestPlace reads the place the owner's surfaces send as query parameters: all
// arrive, blanks are trimmed, a malformed id is answered here, and an
// empty query is an empty place.
func TestPlace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		query  string
		want   appconversation.Place
		refuse bool // the id is malformed: Place answers 400 and reports ok=false
	}{
		{
			name:  "the parameters arrive",
			query: "conversationId=c_1&projectId=p_1&workspace=/w/dir&environmentTargetId=ssh_1",
			want:  appconversation.Place{ConversationID: "c_1", ProjectID: "p_1", Workspace: "/w/dir", TargetID: "ssh_1"},
		},
		{
			name:  "blanks around the values are trimmed",
			query: "conversationId=+c_1+&projectId=%20p_1&workspace=%20/w/dir%20",
			want:  appconversation.Place{ConversationID: "c_1", ProjectID: "p_1", Workspace: "/w/dir"},
		},
		{
			name:  "a draft's browser id arrives, trimmed like the rest",
			query: "projectId=p_1&browserId=%20c_draft%20",
			want:  appconversation.Place{ProjectID: "p_1", BrowserID: "c_draft"},
		},
		{
			name:  "an empty query is an empty place",
			query: "",
			want:  appconversation.Place{},
		},
		{
			name:   "a malformed conversationId is refused",
			query:  "conversationId=a%2Fb",
			refuse: true,
		},
		{
			name:   "a malformed projectId is refused",
			query:  "projectId=..",
			refuse: true,
		},
		{
			name:   "a malformed target id is refused",
			query:  "environmentTargetId=a%2Fb",
			refuse: true,
		},
		{
			name:   "a malformed browserId is refused",
			query:  "browserId=a%2Fb",
			refuse: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := gin.New()
			var got appconversation.Place
			var ok bool
			r.GET("/", func(ctx *gin.Context) {
				got, ok = Place(ctx)
			})
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?"+c.query, nil))
			if c.refuse {
				if ok {
					t.Fatalf("Place accepted %q", c.query)
				}
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid id") {
					t.Fatalf("status = %d, body = %s; want a 400 invalid id", rec.Code, rec.Body.String())
				}
				return
			}
			if !ok {
				t.Fatalf("Place refused %q: %s", c.query, rec.Body.String())
			}
			if got != c.want {
				t.Fatalf("place = %+v, want %+v", got, c.want)
			}
		})
	}
}

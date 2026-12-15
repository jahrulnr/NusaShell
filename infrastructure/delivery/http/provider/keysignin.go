package provider

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// keySignInStartDTO is the 200 answer to a started browser key consent:
// the vendor's authorize URL and the session's deadline. The PKCE
// verifier never leaves the server.
type keySignInStartDTO struct {
	AuthorizeURL string    `json:"authorizeUrl"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// keySignInCompleteBody is the callback's one field — the vendor's code,
// empty when the owner cancelled. Unknown fields are rejected by the
// shared decoder.
type keySignInCompleteBody struct {
	Code string `json:"code"`
}

// keySignInResultDTO is the complete answer: the outcome word only. An
// outcome is never an HTTP error — the page renders the result copy.
type keySignInResultDTO struct {
	Result string `json:"result"`
}

// startKeySignIn begins a browser key sign-in for the provider at :id.
// The callback URL is built from the request's Origin — already proven a
// configured authority by the guard — so the vendor returns the browser
// to this server's own page, outside /api and therefore session-free.
func (s *server) startKeySignIn(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	origin := c.GetHeader("Origin")
	callbackFor := func(sid string) string {
		return origin + "/key-sign-in/" + id + "/" + sid
	}
	start, err := s.signIn.StartKeySignIn(c.Request.Context(), id, callbackFor)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, keySignInStartDTO{
		AuthorizeURL: start.AuthorizeURL,
		ExpiresAt:    start.ExpiresAt,
	})
}

// completeKeySignIn consumes a started consent: the SPA's callback page
// posts the vendor's code here. The result is always 200 — signed_in,
// cancelled, expired, or failed — because the outcome is data for the
// page, not a transport failure.
func (s *server) completeKeySignIn(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body keySignInCompleteBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	result := s.signIn.CompleteKeySignIn(c.Request.Context(), id, c.Param("signInId"), body.Code)
	c.JSON(200, keySignInResultDTO{Result: string(result)})
}

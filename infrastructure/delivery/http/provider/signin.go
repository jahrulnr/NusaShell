package provider

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// signInStartDTO is the 202 answer to a started session. The vendor's
// device id never leaves the server; the owner sees only the one-time
// code, where to enter it, the poll interval, and the deadline.
type signInStartDTO struct {
	SignInID        string    `json:"signInId"`
	UserCode        string    `json:"userCode"`
	VerificationURL string    `json:"verificationUrl"`
	IntervalSeconds int       `json:"intervalSeconds"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

// signInStatusDTO is one poll's answer. failure appears only when the
// status is failed; provider appears only when signed_in, rendered
// through the same projection GET /api/providers/:id uses.
type signInStatusDTO struct {
	Status   string       `json:"status"`
	Failure  string       `json:"failure,omitempty"`
	Provider *providerDTO `json:"provider,omitempty"`
}

// startSignIn begins a device-code sign-in for the provider at :id and
// answers 202 with the session handle and the owner-facing code. The
// request body is ignored.
func (s *server) startSignIn(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	start, err := s.signIn.StartSignIn(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(202, signInStartDTO{
		SignInID:        start.SessionID,
		UserCode:        start.UserCode,
		VerificationURL: start.VerificationURL,
		IntervalSeconds: start.IntervalSeconds,
		ExpiresAt:       start.ExpiresAt,
	})
}

// pollSignIn reports the session's status at :signInId. Neither route
// accepts a body.
func (s *server) pollSignIn(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	res, err := s.signIn.PollSignIn(c.Request.Context(), id, c.Param("signInId"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := signInStatusDTO{Status: string(res.Status), Failure: res.Failure}
	if res.Provider != nil {
		p := toProvider(*res.Provider)
		out.Provider = &p
	}
	c.JSON(200, out)
}

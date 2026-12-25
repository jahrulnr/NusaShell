// Package desktop serves the desktop shell's browser-bridge
// registration: the locally authenticated lease that makes the
// Electron shell's own browser Core's backend while it lives. The
// bearer credential is the file the desktopkey package maintains;
// comparing it is this boundary's whole policy.
package desktop

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// maxBody is the contract's request bound: 1 KiB.
const maxBody = 1024

// tokenPattern is the bridge token's wire shape: 64 lowercase hex.
var tokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Bridge is the browser use case's native-registration surface.
// *appbrowser.App satisfies it.
type Bridge interface {
	RegisterNative(ctx context.Context, endpoint, token string) error
	ReleaseNative(token string)
}

// Deps wires the registration credential and the browser use case.
type Deps struct {
	// Key is the credential the desktop-bridge key file holds — the
	// bearer every registration request must present.
	Key string
	// Bridge is the browser use case the lease installs into.
	Bridge Bridge
}

// Register mounts PUT and DELETE /api/desktop/browser-bridge. The
// routes mount unconditionally: the credential compare is the gate,
// and an unconfigured deployment refuses every caller.
func Register(api *gin.RouterGroup, d Deps) {
	s := &server{key: d.Key, bridge: d.Bridge}
	api.PUT("/desktop/browser-bridge", s.register)
	api.DELETE("/desktop/browser-bridge", s.release)
}

type server struct {
	key    string
	bridge Bridge
}

// authenticated is the whole admission check: a Bearer header carrying
// exactly the configured credential, compared in constant time. The
// body is never read for a refused caller.
func (s *server) authenticated(c *gin.Context) bool {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || s.key == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.key)) == 1
}

func (s *server) refuseAuth(c *gin.Context) {
	transport.WriteProblem(c, http.StatusUnauthorized, "unauthenticated",
		"desktop browser bridge credential is not accepted")
}

// decode reads the bounded body: one JSON document, no unknown fields,
// nothing trailing. Every failure is the contract's invalid_argument —
// except an over-limit body, which is input_too_large.
func (s *server) decode(c *gin.Context, v any) bool {
	invalid := func() bool {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)
	raw, err := io.ReadAll(c.Request.Body)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		transport.WriteProblem(c, http.StatusRequestEntityTooLarge, "input_too_large",
			"desktop browser bridge request is too large")
		return false
	}
	if err != nil {
		return invalid()
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid()
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return invalid()
	}
	return true
}

// register is PUT: install or refresh the desktop bridge lease.
func (s *server) register(c *gin.Context) {
	if !s.authenticated(c) {
		s.refuseAuth(c)
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
		Token    string `json:"token"`
	}
	if !s.decode(c, &body) {
		return
	}
	if body.Endpoint == "" || !tokenPattern.MatchString(body.Token) {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
		return
	}
	switch err := s.bridge.RegisterNative(c.Request.Context(), body.Endpoint, body.Token); {
	case err == nil:
		c.Status(http.StatusNoContent)
	case errors.Is(err, dservice.ErrInvalidConfig):
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge endpoint is invalid")
	default:
		transport.WriteProblem(c, http.StatusServiceUnavailable, "unavailable",
			"desktop browser bridge did not answer the MCP handshake")
	}
}

// release is DELETE: drop the lease the token names; a non-match is a
// no-op, so the answer is always 204.
func (s *server) release(c *gin.Context) {
	if !s.authenticated(c) {
		s.refuseAuth(c)
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !s.decode(c, &body) {
		return
	}
	if !tokenPattern.MatchString(body.Token) {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
		return
	}
	s.bridge.ReleaseNative(body.Token)
	c.Status(http.StatusNoContent)
}

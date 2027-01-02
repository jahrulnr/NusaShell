package conversation

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// importBodyLimit caps one import document — the released export shape
// plus headroom, never an unbounded read.
const importBodyLimit = 64 << 20 // 64 MiB

// ImportSurface is the conversation import use case: preview plans
// without writing, confirm applies under the state its preview returned.
// *appconversation.ConversationApp satisfies it.
type ImportSurface interface {
	PreviewImport(ctx context.Context, doc appconversation.ImportDocument) (appconversation.ImportPreview, error)
	Import(ctx context.Context, doc appconversation.ImportDocument, expectedState string) (appconversation.ImportResult, error)
	// AgentSessions lists the sessions an agent keeps from outside this
	// install, and ImportAgentSession copies one into a new thread.
	AgentSessions(ctx context.Context, agentID string) (appconversation.AgentSessionsView, error)
	ImportAgentSession(ctx context.Context, agentID, sessionID string) (appconversation.SessionImport, error)
	// CatchUp adds what a thread's agent did after its turn was cut.
	CatchUp(ctx context.Context, convID string, again bool) (appconversation.CatchUpView, error)
}

// registerImport mounts the import routes. They are ordinary /api routes —
// same auth and CSRF group as every other read and mutation.
func registerImport(api *gin.RouterGroup, svc ImportSurface) {
	h := &importHandler{svc: svc, maxBytes: importBodyLimit}
	api.POST("/conversations/import/preview", h.preview)
	api.POST("/conversations/import", h.confirm)
	api.GET("/agents/:id/sessions", h.agentSessions)
	api.POST("/agents/:id/sessions/import", h.importAgentSession)
	api.POST("/conversations/:id/catch-up", h.catchUp)
}

type importHandler struct {
	svc ImportSurface
	// maxBytes is the body cap; tests shrink it to exercise the limit
	// without a 64 MiB fixture.
	maxBytes int64
}

// preview answers what importing the document would do. The response's
// state is the transport token — <application-state>.<sha256 of the
// exact request bytes> — the confirm must echo back in If-Match.
func (h *importHandler) preview(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	doc, digest, ok := h.readDocument(c)
	if !ok {
		return
	}
	prev, err := h.svc.PreviewImport(c.Request.Context(), doc)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	prev.State = importStateToken(prev.State, digest)
	c.JSON(http.StatusOK, prev)
}

// confirm applies the import the preview described. If-Match must carry
// exactly one strong quoted token from a preview of these same bytes;
// anything else is refused before the application is asked.
func (h *importHandler) confirm(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	doc, digest, ok := h.readDocument(c)
	if !ok {
		return
	}
	state, ok := importIfMatchState(c)
	if !ok {
		return
	}
	appState, wantDigest, ok := parseImportStateToken(state)
	if !ok {
		transport.WriteProblem(c, http.StatusBadRequest, "conversation_import_bad_state",
			"If-Match must carry the state token a preview returned")
		return
	}
	if subtle.ConstantTimeCompare([]byte(wantDigest), []byte(digest)) != 1 {
		transport.WriteProblem(c, http.StatusConflict, "conversation_import_stale",
			"the request body differs from the previewed document; preview again")
		return
	}
	res, err := h.svc.Import(c.Request.Context(), doc, appState)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	res.State = importStateToken(res.State, digest)
	c.JSON(http.StatusOK, res)
}

func (h *importHandler) agentSessions(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	view, err := h.svc.AgentSessions(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h *importHandler) importAgentSession(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.SessionID == "" {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "sessionId is required")
		return
	}
	res, err := h.svc.ImportAgentSession(c.Request.Context(), id, body.SessionID)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, res)
}

func (h *importHandler) catchUp(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Again bool `json:"again"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	view, err := h.svc.CatchUp(c.Request.Context(), id, body.Again)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// readDocument enforces the transport contract — JSON content type, a
// 64 MiB cap checked against Content-Length up front and enforced while
// decoding — then decodes the single export document while hashing the
// exact bytes consumed, trailing whitespace included.
func (h *importHandler) readDocument(c *gin.Context) (appconversation.ImportDocument, string, bool) {
	if mt, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || mt != "application/json" {
		transport.WriteProblem(c, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"import document must be sent as application/json")
		return appconversation.ImportDocument{}, "", false
	}
	if c.Request.ContentLength > h.maxBytes {
		transport.WriteProblem(c, http.StatusRequestEntityTooLarge, "input_too_large",
			"import document is larger than 64 MiB")
		return appconversation.ImportDocument{}, "", false
	}
	hash := sha256.New()
	body := http.MaxBytesReader(c.Writer, c.Request.Body, h.maxBytes)
	doc, err := decodeImportDocument(io.TeeReader(body, hash))
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			transport.WriteProblem(c, http.StatusRequestEntityTooLarge, "input_too_large",
				"import document is larger than 64 MiB")
			return appconversation.ImportDocument{}, "", false
		}
		transport.WriteProblem(c, http.StatusBadRequest, "conversation_import_invalid_document",
			sanitizeImportError(err))
		return appconversation.ImportDocument{}, "", false
	}
	return doc, hex.EncodeToString(hash.Sum(nil)), true
}

// importIfMatchState reads the confirm's If-Match header: absent is the
// coded 428, anything but one strong quoted entity-tag is a 400.
func importIfMatchState(c *gin.Context) (string, bool) {
	raw := strings.TrimSpace(c.GetHeader("If-Match"))
	if raw == "" {
		transport.WriteProblem(c, http.StatusPreconditionRequired, "conversation_import_preview_required",
			"confirm an import with the state its preview returned in If-Match")
		return "", false
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || strings.Contains(raw[1:len(raw)-1], "\"") {
		transport.WriteProblem(c, http.StatusBadRequest, "conversation_import_bad_state",
			"If-Match must be one strong quoted state token")
		return "", false
	}
	return raw[1 : len(raw)-1], true
}

// importStateToken wraps the application's opaque state with the digest
// of the exact request bytes it answered.
func importStateToken(appState, byteDigest string) string {
	return appState + "." + byteDigest
}

// parseImportStateToken splits the token back into the application state
// and the byte digest a confirm must match. The digest is always the
// last dot-separated part; both halves must be non-empty hex.
func parseImportStateToken(token string) (appState, byteDigest string, ok bool) {
	i := strings.LastIndexByte(token, '.')
	if i <= 0 || i == len(token)-1 {
		return "", "", false
	}
	appState, byteDigest = token[:i], token[i+1:]
	if len(byteDigest) != sha256.Size*2 || !isHex(byteDigest) {
		return "", "", false
	}
	return appState, byteDigest, true
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// sanitizeImportError bounds the decoder's message for the wire: one
// line, no control bytes, capped length. The decoder already names the
// field and index and never echoes content; this is the last fence.
func sanitizeImportError(err error) string {
	const max = 400
	msg := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, err.Error())
	if r := []rune(msg); len(r) > max {
		msg = string(r[:max])
	}
	return msg
}

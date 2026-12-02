// Package hook is the webhook delivery boundary: outside services post an
// event payload to one automation's hook. The boundary reads sender metadata
// and authenticates the body against the automation's secret through the
// application use case.
package hook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	stdhttp "net/http"
	"net/textproto"
	"strings"

	"github.com/gin-gonic/gin"

	appautomation "github.com/jahrulnr/nusashell/application/automation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service delivers webhook events. *appautomation.App satisfies it.
type Service interface {
	Deliver(ctx context.Context, id string, ev appautomation.Event, verify func(secret string) bool) (appautomation.HookResult, error)
}

// Register mounts POST /hooks/:id under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.POST("/hooks/:id", s.deliver)
}

type server struct{ svc Service }

func header(c *gin.Context, name string) (string, bool) {
	values, ok := c.Request.Header[textproto.CanonicalMIMEHeaderKey(name)]
	if !ok || len(values) == 0 {
		return "", ok
	}
	return values[0], true
}

func (s *server) deliver(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	c.Request.Body = stdhttp.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *stdhttp.MaxBytesError
		if errors.As(err, &tooLarge) {
			transport.WriteProblem(c, 413, "payload_too_large", "webhook payload exceeds 1 MiB")
			return
		}
		transport.RespondError(c, err)
		return
	}

	// GitHub proves a new webhook with a ping. It carries no work for the
	// automation, and answering before the service lookup reveals nothing
	// about whether the id exists.
	if c.GetHeader("X-GitHub-Event") == "ping" {
		c.JSON(200, appautomation.HookResult{Status: "ignored", Reason: "ping"})
		return
	}

	var payload map[string]any
	_ = json.Unmarshal(body, &payload) // extraction is best-effort; a non-JSON payload is still a delivery
	stringAt := func(keys ...string) string {
		var cur any = payload
		for _, key := range keys {
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur = m[key]
		}
		v, _ := cur.(string)
		return v
	}

	name := c.GetHeader("X-GitHub-Event")
	if name == "" {
		if gitlab, present := header(c, "X-Gitlab-Event"); present {
			name = stringAt("object_kind")
			if name == "" {
				name = gitlab
			}
		}
	}
	if name == "" {
		name = c.GetHeader("X-Event-Type")
	}
	if name == "" {
		name = stringAt("type")
	}
	if name == "" {
		name = stringAt("event")
	}
	action := stringAt("action")
	if action == "" {
		action = stringAt("object_attributes", "action")
	}
	deliveryID := ""
	for _, key := range []string{"X-GitHub-Delivery", "X-Gitlab-Event-UUID", "Idempotency-Key", "X-Request-Id"} {
		if v := c.GetHeader(key); v != "" {
			deliveryID = v
			break
		}
	}
	if len(deliveryID) > 200 {
		deliveryID = deliveryID[:200]
	}

	verify := func(secret string) bool {
		if signature, present := header(c, "X-Hub-Signature-256"); present {
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write(body)
			want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
			return hmac.Equal([]byte(signature), []byte(want))
		}
		if token, present := header(c, "X-Gitlab-Token"); present {
			return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
		}
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return subtle.ConstantTimeCompare([]byte(parts[1]), []byte(secret)) == 1
		}
		return false
	}
	result, err := s.svc.Deliver(c.Request.Context(), id, appautomation.Event{
		Name: name, Action: action, DeliveryID: deliveryID, Payload: body,
	}, verify)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if result.Status == "started" {
		c.JSON(202, result)
		return
	}
	c.JSON(200, result)
}

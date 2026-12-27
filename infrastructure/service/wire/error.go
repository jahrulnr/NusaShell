package wire

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ContextError classifies the cancellation source and keeps its cause for
// internal diagnostics. Context cancellations are local interruptions, not
// provider timeouts.
func ContextError(ctx context.Context) error {
	cause := context.Cause(ctx)
	if cause == nil {
		cause = ctx.Err()
	}
	kind := "caller_canceled"
	switch {
	case errors.Is(cause, dservice.ErrServerRestarted):
		kind = "server_shutdown"
	case errors.Is(cause, dservice.ErrInterruptedByUser):
		kind = "owner_stopped"
	case errors.Is(cause, dservice.ErrInterruptedByAgent):
		kind = "agent_canceled"
	case errors.Is(cause, context.DeadlineExceeded):
		kind = "caller_deadline"
	}
	return apperror.NewCoded(http.StatusRequestTimeout, kind, "request canceled", cause)
}

// BodyIdleError reports a response body that stopped yielding bytes before
// its per-progress deadline.
func BodyIdleError() error {
	return apperror.NewCoded(http.StatusBadGateway, "body_idle_timeout", "upstream body idle", nil)
}

// StreamIdleError reports a streaming response that stopped yielding chunks
// before its per-progress deadline.
func StreamIdleError() error {
	return apperror.NewCoded(http.StatusBadGateway, "stream_idle_timeout", "upstream stream idle", nil)
}

// UpstreamError wraps a raw response body as the internal cause — never
// let it reach a frontend-facing Message.
func UpstreamError(body []byte) error {
	if len(body) == 0 {
		return nil
	}
	return upstreamError(body)
}

type upstreamError string

func (e upstreamError) Error() string { return string(e) }

// StatusError applies the shared routing convention: an upstream status
// becomes an apperror whose code the application routes on. The
// context_length remap — 400 from the provider but semantically "compact"
// — is checked against the provider's own code and message text BEFORE
// FailureMessage bounds what reaches the frontend; body stays in Cause.
func StatusError(status int, publicMsg, code string, body []byte) error {
	if status == 400 && ContextOverflow(code, publicMsg) {
		return apperror.FromStatus(413, "context length exceeded", UpstreamError(body))
	}
	if (status == 400 || status == 422) && tooManyImages(body) {
		return apperror.FromStatus(413, "too many images in one request for this model", UpstreamError(body))
	}
	return apperror.FromStatus(status, FailureMessage(status, publicMsg, code), UpstreamError(body))
}

// RetryAfter parses a Retry-After header value — integer seconds or an
// HTTP-date — into a delay. Absent or unreadable means the provider
// named no wait.
func RetryAfter(header string) time.Duration {
	s := strings.TrimSpace(header)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil {
		return max(time.Duration(secs)*time.Second, 0)
	}
	if t, err := http.ParseTime(s); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}

// WithRetryAfter stamps a provider-asked wait onto a routing error so the
// turn's retry gate can honor it. A non-AppError passes through untouched.
func WithRetryAfter(err error, d time.Duration) error {
	if d > 0 {
		if ae, ok := err.(*apperror.AppError); ok {
			ae.RetryDelay = d
		}
	}
	return err
}

// ContextOverflow spots context-window rejections across provider
// phrasings — a stable code, or the message fragments OpenAI-compatible
// servers use when they send no code at all ("This model's maximum
// context length is N tokens", llama.cpp/vLLM/LM Studio et al.). One
// shared definition so every adapter gets the 413 compact-remap.
func ContextOverflow(code, msg string) bool {
	s := strings.ToLower(code + " " + msg)
	for _, frag := range []string{
		"context_length", "context length", "context window",
		"maximum context", "maximum number of tokens",
		"prompt is too long", "input is too long",
	} {
		if strings.Contains(s, frag) {
			return true
		}
	}
	return false
}

// tooManyImages spots a refusal over how many images one request carries. A
// request replays every image the thread holds, and only a fold frees them, so
// it takes the same compact-remap as a full context window. Limits differ per
// host and most publish none, so the refusal is what tells. The whole body is
// read: a router wraps the upstream's text in its own envelope. "many-image
// requests" is Anthropic's smaller per-image size limit past 20 images.
func tooManyImages(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, frag := range []string{
		"too many images", "too many input images", "image(s) may be provided", "many-image requests",
	} {
		if strings.Contains(s, frag) {
			return true
		}
	}
	return false
}

// failureMessageMax bounds the toast-facing string — a provider rant
// stays whole in Cause and the diagnostics log instead.
const failureMessageMax = 200

// FailureMessage renders the public text for a rejected request: the
// provider's own message normalized to one bounded line, else a
// code/status fallback so a message-less body still says what happened.
func FailureMessage(status int, msg, code string) string {
	if s := strings.Join(strings.Fields(msg), " "); s != "" {
		if r := []rune(s); len(r) > failureMessageMax {
			s = strings.TrimRight(string(r[:failureMessageMax-1]), " ") + "…"
		}
		return s
	}
	if code != "" {
		return fmt.Sprintf("provider rejected the request (%s)", code)
	}
	return fmt.Sprintf("provider rejected the request (HTTP %d)", status)
}

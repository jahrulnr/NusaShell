package wire

import (
	"context"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestContextErrorPreservesLocalCancellationCause(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  string
	}{
		{"server shutdown", dservice.ErrServerRestarted, "server_shutdown"},
		{"owner stop", dservice.ErrInterruptedByUser, "owner_stopped"},
		{"agent cancel", dservice.ErrInterruptedByAgent, "agent_canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			cancel(tc.cause)
			err := ContextError(ctx)
			if apperror.As(err).StatusCode() != 408 || apperror.TelemetryKind(err) != tc.want {
				t.Fatalf("cancellation = %d/%q, want 408/%q", apperror.As(err).StatusCode(), apperror.TelemetryKind(err), tc.want)
			}
		})
	}
}

func TestFailureMessageMatrix(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		msg, code string
		want      string
	}{
		{"provider message", 400, "invalid reasoning_effort for this model", "", "invalid reasoning_effort for this model"},
		{"code only", 400, "", "MissingSessionID", "provider rejected the request (MissingSessionID)"},
		{"neither", 400, "", "", "provider rejected the request (HTTP 400)"},
		{"neither other status", 502, "", "", "provider rejected the request (HTTP 502)"},
		{"whitespace-only message falls back to code", 429, " \n\t ", "rate_limit", "provider rejected the request (rate_limit)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := FailureMessage(tc.status, tc.msg, tc.code); got != tc.want {
				t.Fatalf("FailureMessage = %q, want %q", got, tc.want)
			}
		})
	}
}

// A toast gets one line: newlines, CRs, and whitespace runs collapse to
// single spaces.
func TestFailureMessageCollapsesWhitespace(t *testing.T) {
	msg := "first line\n\n  second\tline \r\nthird   line"
	want := "first line second line third line"
	if got := FailureMessage(400, msg, ""); got != want {
		t.Fatalf("collapsed = %q, want %q", got, want)
	}
}

// A provider rant is capped for the toast — cut ends with an ellipsis and
// the whole string stays within the cap.
func TestFailureMessageTruncatesLongMessage(t *testing.T) {
	msg := strings.Repeat("word ", 100) // 500 chars
	got := FailureMessage(400, msg, "")
	if r := []rune(got); len(r) > failureMessageMax {
		t.Fatalf("len = %d runes, want <= %d", len(r), failureMessageMax)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated message must end with ellipsis: %q", got)
	}
	if !strings.HasPrefix(got, "word word") {
		t.Fatalf("truncated message lost the prefix: %q", got)
	}
	// Exactly at the cap is left alone.
	msg = strings.Repeat("x", failureMessageMax)
	if got := FailureMessage(400, msg, ""); got != msg {
		t.Fatalf("cap-length message must pass through, got %d runes", len([]rune(got)))
	}
}

// The context_length remap inspects the ORIGINAL provider text — a marker
// sitting past the truncation cap must still route 400 → 413.
func TestStatusErrorRemapSeesUntruncatedMessage(t *testing.T) {
	msg := strings.Repeat("padding ", 50) + "context_length exceeded"
	err := StatusError(400, msg, "", []byte(`{"error":{}}`))
	appErr := apperror.As(err)
	if appErr.StatusCode() != 413 {
		t.Fatalf("status = %d, want 413", appErr.StatusCode())
	}
	if appErr.Error() != "context length exceeded" {
		t.Fatalf("message = %q", appErr.Error())
	}
}

// StatusError surfaces the humanized message and parks the raw body in
// Cause — a message-less body still names the HTTP status.
func TestStatusErrorSurfacesFallbackAndKeepsBody(t *testing.T) {
	body := []byte(`{"model":"x"}`)
	err := StatusError(400, "", "", body)
	appErr := apperror.As(err)
	if appErr.StatusCode() != 400 {
		t.Fatalf("status = %d, want 400", appErr.StatusCode())
	}
	if got := appErr.Error(); got != "provider rejected the request (HTTP 400)" {
		t.Fatalf("message = %q", got)
	}
	if !appErr.IsUpstream() {
		t.Fatal("upstream flag lost")
	}
	if !strings.Contains(appErr.Caused(), `{"model":"x"}`) {
		t.Fatalf("cause lost the raw body: %s", appErr.Caused())
	}
}

// A refusal over the number of images takes the compact-remap in whichever
// words the host uses, also inside a router's envelope. Other refusals that
// mention an image keep their own status.
func TestStatusErrorRemapsTooManyImages(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{400, `{"error":{"message":"Too many images in request: 20, maximum allowed: 10."}}`, 413},
		{400, `{"error":{"message":"At most 1 image(s) may be provided in one request."}}`, 413},
		{400, `{"message":"Too many input images: 4, max allowed: 3"}`, 413},
		{422, `{"error":{"message":"Provider returned error","metadata":{"raw":"too many images and documents: 101 + 0 > 100"}}}`, 413},
		{400, `{"error":{"message":"messages.59: At least one of the image dimensions exceed max allowed size for many-image requests: 2000 pixels"}}`, 413},
		{400, `{"error":{"message":"Could not process image"}}`, 400},
		{429, `{"error":{"message":"too many images per minute"}}`, 429},
	} {
		if got := apperror.As(StatusError(tc.status, "", "", []byte(tc.body))).StatusCode(); got != tc.want {
			t.Errorf("%d %s = %d, want %d", tc.status, tc.body, got, tc.want)
		}
	}
}

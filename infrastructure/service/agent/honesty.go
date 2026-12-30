package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// classifyPromptError maps an agent prompt's failure onto one class.
// A lost session is not a class: the next prompt opens a new session.
// Anything that is not an agent failure is returned unchanged.
func classifyPromptError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := apperror.AgentClass(err); ok {
		return err
	}
	if unknownSession(err) {
		if ae, ok := errors.AsType[apperror.IAppError](err); ok && stockAgentPhrase(ae.Error()) {
			return apperror.New(502, "the agent lost this session", err)
		}
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	// An error that names its own code is a NusaShell contract outcome —
	// forbidden_origin, a contact turn refused before dispatch — not
	// something the agent answered; only uncoded agent failures are classified.
	status, code := appStatus(err)
	if code != "" {
		return err
	}
	if errors.Is(err, acp.ErrProcessExited) || strings.Contains(strings.ToLower(err.Error()), "process exited") {
		return apperror.NewAgentFailure(apperror.AgentClassProcess, 502, "upstream_error", failureWords(err), err, 0)
	}
	words := failureWords(err)
	delay := namedDelayOf(err)
	if delay == 0 {
		delay = resetDelayOf(words, time.Now())
	}
	switch status {
	case 401:
		return apperror.NewAgentFailure(apperror.AgentClassCredential, 401, "agent_credential", words, err, 0)
	case 403:
		return apperror.NewAgentFailure(apperror.AgentClassCredential, 403, "agent_credential", words, err, 0)
	case 402:
		return apperror.NewAgentFailure(apperror.AgentClassQuotaExhausted, 402, "quota_exhausted", words, err, delay)
	case 429:
		return apperror.NewAgentFailure(apperror.AgentClassRateLimited, 429, "upstream_error", words, err, delay)
	case 502:
		return classFromWords(words, err, delay)
	case 0:
		if words == "" {
			return err
		}
		return classFromWords(words, err, delay)
	default:
		return err
	}
}

func classFromWords(words string, err error, delay time.Duration) error {
	switch {
	// A fixed-clock exhaustion is quota-shaped even when the agent also uses
	// rate-limit words; keeping it out of the rate class also keeps long reset
	// waits out of the short automatic-retry path.
	case looksQuota(words):
		return apperror.NewAgentFailure(apperror.AgentClassQuotaExhausted, 402, "quota_exhausted", words, err, delay)
	case looksRate(words):
		return apperror.NewAgentFailure(apperror.AgentClassRateLimited, 429, "upstream_error", words, err, delay)
	case authRequiredCode(err):
		// The agent's own auth-required answer outranks its words: a
		// -32000 anywhere in the chain is a credential failure at 401,
		// whatever the message happens to say.
		return apperror.NewAgentFailure(apperror.AgentClassCredential, 401, "agent_credential", words, err, 0)
	case looksCredential(words):
		return apperror.NewAgentFailure(apperror.AgentClassCredential, 403, "agent_credential", words, err, 0)
	default:
		return apperror.NewAgentFailure(apperror.AgentClassUnknown, 502, "upstream_error", words, err, 0)
	}
}

// authRequiredCode reports whether an ACP auth-required error (-32000)
// sits anywhere in the error chain.
func authRequiredCode(err error) bool {
	for err != nil {
		if acp.IsAuthRequired(err) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func appStatus(err error) (int, string) {
	var typed apperror.IAppError
	if !errors.As(err, &typed) || typed == nil {
		return 0, ""
	}
	return typed.StatusCode(), typed.Code()
}

func unknownSession(err error) bool {
	for err != nil {
		if acp.IsUnknownSession(err) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func failureWords(err error) string {
	var re *acp.RPCError
	if errors.As(err, &re) && strings.TrimSpace(re.Message) != "" {
		return re.Message
	}
	var typed apperror.IAppError
	if errors.As(err, &typed) && typed != nil {
		if !stockAgentPhrase(typed.Error()) {
			return typed.Error()
		}
		if cause := errors.Unwrap(err); cause != nil {
			return failureWords(cause)
		}
		return ""
	}
	if stockAgentPhrase(err.Error()) {
		return ""
	}
	return err.Error()
}

func stockAgentPhrase(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "agent turn failed", "unknown error", "internal error", "agent process exited":
		return true
	default:
		return false
	}
}

func looksRate(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "rate limit") || strings.Contains(l, "too many requests")
}

var (
	timeWindowLimitRe = regexp.MustCompile(`\b\d+(?:\.\d+)?\s*-\s*(?:minute|hour|day|week|month)s?\s+limit\b`)
	usageLimitRe      = regexp.MustCompile(`\b(?:usage|spend|spending|credit|credits|hourly|daily|weekly|monthly)\s+limit\b`)
	hitLimitRe        = regexp.MustCompile(`\b(?:hit|reached|exceeded|exhausted)\s+(?:your\s+|the\s+)?[a-z0-9-]*\s*limit\b`)
	resetClockRe      = regexp.MustCompile(`(?i)\bresets?\s+(?:at\s+)?([0-9]{1,2}):([0-9]{2})\s*([ap]m)?\b(?:\s*\(([^)]+)\))?`)
)

func looksQuota(s string) bool {
	l := strings.ToLower(s)
	// A context ceiling is a request-shape failure, not an account or usage
	// quota — even when the sentence uses the word "limit".
	if strings.Contains(l, "context limit") || strings.Contains(l, "context window") {
		return false
	}
	if strings.Contains(l, "quota") || strings.Contains(l, "billing") || strings.Contains(l, "insufficient_quota") {
		return true
	}
	if timeWindowLimitRe.MatchString(l) || usageLimitRe.MatchString(l) {
		return true
	}
	if hitLimitRe.MatchString(l) && !strings.Contains(l, "rate limit") {
		return true
	}
	return resetClockRe.MatchString(l)
}

// resetDelayOf reads an agent-named reset clock as a delay from now. A clock
// already past today means the next occurrence tomorrow; an unparseable or
// clock with an invalid zone names no delay rather than guessing.
func resetDelayOf(words string, now time.Time) time.Duration {
	m := resetClockRe.FindStringSubmatch(words)
	if m == nil {
		return 0
	}
	hour, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	minute, err := strconv.Atoi(m[2])
	if err != nil || minute > 59 {
		return 0
	}
	switch strings.ToLower(m[3]) {
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "pm":
		if hour != 12 {
			hour += 12
		}
	}
	if hour > 23 {
		return 0
	}
	loc := time.Local
	if zone := strings.TrimSpace(m[4]); zone != "" {
		loaded, err := time.LoadLocation(zone)
		if err != nil {
			return 0
		}
		loc = loaded
	}
	inZone := now.In(loc)
	reset := time.Date(inZone.Year(), inZone.Month(), inZone.Day(), hour, minute, 0, 0, loc)
	if !reset.After(inZone) {
		reset = time.Date(inZone.Year(), inZone.Month(), inZone.Day()+1, hour, minute, 0, 0, loc)
	}
	return reset.Sub(inZone)
}

func looksCredential(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "sign-in") || strings.Contains(l, "signin") || strings.Contains(l, "api key") ||
		strings.Contains(l, "unauthorized") || strings.Contains(l, "credential")
}

func namedDelayOf(err error) time.Duration {
	var delayed interface{ RetryAfter() time.Duration }
	if errors.As(err, &delayed) {
		if d := delayed.RetryAfter(); d > 0 {
			return d
		}
	}
	var re *acp.RPCError
	if !errors.As(err, &re) || len(re.Data) == 0 {
		return 0
	}
	var body struct {
		RetryAfterMs int64 `json:"retryAfterMs"`
		RetryAfter   int64 `json:"retryAfter"`
	}
	if json.Unmarshal(re.Data, &body) != nil {
		return 0
	}
	switch {
	case body.RetryAfterMs > 0:
		return time.Duration(body.RetryAfterMs) * time.Millisecond
	case body.RetryAfter > 0:
		return time.Duration(body.RetryAfter) * time.Second
	default:
		return 0
	}
}

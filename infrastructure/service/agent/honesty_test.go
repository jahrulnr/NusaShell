package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

func TestClassifyPromptErrorKeepsTheAgentsWords(t *testing.T) {
	cases := []struct {
		name          string
		err           error
		class         string
		status        int
		code          string
		words         string
		delay         time.Duration
		delayPositive bool
		exactWords    bool
		none          bool
	}{
		{
			name:          "fox five-hour limit",
			err:           apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: You've hit your 5-hour limit · resets 6:10am (Asia/Jakarta)"}),
			class:         apperror.AgentClassQuotaExhausted,
			status:        402,
			code:          "quota_exhausted",
			words:         "Internal error: You've hit your 5-hour limit · resets 6:10am (Asia/Jakarta)",
			delayPositive: true,
			exactWords:    true,
		},
		{
			name:          "rate words with reset clock",
			err:           apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "You've hit your rate limit · resets 6:10am (Asia/Jakarta)"}),
			class:         apperror.AgentClassQuotaExhausted,
			status:        402,
			code:          "quota_exhausted",
			words:         "You've hit your rate limit · resets 6:10am (Asia/Jakarta)",
			delayPositive: true,
		},
		{
			name:   "usage limit",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "usage limit reached"}),
			class:  apperror.AgentClassQuotaExhausted,
			status: 402,
			code:   "quota_exhausted",
			words:  "usage limit reached",
		},
		{
			name:   "hit your limit",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "You've hit your weekly limit"}),
			class:  apperror.AgentClassQuotaExhausted,
			status: 402,
			code:   "quota_exhausted",
			words:  "You've hit your weekly limit",
		},
		{
			name:          "reset clock",
			err:           apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "capacity resets 6:10am (Asia/Jakarta)"}),
			class:         apperror.AgentClassQuotaExhausted,
			status:        402,
			code:          "quota_exhausted",
			words:         "capacity resets 6:10am (Asia/Jakarta)",
			delayPositive: true,
		},
		{
			name:   "rate limit",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "rate limit exceeded", Data: []byte(`{"retryAfterMs":1500}`)}),
			class:  apperror.AgentClassRateLimited,
			status: 429,
			code:   "upstream_error",
			words:  "rate limit exceeded",
			delay:  1500 * time.Millisecond,
		},
		{
			name:   "quota",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "quota exhausted for this billing account"}),
			class:  apperror.AgentClassQuotaExhausted,
			status: 402,
			code:   "quota_exhausted",
			words:  "quota exhausted",
		},
		{
			name:   "sign-in",
			err:    apperror.New(401, "agent requires sign-in — open Settings → Agents to sign in", nil),
			class:  apperror.AgentClassCredential,
			status: 401,
			code:   "agent_credential",
			words:  "sign-in",
		},
		{
			name:   "forbidden",
			err:    apperror.New(403, "invalid api key", nil),
			class:  apperror.AgentClassCredential,
			status: 403,
			code:   "agent_credential",
			words:  "api key",
		},
		{
			name:   "process",
			err:    apperror.New(502, "agent process exited", acp.ErrProcessExited),
			class:  apperror.AgentClassProcess,
			status: 502,
			code:   "upstream_error",
			words:  "process exited",
		},
		{
			name:   "context limit",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "context limit reached"}),
			class:  apperror.AgentClassUnknown,
			status: 502,
			code:   "upstream_error",
			words:  "context limit reached",
		},
		{
			name:   "context window",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "context window exceeded"}),
			class:  apperror.AgentClassUnknown,
			status: 502,
			code:   "upstream_error",
			words:  "context window exceeded",
		},
		{
			name:   "unknown",
			err:    apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeInternalError, Message: "the compiler exploded"}),
			class:  apperror.AgentClassUnknown,
			status: 502,
			code:   "upstream_error",
			words:  "the compiler exploded",
		},
		{
			name: "lost session",
			err:  apperror.New(502, "agent turn failed", &acp.RPCError{Code: acp.CodeResourceNotFound, Message: "session not found"}),
			none: true,
		},
		{
			name: "model refusal",
			err:  apperror.New(400, "the agent does not offer this model", nil),
			none: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyPromptError(tc.err)
			class, ok := apperror.AgentClass(got)
			if tc.none {
				if ok {
					t.Fatalf("class = %s, want none", class)
				}
				if strings.Contains(got.Error(), "agent turn failed") || strings.Contains(got.Error(), "unknown error") {
					t.Fatalf("message = %q", got.Error())
				}
				return
			}
			if !ok || class != tc.class {
				t.Fatalf("class = %q ok=%v, want %s", class, ok, tc.class)
			}
			ae := apperror.As(got)
			if ae.StatusCode() != tc.status || ae.Code() != tc.code {
				t.Fatalf("status/code = %d %q, want %d %q", ae.StatusCode(), ae.Code(), tc.status, tc.code)
			}
			if tc.exactWords {
				if ae.Error() != tc.words {
					t.Fatalf("message = %q, want exactly %q", ae.Error(), tc.words)
				}
			} else if !strings.Contains(ae.Error(), tc.words) {
				t.Fatalf("message = %q, want it to contain %q", ae.Error(), tc.words)
			}
			if strings.Contains(ae.Error(), "agent turn failed") || ae.Error() == "unknown error" {
				t.Fatalf("message replaced the agent's words: %q", ae.Error())
			}
			var delayed interface{ RetryAfter() time.Duration }
			_ = errors.As(got, &delayed)
			gotDelay := time.Duration(0)
			if delayed != nil {
				gotDelay = delayed.RetryAfter()
			}
			if tc.delayPositive {
				if gotDelay <= 0 {
					t.Fatalf("delay = %s, want a positive reset delay", gotDelay)
				}
			} else if gotDelay != tc.delay {
				t.Fatalf("delay = %s, want %s", gotDelay, tc.delay)
			}
		})
	}
}

func TestResetDelayOfUsesTheNamedZoneAndRollsToTheNextReset(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 2, 8, 0, 0, loc)
	if got, want := resetDelayOf("You've hit your 5-hour limit · resets 6:10am (Asia/Jakarta)", now), 4*time.Hour+2*time.Minute; got != want {
		t.Fatalf("zoned delay = %s, want %s", got, want)
	}
	if got, want := resetDelayOf("resets 6:10am", time.Date(2026, 11, 29, 2, 8, 0, 0, time.Local)), 4*time.Hour+2*time.Minute; got != want {
		t.Fatalf("local delay = %s, want %s", got, want)
	}
	if got, want := resetDelayOf("resets 6:10am (Asia/Jakarta)", time.Date(2026, 11, 29, 7, 0, 0, 0, loc)), 23*time.Hour+10*time.Minute; got != want {
		t.Fatalf("rolled delay = %s, want %s", got, want)
	}
	if got, want := resetDelayOf("resets 18:10 (Asia/Jakarta)", now), 16*time.Hour+2*time.Minute; got != want {
		t.Fatalf("24-hour delay = %s, want %s", got, want)
	}
	if got, want := resetDelayOf("resets 12:00pm (Asia/Jakarta)", now), 9*time.Hour+52*time.Minute; got != want {
		t.Fatalf("noon delay = %s, want %s", got, want)
	}
	if got, want := resetDelayOf("resets 12:00am (Asia/Jakarta)", time.Date(2026, 11, 29, 22, 0, 0, 0, loc)), 2*time.Hour; got != want {
		t.Fatalf("midnight delay = %s, want %s", got, want)
	}
	for _, words := range []string{"resets soon", "resets 25:00 (Asia/Jakarta)", "resets 6:99am (Asia/Jakarta)", "resets 13:30pm (Asia/Jakarta)", "resets 6:10am (Not/AZone)"} {
		if got := resetDelayOf(words, now); got != 0 {
			t.Fatalf("invalid reset %q delay = %s, want 0", words, got)
		}
	}
}

// A prompt the agent rejects is classified on the way out of Prompt.
// Dropping the defer leaves a class-less "agent turn failed".
func TestPromptFailureCarriesAClass(t *testing.T) {
	t.Setenv("FAKE_ACP_PROMPT_ERROR", "quota exhausted on this account")
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := rt.Prompt(ctx, in, nil, nil)
	class, ok := apperror.AgentClass(err)
	if !ok || class != apperror.AgentClassQuotaExhausted {
		t.Fatalf("class = %q ok=%v, err = %v", class, ok, err)
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 402 || ae.Code() != "quota_exhausted" {
		t.Fatalf("status/code = %d %q", ae.StatusCode(), ae.Code())
	}
	if !strings.Contains(ae.Error(), "quota exhausted") || strings.Contains(ae.Error(), "agent turn failed") {
		t.Fatalf("message = %q", ae.Error())
	}
}

func TestPromptFailureClassifiesTheFoxFiveHourLimit(t *testing.T) {
	words := "Internal error: You've hit your 5-hour limit · resets 6:10am (Asia/Jakarta)"
	t.Setenv("FAKE_ACP_PROMPT_ERROR", words)
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := rt.Prompt(ctx, in, nil, nil)
	class, ok := apperror.AgentClass(err)
	if !ok || class != apperror.AgentClassQuotaExhausted {
		t.Fatalf("class = %q ok=%v, err = %v", class, ok, err)
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 402 || ae.Code() != "quota_exhausted" {
		t.Fatalf("status/code = %d %q", ae.StatusCode(), ae.Code())
	}
	if ae.Error() != words {
		t.Fatalf("message = %q, want exactly %q", ae.Error(), words)
	}
	var delayed interface{ RetryAfter() time.Duration }
	if !errors.As(err, &delayed) || delayed.RetryAfter() <= 0 {
		t.Fatalf("retry delay missing or non-positive: %v", err)
	}
}

// An update before the prompt write does not move the clock, and working
// never appears while promptedAt is absent. After the prompt the clock is
// waiting until the first activity, and working from then on: the silence
// after an update is not waiting, and no update ends the clock (D-27).
func TestClockStaysPreparingUntilThePromptIsWritten(t *testing.T) {
	var clocks []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventClock {
			clocks = append(clocks, ev)
		}
	}, nil)
	sink.update(usageUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"early"}}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"usage_update","used":10,"size":100}`))
	if len(clocks) != 0 {
		t.Fatalf("clock before the prompt = %q", clocks[0].Clock())
	}
	sink.markPrompted(1_700_000_000_000)
	if len(clocks) != 1 || clocks[0].Clock() != "waiting" || clocks[0].PromptedAt() != 1_700_000_000_000 || clocks[0].LastUpdateAt() != 0 {
		t.Fatalf("after prompt = clock %q prompted %d updated %d", clocks[0].Clock(), clocks[0].PromptedAt(), clocks[0].LastUpdateAt())
	}
	sink.update(usageUpdate(t, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`))
	if len(clocks) != 2 {
		t.Fatalf("clocks after an update = %d, want waiting then working", len(clocks))
	}
	if clocks[1].Clock() != "working" || clocks[1].PromptedAt() == 0 || clocks[1].LastUpdateAt() == 0 {
		t.Fatalf("working = clock %q prompted %d updated %d", clocks[1].Clock(), clocks[1].PromptedAt(), clocks[1].LastUpdateAt())
	}
	// A report that is not activity, arriving after the agent has spoken,
	// says nothing about the clock — and neither is waiting.
	sink.update(usageUpdate(t, `{"sessionUpdate":"usage_update","used":20,"size":100}`))
	if len(clocks) != 2 || clocks[len(clocks)-1].Clock() != "working" {
		t.Fatalf("last clock = %q (frames %d), want the working one", clocks[len(clocks)-1].Clock(), len(clocks))
	}
	if clocks[1].PromptedAt() == clocks[1].LastUpdateAt() && clocks[1].LastUpdateAt() == 1_700_000_000_000 {
		t.Fatal("lastUpdateAt was copied from promptedAt")
	}
	_ = enum.TurnEventClock
}

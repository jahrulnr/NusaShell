package coretext_test

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// A settled reply with no deliverable answer refuses with the stable
// no-answer code, so a turn classifies its interruption cause from the
// code rather than the error text — and never mistakes it for a transport
// failure. Every refusal branch carries the one code.
func TestEmptyAnswerErrorCarriesNoAnswerCode(t *testing.T) {
	live := context.Background()
	msg, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		blocked string
		finish  enum.FinishReason
		want    int
	}{
		{"empty answer", "", enum.FinishReasonLength, 502},
		{"prompt blocked", "safety", enum.FinishReasonStop, 400},
		{"content filter", "", enum.FinishReasonContentFilter, 400},
	} {
		msg.SetFinishReason(tc.finish)
		refused := coretext.EmptyAnswerError(live, msg, false, tc.blocked, nil)
		if refused == nil {
			t.Fatalf("%s: settled answer-less reply accepted", tc.name)
		}
		ae := apperror.As(refused)
		if ae.Code() != coretext.ErrCodeNoAnswer {
			t.Fatalf("%s: code = %q, want %q", tc.name, ae.Code(), coretext.ErrCodeNoAnswer)
		}
		if ae.StatusCode() != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.name, ae.StatusCode(), tc.want)
		}
	}
}

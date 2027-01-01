package appenhance

import (
	"context"
	"strings"
	"sync"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// fakeText is the utility-model seam: it records the one call and answers
// or fails as the test sets.
type fakeText struct {
	mu     sync.Mutex
	calls  int
	convID string
	system string
	user   string
	answer string
	err    error
}

func (f *fakeText) RunText(_ context.Context, call appconversation.TextCall) (appconversation.TextAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if call.Task != enum.TextTaskEnhance || call.Target != nil {
		return appconversation.TextAnswer{}, apperror.New(500, "enhance ran as "+call.Task.String(), nil)
	}
	f.convID, f.system, f.user = call.ConversationID, prompt.SystemPrompt(call.Task.Prompt(call.Variant)), call.User
	return appconversation.TextAnswer{Text: f.answer}, f.err
}

func (f *fakeText) snapshot() (calls int, convID, system, user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.convID, f.system, f.user
}

func TestEnhanceEachKindSendsItsOwnPrompt(t *testing.T) {
	for _, kind := range []enum.EnhanceKind{
		enum.EnhanceKindPersona, enum.EnhanceKindProject, enum.EnhanceKindGuard,
		enum.EnhanceKindContactBrief, enum.EnhanceKindAutomation,
	} {
		text := &fakeText{answer: "rewritten"}
		app := New(text)
		got, err := app.Enhance(t.Context(), kind, "draft text", "", "")
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if got != "rewritten" {
			t.Fatalf("%s: answer = %q", kind, got)
		}
		_, convID, system, _ := text.snapshot()
		if system != prompt.SystemPrompt("enhance-"+kind.String()) {
			t.Errorf("%s: system prompt is not enhance-%s's", kind, kind)
		}
		if convID != "" {
			t.Errorf("%s: conversation id = %q, want empty", kind, convID)
		}
	}
}

func TestEnhanceUserMessageShape(t *testing.T) {
	limit := aggregate.InstructionLimitOf(enum.EnhanceKindPersona)

	t.Run("with name", func(t *testing.T) {
		text := &fakeText{answer: "ok"}
		if _, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft text", "My  Persona\nName", ""); err != nil {
			t.Fatal(err)
		}
		_, _, _, user := text.snapshot()
		want := "Name: My Persona Name\nLength limit: " + limit.String() + "\n\nDraft:\ndraft text"
		if user != want {
			t.Fatalf("user message = %q, want %q", user, want)
		}
	})

	t.Run("without name", func(t *testing.T) {
		text := &fakeText{answer: "ok"}
		if _, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft text", "  ", ""); err != nil {
			t.Fatal(err)
		}
		_, _, _, user := text.snapshot()
		want := "Length limit: " + limit.String() + "\n\nDraft:\ndraft text"
		if user != want {
			t.Fatalf("user message = %q, want %q", user, want)
		}
	})
}

func TestEnhanceRefusesBeforeCalling(t *testing.T) {
	for _, draft := range []string{"", "   \n\t  "} {
		text := &fakeText{answer: "ok"}
		_, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, draft, "", "")
		if ae := apperror.As(err); ae.StatusCode() != 400 {
			t.Fatalf("draft %q: err = %v, want 400", draft, err)
		}
	}

	over := strings.Repeat("x", aggregate.PersonaInstructionsMax+1)
	text := &fakeText{answer: "ok"}
	_, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, over, "", "")
	if ae := apperror.As(err); ae.StatusCode() != 400 {
		t.Fatalf("over-limit draft: err = %v, want 400", err)
	}
	if calls, _, _, _ := text.snapshot(); calls != 0 {
		t.Fatal("the model was called for a refused draft")
	}
}

func TestEnhanceErrorMapping(t *testing.T) {
	t.Run("deadline is 504", func(t *testing.T) {
		text := &fakeText{err: context.DeadlineExceeded}
		_, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft", "", "")
		if ae := apperror.As(err); ae.StatusCode() != 504 {
			t.Fatalf("err = %v, want 504", err)
		}
	})

	t.Run("coded 409 passes through", func(t *testing.T) {
		unassigned := apperror.NewCoded(409, appconversation.ErrCodeUtilityUnassigned, "no utility model is assigned — Settings → Models", nil)
		text := &fakeText{err: unassigned}
		_, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft", "", "")
		ae := apperror.As(err)
		if ae.StatusCode() != 409 || ae.Code() != appconversation.ErrCodeUtilityUnassigned {
			t.Fatalf("err = %v, want 409 %s", err, appconversation.ErrCodeUtilityUnassigned)
		}
	})

	t.Run("empty answer is 502", func(t *testing.T) {
		text := &fakeText{answer: "  \n "}
		got, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft", "", "")
		if ae := apperror.As(err); ae.StatusCode() != 502 {
			t.Fatalf("err = %v, want 502", err)
		}
		if got != "" {
			t.Fatalf("answer = %q, want none", got)
		}
	})

	t.Run("over-limit answer is 502", func(t *testing.T) {
		over := strings.Repeat("x", aggregate.PersonaInstructionsMax+1)
		text := &fakeText{answer: over}
		got, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft", "", "")
		if ae := apperror.As(err); ae.StatusCode() != 502 {
			t.Fatalf("err = %v, want 502", err)
		}
		if got != "" {
			t.Fatalf("answer = %q, want none — never truncated", got)
		}
	})
}

func TestEnhanceUnwrapsTheAnswer(t *testing.T) {
	text := &fakeText{answer: "```\nBetter instructions.\n```"}
	got, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "draft", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Better instructions." {
		t.Fatalf("answer = %q, want the fence stripped", got)
	}
}

func TestEnhanceKeepsMarksOfAFencedDraft(t *testing.T) {
	// The draft is itself a fenced block, so the model's matching fence is
	// content: the answer is trimmed, never unwrapped.
	text := &fakeText{answer: "```\ncode v2\n```"}
	got, err := New(text).Enhance(t.Context(), enum.EnhanceKindPersona, "```\ncode v1\n```", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "```\ncode v2\n```" {
		t.Fatalf("answer = %q, want the fence kept", got)
	}
}

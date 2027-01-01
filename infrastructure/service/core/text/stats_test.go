package coretext

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeCalls is a drepo.ModelCalls fake capturing recorded rows.
type fakeCalls struct{ recs []valueobject.ModelCall }

func (f *fakeCalls) Record(_ context.Context, c valueobject.ModelCall) error {
	f.recs = append(f.recs, c)
	return nil
}

func (f *fakeCalls) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}

func (f *fakeCalls) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}

func (f *fakeCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *fakeCalls) last(t *testing.T) valueobject.ModelCall {
	t.Helper()
	if len(f.recs) == 0 {
		t.Fatal("no model call recorded")
	}
	return f.recs[len(f.recs)-1]
}

func newConv(t *testing.T) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func prov() *aggregate.Provider {
	p, err := aggregate.NewProvider("p1", "test", "https://api.test", enum.StyleCompletion)
	if err != nil {
		panic(err)
	}
	return &p
}

func pricedModel(t *testing.T) entity.Model {
	t.Helper()
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	// $3 / $15 / $0.30 / $3.75 per 1M — input, output, cache read, cache write.
	pricing, err := valueobject.NewPricing(3, 15, 0.30, 3.75, false)
	if err != nil {
		t.Fatal(err)
	}
	m.SetPricing(pricing)
	return m
}

func TestAttemptRecordsSuccess(t *testing.T) {
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)
	prior, _ := valueobject.NewUsage(40, 5, 3, 10)
	conv.AddUsage(prior) // earlier turns — the delta must exclude them

	type tool struct {
		Name string `json:"name"`
	}
	att := NewAttempt(prov(), pricedModel(t), true, 512, 2, 1, []tool{{"get_time"}})

	if att.messages != 2 || att.tools != 1 || att.toolSchemaBytes == 0 {
		t.Fatalf("request accounting: %+v", att)
	}
	if att.requestBytes != 512 || att.model.ID() != "m1" || !att.stream {
		t.Fatalf("request fields: %+v", att)
	}

	att.MarkFirst()
	first := att.first
	att.MarkFirst() // second mark must not move the sample
	if !att.first.Equal(first) {
		t.Fatal("MarkFirst is not once-only")
	}

	reply, _ := entity.NewMessage(enum.RoleAssistant, "hello")
	reply.SetFinishReason(enum.FinishReasonStop)
	delta, _ := valueobject.NewUsage(100, 900, 30, 50)
	conv.ApplyReply(entity.TextReply{Message: &reply, Usage: delta})

	calls := &fakeCalls{}
	ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
	att.Record(ctx, calls, conv, entity.TextReply{Message: &reply, Usage: delta}, nil)
	rec := calls.last(t)

	if rec.Runtime != enum.RuntimeHarness || rec.RuntimeID != "p1" || rec.Model != "m1" || !rec.Stream || rec.Failed {
		t.Fatalf("identity fields: %+v", rec)
	}
	if rec.ConversationID != "c1" || rec.Purpose != enum.CallPurposeTurn {
		t.Fatalf("purpose/conversation: %+v", rec)
	}
	if rec.StatusCode != 200 || rec.FinishReason != "stop" || rec.Error != "" || rec.ErrorKind != "" {
		t.Fatalf("outcome fields: %+v", rec)
	}
	// Deltas, not the cumulative conversation totals.
	if rec.Input != 100 || rec.CacheRead != 900 || rec.CacheWrite != 30 || rec.Output != 50 {
		t.Fatalf("usage delta not isolated: %+v", rec)
	}
	if rec.RequestBytes != 512 || rec.Messages != 2 || rec.Tools != 1 || rec.ToolSchemaBytes == 0 {
		t.Fatalf("request shape fields: %+v", rec)
	}
	if rec.DurationMS < 0 || rec.TTFTMS < 0 {
		t.Fatalf("timings negative: %+v", rec)
	}
	if rec.At.IsZero() {
		t.Fatalf("attempt start must ride the row: %+v", rec)
	}
	// Priced model: (100*3 + 900*0.30 + 30*3.75 + 50*15) / 1M.
	wantCost := (100*3 + 900*0.30 + 30*3.75 + 50*15) / 1e6
	if rec.CostUSD == nil || *rec.CostUSD != wantCost {
		t.Fatalf("cost = %v, want %v", rec.CostUSD, wantCost)
	}
}

// A model with no price set (all rates zero) records a nil cost — unknown,
// not free — and an untagged context reads as utility.
func TestAttemptUnpricedModelAndUtilityDefault(t *testing.T) {
	conv := newConv(t)
	m, _ := entity.NewModel("m1") // zero pricing
	att := NewAttempt(prov(), m, false, 64, 1, 0, nil)

	calls := &fakeCalls{}
	att.Record(t.Context(), calls, conv, entity.TextReply{}, nil)
	rec := calls.last(t)
	if rec.CostUSD != nil {
		t.Fatalf("unpriced cost = %v, want nil", *rec.CostUSD)
	}
	if rec.Purpose != enum.CallPurposeUtility {
		t.Fatalf("untagged purpose = %q, want utility", rec.Purpose)
	}
}

// The provider's cost decisions and billing service are captured at
// dispatch and ride the row: a ChatGPT plan records no rate-card cost,
// no catalog eligibility, and the chatgpt_plan service; OpenRouter and
// this-machine providers keep the rate card but stay ineligible for
// catalog estimates; an ordinary API provider allows both.
func TestAttemptCostEligibility(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		wantCost bool
		wantElig bool
		wantSvc  enum.ProviderService
	}{
		{"chatgpt plan", "https://chatgpt.com/backend-api/codex", false, false, enum.ServiceChatGPTPlan},
		{"openai api", "https://api.openai.com/v1", true, true, enum.ServiceOpenAIAPI},
		{"openrouter", "https://openrouter.ai/api/v1", true, false, enum.ServiceOther},
		{"this machine", "http://localhost:11434/v1", true, false, enum.ServiceOther},
		{"api provider", "https://api.test", true, true, enum.ServiceOther},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conv := newConv(t)
			p, err := aggregate.NewProvider("p1", "test", c.endpoint, enum.StyleCompletion)
			if err != nil {
				t.Fatal(err)
			}
			usage, _ := valueobject.NewUsage(100, 0, 0, 50)
			att := NewAttempt(&p, pricedModel(t), false, 64, 1, 0, nil)
			calls := &fakeCalls{}
			att.Record(t.Context(), calls, conv, entity.TextReply{Usage: usage}, nil)
			rec := calls.last(t)
			// The usage counters record regardless of the cost verdict.
			if rec.Input != 100 || rec.Output != 50 {
				t.Fatalf("usage counters = %d/%d, want 100/50", rec.Input, rec.Output)
			}
			if c.wantCost {
				if rec.CostUSD == nil {
					t.Fatal("cost = nil, want the rate-card cost")
				}
			} else if rec.CostUSD != nil {
				t.Fatalf("cost = %v, want nil", *rec.CostUSD)
			}
			if rec.EstimateEligible != c.wantElig {
				t.Fatalf("estimate_eligible = %v, want %v", rec.EstimateEligible, c.wantElig)
			}
			if rec.Service != c.wantSvc {
				t.Fatalf("service = %q, want %q", rec.Service, c.wantSvc)
			}
		})
	}
}

func TestAttemptRecordsError(t *testing.T) {
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)

	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, false, 128, 1, 0, nil)
	calls := &fakeCalls{}
	att.Record(t.Context(), calls, conv, entity.TextReply{}, apperror.FromStatus(429, "rate limited", nil))
	rec := calls.last(t)

	if !rec.Failed || rec.StatusCode != 429 {
		t.Fatalf("error status: %+v", rec)
	}
	if rec.ErrorKind != "too_many_requests" || rec.Error != "rate limited" {
		t.Fatalf("error detail: %+v", rec)
	}
	if rec.FinishReason != "" {
		t.Fatalf("failed attempt must not leak a verdict: %+v", rec)
	}
	if rec.TTFTMS != 0 {
		t.Fatalf("unary ttft must be 0: %+v", rec)
	}
	// No usage appended — deltas are zero, not negative.
	if rec.Input != 0 || rec.Output != 0 {
		t.Fatalf("phantom usage on failed attempt: %+v", rec)
	}
	if rec.Tools != 0 || rec.ToolSchemaBytes != 0 {
		t.Fatalf("empty tool list must report zero: %+v", rec)
	}
}

// A failed send that never appended must not inherit an earlier turn's
// finish_reason — the verdict belongs to the message this attempt added.
func TestAttemptDoesNotLeakPriorFinish(t *testing.T) {
	conv := newConv(t)
	reply, _ := entity.NewMessage(enum.RoleAssistant, "earlier")
	reply.SetFinishReason(enum.FinishReasonStop)
	conv.Append(reply)

	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, false, 64, 1, 0, nil)
	calls := &fakeCalls{}
	att.Record(t.Context(), calls, conv, entity.TextReply{}, apperror.New(502, "upstream unreachable", nil))
	rec := calls.last(t)
	if rec.FinishReason != "" {
		t.Fatalf("prior turn's verdict leaked: %+v", rec)
	}
	if rec.ErrorKind != "bad_gateway" {
		t.Fatalf("error_kind: %+v", rec)
	}
}

// A canceled stream commits a partial reply with no verdict — the row
// reports the failure and an empty finish_reason, never "stop".
func TestAttemptPartialCommitHasNoVerdict(t *testing.T) {
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)

	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, true, 64, 1, 0, nil)
	partial, _ := entity.NewMessage(enum.RoleAssistant, "cut off")
	pu, _ := valueobject.NewUsage(10, 0, 0, 4)
	reply := entity.TextReply{Message: &partial, Usage: pu} // partial commit carries no FinishReason
	conv.ApplyReply(reply)

	calls := &fakeCalls{}
	att.Record(t.Context(), calls, conv, reply, apperror.New(408, "request canceled or timed out", nil))
	rec := calls.last(t)
	if !rec.Failed || rec.StatusCode != 408 {
		t.Fatalf("status: %+v", rec)
	}
	if rec.ErrorKind != "request_timeout" || rec.FinishReason != "" {
		t.Fatalf("partial commit must carry no verdict: %+v", rec)
	}
	if rec.Input != 10 || rec.Output != 4 {
		t.Fatalf("partial usage must still count: %+v", rec)
	}
}

func TestAttemptCaptureRawUsageMergesReportedCounters(t *testing.T) {
	forty, zero := 40, 0
	att := &Attempt{}
	att.CaptureRawUsage(valueobject.RawTokenUsage{Input: &forty, CacheRead: &forty})
	att.CaptureRawUsage(valueobject.RawTokenUsage{Input: &zero})
	if att.rawUsage.Input == nil || *att.rawUsage.Input != 0 {
		t.Fatalf("explicit zero did not overwrite input: %+v", att.rawUsage)
	}
	if att.rawUsage.CacheRead == nil || *att.rawUsage.CacheRead != 40 {
		t.Fatalf("an omitted counter must keep the earlier snapshot: %+v", att.rawUsage)
	}
	var nilAtt *Attempt
	nilAtt.CaptureRawUsage(valueobject.RawTokenUsage{Input: &zero})
}

func TestAttemptRecordNeverPanics(t *testing.T) {
	conv := newConv(t)
	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, false, 64, 1, 0, nil)
	att.Record(t.Context(), nil, conv, entity.TextReply{}, nil) // no store — silent
	calls := &fakeCalls{}
	att.Record(t.Context(), calls, nil, entity.TextReply{}, nil) // no conversation — silent
	var nilAtt *Attempt
	nilAtt.MarkFirst()
	nilAtt.Record(t.Context(), calls, conv, entity.TextReply{}, nil) // nil receiver — silent
	if len(calls.recs) != 0 {
		t.Fatal("nothing may be recorded")
	}
}

func TestAttemptTTFTMeasuresFirstEvent(t *testing.T) {
	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, true, 64, 1, 0, nil)
	att.start = att.start.Add(-50 * time.Millisecond)
	att.MarkFirst()
	if got := att.ttft(); got < 50*time.Millisecond {
		t.Fatalf("ttft = %v, want >= 50ms", got)
	}
}

// The stored error message is bounded whatever the upstream said.
func TestAttemptErrorMessageCut(t *testing.T) {
	conv := newConv(t)
	m, _ := entity.NewModel("m1")
	att := NewAttempt(prov(), m, false, 64, 1, 0, nil)
	long := string(make([]byte, 0, 600))
	for range 600 {
		long += "x"
	}
	calls := &fakeCalls{}
	att.Record(t.Context(), calls, conv, entity.TextReply{}, apperror.New(502, long, nil))
	rec := calls.last(t)
	if n := len([]rune(rec.Error)); n != valueobject.ModelCallErrorRunes {
		t.Fatalf("error runes = %d, want %d", n, valueobject.ModelCallErrorRunes)
	}
}

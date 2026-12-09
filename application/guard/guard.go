// Package appguard is the guard use case (ADR-0015 §4): one model call
// per checkpoint asking whether a contact's behalf may proceed, every
// decision written to the audit log. Check never fails the turn it
// serves — anything it cannot judge escalates to the owner.
package appguard

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// Generator asks a provider model for one plain-text answer and answers
// the tokens it reported — the guard's one call.
type Generator func(ctx context.Context, convID, providerID, modelID, system, user string) (string, valueobject.Usage, error)

// subjectRunes bounds what the guard reads whole; longer subjects
// escalate without a call rather than being clipped into a false allow.
const subjectRunes = 12000

// App is the guard use case.
type App struct {
	audit    drepo.GuardAudit
	generate Generator
	model    func() (providerID, modelID string)
	timeout  time.Duration
	now      func() time.Time
	newID    func() string
	log      *slog.Logger
}

// New wires the use case. model is read on every check, so a Settings
// change applies at once; an empty answer means no guard model and every
// check escalates. The call timeout is 20s.
func New(audit drepo.GuardAudit, generate Generator, model func() (providerID, modelID string), log *slog.Logger) *App {
	if log == nil {
		log = slog.Default()
	}
	return &App{
		audit: audit, generate: generate, model: model,
		timeout: 20 * time.Second, now: time.Now,
		newID: func() string {
			id, err := valueobject.NewID("guard", "")
			if err != nil {
				return ""
			}
			return id.String()
		},
		log: log,
	}
}

// Check asks the guard about one checkpoint and records the decision. It
// never fails: no guard model, an error, the timeout, or an unparsable
// answer is escalate with Failed set (fail closed, ADR-0015 §4); a subject
// longer than 12000 runes is escalate without a model call (Failed false,
// reason "too long for the guard to read whole"). An audit write failure
// is logged and the decision still stands.
func (a *App) Check(ctx context.Context, q valueobject.GuardQuery) valueobject.GuardDecision {
	providerID, modelID := "", ""
	if a.model != nil {
		providerID, modelID = a.model()
	}
	modelName := ""
	if providerID != "" && modelID != "" {
		modelName = providerID + "/" + modelID
	}
	decision := valueobject.GuardDecision{
		ID:    a.newID(),
		Model: modelName,
	}
	switch {
	case utf8.RuneCountInString(q.Subject) > subjectRunes:
		decision.Verdict = enum.GuardEscalate
		decision.Reason = "too long for the guard to read whole"
	case modelName == "":
		decision.Verdict = enum.GuardEscalate
		decision.Reason = "no guard model is assigned"
		decision.Failed = true
	case a.generate == nil:
		decision.Verdict = enum.GuardEscalate
		decision.Reason = "guard call failed"
		decision.Failed = true
	default:
		callCtx, cancel := context.WithTimeout(ctx, a.timeout)
		start := time.Now()
		text, usage, err := a.generate(valueobject.WithCallPurpose(callCtx, enum.CallPurposeGuard), q.ConversationID, providerID, modelID, systemPrompt(q), userText(q))
		decision.LatencyMS = time.Since(start).Milliseconds()
		cancel()
		decision.InputTokens = usage.InputTokens()
		decision.OutputTokens = usage.OutputTokens()
		switch {
		case err != nil:
			decision.Verdict = enum.GuardEscalate
			decision.Reason = "guard call failed"
			decision.Failed = true
		default:
			verdict, reason, ok := valueobject.ParseGuardAnswer(text)
			if !ok {
				decision.Verdict = enum.GuardEscalate
				decision.Reason = "guard answer was not understood"
				decision.Failed = true
			} else {
				decision.Verdict = verdict
				decision.Reason = reason
			}
		}
	}
	a.record(ctx, q, decision)
	return decision
}

// record writes the decision's audit row under a context that survives
// the turn's own cancellation — the decision stands whether or not the
// row lands. A failure is logged; the decision returned to the turn
// still stands.
func (a *App) record(ctx context.Context, q valueobject.GuardQuery, d valueobject.GuardDecision) {
	if a.audit == nil {
		return
	}
	rec := valueobject.GuardRecord{
		ID:             d.ID,
		At:             a.now(),
		ConversationID: q.ConversationID,
		Channel:        q.Channel,
		ContactID:      q.ContactID,
		ContactName:    q.ContactName,
		Checkpoint:     q.Checkpoint,
		Verdict:        d.Verdict,
		Reason:         d.Reason,
		Failed:         d.Failed,
		LatencyMS:      d.LatencyMS,
		InputTokens:    d.InputTokens,
		OutputTokens:   d.OutputTokens,
		Model:          d.Model,
	}
	if err := a.audit.Record(context.WithoutCancel(ctx), rec); err != nil {
		a.log.Warn("could not record a guard decision", "decision", d.ID, "error", err)
	}
}

// Resolve settles an escalation with the owner's answer.
func (a *App) Resolve(ctx context.Context, decisionID string, res enum.GuardResolution) error {
	if _, ok := enum.ParseGuardResolution(string(res)); !ok {
		return apperror.New(400, "unknown guard resolution", nil)
	}
	if a.audit == nil {
		return apperror.New(503, "guard audit is unavailable", nil)
	}
	return a.audit.Resolve(ctx, decisionID, res)
}

// Decisions lists the audit log newest first. The limit defaults to 100
// and is capped at 500.
func (a *App) Decisions(ctx context.Context, q drepo.GuardAuditQuery) ([]valueobject.GuardRecord, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if q.Limit > 500 {
		q.Limit = 500
	}
	if a.audit == nil {
		return []valueobject.GuardRecord{}, nil
	}
	return a.audit.List(ctx, q)
}

// systemPrompt is the shipped guard instructions plus the policy's own
// instructions for this contact.
func systemPrompt(q valueobject.GuardQuery) string {
	p := strings.TrimSpace(q.Prompt)
	if p == "" {
		p = "None beyond the above."
	}
	return prompt.SystemPrompt("guard") + "\n\n## The owner's instructions for this contact\n\n" + p
}

// userText renders one guard record exactly as the guard prompt
// describes it: the subject fenced as data, its own closing fence
// neutralized so it cannot end the subject early.
func userText(q valueobject.GuardQuery) string {
	name := q.ContactName
	if name == "" {
		name = "an unknown sender"
	}
	brief := strings.Join(strings.Fields(q.Brief), " ")
	if brief == "" {
		brief = "none"
	}
	subject := strings.ReplaceAll(q.Subject, "SUBJECT>>>", "SUBJECT> > >")
	lines := []string{
		"checkpoint: " + string(q.Checkpoint),
		"contact: " + name + " (policy: " + q.Policy + ")",
	}
	if q.GroupName != "" {
		lines = append(lines, "audience: the group \""+q.GroupName+"\"")
	}
	lines = append(lines, "brief: "+brief)
	if q.Checkpoint == enum.GuardReply {
		lines = append(lines, "sensitive: "+q.Sensitive)
	}
	lines = append(lines, "<<<SUBJECT", subject, "SUBJECT>>>")
	return strings.Join(lines, "\n")
}

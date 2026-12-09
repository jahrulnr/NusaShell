package job

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// GuardChecker is the guard use case as a turn uses it (application/guard).
type GuardChecker interface {
	Check(ctx context.Context, q valueobject.GuardQuery) valueobject.GuardDecision
	Resolve(ctx context.Context, decisionID string, res enum.GuardResolution) error
}

// GuardOwner brings guard escalations to the owner's own chat
// (application/channel).
type GuardOwner interface {
	AskOwnerGuard(ctx context.Context, convID string, req valueobject.ApprovalRequest)
	GuardResolved(requestID string)
}

// guardScope is one channel turn's guard state: the prefilled query
// every checkpoint shares, which checkpoints are on, the contact's
// request text, and whether a sensitive action ran (or, on an ACP turn,
// may have run unseen). Bound into the turn's context by
// bindContactAccess; nil outside a scoped channel turn. The mutex
// guards asked/request fields touched from the turn's goroutines — ACP
// approvals arrive on the runtime's goroutines.
type guardScope struct {
	base        valueobject.GuardQuery
	checkpoints valueobject.GuardCheckpoints
	guardRules  valueobject.GuardRules
	request     string
	mu          sync.Mutex
	touched     bool
	unknown     bool
}

func newGuardScope(convID string, source valueobject.ChatSource, adm aggregate.Admission) *guardScope {
	base := valueobject.GuardQuery{
		ConversationID: convID,
		Channel:        source.Channel,
		Brief:          adm.Brief().Register,
		Prompt:         adm.Access.Guard.Prompt,
	}
	if adm.Contact != nil {
		base.ContactID = adm.Contact.ID()
		base.ContactName = adm.Contact.Name()
		base.Policy = adm.Contact.Policy().String()
	} else {
		base.Policy = string(valueobject.ContactPolicyGuest)
		base.ContactName = source.Sender
		if base.ContactName == "" && source.Actor != nil && len(source.Actor.Identities) > 0 {
			base.ContactName = source.Actor.Identities[0].ExternalID
		}
	}
	if adm.Group != nil {
		base.GroupName = adm.Group.Name()
		if base.GroupName == "" {
			base.GroupName = adm.Group.ChatID()
		}
	}
	return &guardScope{
		base:        base,
		checkpoints: adm.Access.Guard.GuardCheckpoints,
		guardRules:  adm.Access.Guard,
	}
}

// on reports whether this turn's checkpoint asks the guard.
func (s *guardScope) on(c enum.GuardCheckpoint) bool { return s.checkpoints.On(c) }

// markTouched records that a sensitive action ran (or will run) this turn.
func (s *guardScope) markTouched() {
	s.mu.Lock()
	s.touched = true
	s.mu.Unlock()
}

// markUnknown records that this turn may have run actions NusaShell
// cannot see (an ACP agent's own tools).
func (s *guardScope) markUnknown() {
	s.mu.Lock()
	s.unknown = true
	s.mu.Unlock()
}

// sensitive answers the reply checkpoint's "yes/no/unknown": yes when a
// sensitive action ran, unknown when one may have run unseen.
func (s *guardScope) sensitive() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.touched:
		return "yes"
	case s.unknown:
		return "unknown"
	default:
		return "no"
	}
}

// setRequest records the contact's message text for this turn — the tool
// checkpoint quotes it as what led to the call.
func (s *guardScope) setRequest(text string) {
	s.mu.Lock()
	s.request = text
	s.mu.Unlock()
}

// requestText reads the recorded request.
func (s *guardScope) requestText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.request
}

// query copies the turn's base query with this checkpoint's subject.
func (s *guardScope) query(checkpoint enum.GuardCheckpoint, subject, sensitive string) valueobject.GuardQuery {
	q := s.base
	q.Checkpoint = checkpoint
	q.Subject = subject
	q.Sensitive = sensitive
	return q
}

type guardScopeCtxKey struct{}

func withGuardScope(ctx context.Context, s *guardScope) context.Context {
	return context.WithValue(ctx, guardScopeCtxKey{}, s)
}

func guardScopeFrom(ctx context.Context) *guardScope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(guardScopeCtxKey{}).(*guardScope)
	return s
}

// guardContactName is who an escalation is about, display form.
func guardContactName(q valueobject.GuardQuery) string {
	if strings.TrimSpace(q.ContactName) != "" {
		return q.ContactName
	}
	return "an unknown sender"
}

// appendGuardDeclinedNotice writes the system line a declined reply
// leaves in the room — the way the binding-fallback notice does — so
// the owner sees the reply was held and the next turn's model knows it
// was never delivered. The reply itself stays in history.
func (d Deps) appendGuardDeclinedNotice(ctx context.Context, convID string, conv *aggregate.Conversation, scope *guardScope) error {
	content := "The reply above was not sent to " + guardContactName(scope.base) + ": the guard declined it."
	msg, err := entity.NewMessage(enum.RoleUser, content)
	if err != nil {
		return err
	}
	msg.SetUserType(enum.LLMUserTypeSystem)
	conv.Append(msg)
	_, err = d.Convs.AppendMessage(ctx, convID, msg)
	return err
}

// guardActionFor maps a sensitive category to the approval action a
// synthetic escalation carries: exec runs a command, network egress
// fetches, everything else is other.
func guardActionFor(category string) enum.ToolAction {
	switch category {
	case "exec":
		return enum.ToolActionExecute
	case "network_egress":
		return enum.ToolActionFetch
	default:
		return enum.ToolActionOther
	}
}

// guardEscalationTimeout is how long an escalation waits for the owner
// before it lapses into a deny; Deps.GuardEscalationTimeout overrides.
func (d Deps) guardEscalationTimeout() time.Duration {
	if d.GuardEscalationTimeout > 0 {
		return d.GuardEscalationTimeout
	}
	return 30 * time.Minute
}

// resolveGuard settles a decision's audit row with the escalation's
// outcome. A decision with no audit row (the guard was unavailable)
// records nothing. Failures are logged; the turn's verdict stands.
func (d Deps) resolveGuard(ctx context.Context, dec valueobject.GuardDecision, res enum.GuardResolution) {
	if d.Guard == nil || dec.ID == "" {
		return
	}
	if err := d.Guard.Resolve(context.WithoutCancel(ctx), dec.ID, res); err != nil && d.Log != nil {
		d.Log.Warn("could not record a guard resolution", "decision", dec.ID, "error", err)
	}
}

// escalateToOwner asks the owner about one guard escalation through the
// approval broker: the request is marked as a guard escalation, shown on
// the web, and sent to the owner's own chat — never the contact's. No
// answer within GuardEscalationTimeout is a deny ("expired"); the turn's
// own cancellation returns its error. The outcome lands on the decision's
// audit row.
func (d Deps) escalateToOwner(ctx context.Context, convID string, dec valueobject.GuardDecision, q valueobject.GuardQuery, req valueobject.ApprovalRequest, emit event.TurnEventHandler) (string, bool, error) {
	req = req.WithGuardEscalation(valueobject.GuardEscalation{
		Checkpoint: q.Checkpoint,
		Contact:    guardContactName(q),
		Reason:     dec.Reason,
	})
	if d.Approvals == nil {
		d.resolveGuard(ctx, dec, enum.GuardExpired)
		return "", false, nil
	}
	if d.GuardOwner != nil {
		d.GuardOwner.AskOwnerGuard(ctx, convID, req)
	}
	waitCtx, cancel := context.WithTimeout(ctx, d.guardEscalationTimeout())
	optionID, err := d.Approvals.ask(waitCtx, convID, req, emit)
	cancel()
	if d.GuardOwner != nil {
		d.GuardOwner.GuardResolved(req.ID())
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", false, err
		}
		d.resolveGuard(ctx, dec, enum.GuardExpired)
		return "", false, nil
	}
	allowed := false
	if opt, ok := req.Option(optionID); ok && opt.Choice.Allows() {
		allowed = true
	}
	res := enum.GuardDenied
	if allowed {
		res = enum.GuardAllowed
	}
	d.resolveGuard(ctx, dec, res)
	return optionID, allowed, nil
}

// guardSyntheticRequest builds the owner-facing request for a checkpoint
// that has no request of its own (input, harness tool, reply): Allow and
// Deny, the subject bounded for display.
func guardSyntheticRequest(dec valueobject.GuardDecision, q valueobject.GuardQuery, action enum.ToolAction) valueobject.ApprovalRequest {
	id := dec.ID
	if minted, err := valueobject.NewID("guard", ""); err == nil {
		id = minted.String()
	}
	title := "Guard: " + guardContactName(q) + " — " + string(q.Checkpoint) + ": " + dec.Reason
	subject := q.Subject
	if utf8.RuneCountInString(subject) > 2000 {
		subject = strings.TrimSpace(string([]rune(subject)[:1999])) + "…"
	}
	req, _ := valueobject.NewApprovalRequest(id, "", title, subject, action, []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	})
	return req
}

// guardDecide runs one checkpoint for a scoped turn. An off checkpoint
// (or no scope) allows without asking. A nil Guard with the checkpoint
// on is fail-closed: a synthetic escalate decision goes to the owner.
// supplied, when set, is the request escalateToOwner puts to the owner
// (an ACP agent's own permission request); otherwise one is synthesized
// with the given action. It answers whether the action may proceed, the
// owner's chosen option id when one was picked, and the turn's own
// cancellation error when the wait died with the turn.
func (d Deps) guardDecide(ctx context.Context, scope *guardScope, q valueobject.GuardQuery, supplied *valueobject.ApprovalRequest, action enum.ToolAction, emit event.TurnEventHandler) (allowed bool, optionID string, err error) {
	if scope == nil || !scope.on(q.Checkpoint) {
		return true, "", nil
	}
	var dec valueobject.GuardDecision
	if d.Guard == nil {
		dec = valueobject.GuardDecision{Verdict: enum.GuardEscalate, Reason: "guard unavailable", Failed: true}
	} else {
		dec = d.Guard.Check(ctx, q)
	}
	switch dec.Verdict {
	case enum.GuardAllow:
		return true, "", nil
	case enum.GuardDeny:
		return false, "", nil
	}
	req := valueobject.ApprovalRequest{}
	if supplied != nil {
		req = *supplied
	} else {
		req = guardSyntheticRequest(dec, q, action)
	}
	optionID, allowed, err = d.escalateToOwner(ctx, q.ConversationID, dec, q, req, emit)
	return allowed, optionID, err
}

package job

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// GuardChecker is the guard use case as a turn uses it (application/guard).
type GuardChecker interface {
	Check(ctx context.Context, q valueobject.GuardQuery) valueobject.GuardDecision
}

// guardScope is one channel turn's guard state: the prefilled query
// every checkpoint shares, which checkpoints are on, the contact's
// request text, and whether a sensitive action ran (or, on an ACP turn,
// may have run unseen). Bound into the turn's context by
// bindContactAccess; nil outside a scoped channel turn. The mutex
// guards the request text and the touched/unknown flags, written from the
// turn's goroutines — ACP approvals arrive on the runtime's goroutines.
type guardScope struct {
	base        valueobject.GuardQuery
	checkpoints valueobject.GuardCheckpoints
	guardRules  valueobject.GuardRules
	request     string
	mu          sync.Mutex
	touched     bool
	unknown     bool
	// inputDenied is the input checkpoint's denial for this turn, when it
	// had one: the whole turn serves a request the guard refused, so every
	// tool call is refused and the model reads why.
	inputDenied *valueobject.GuardFeedback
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

// denyInput records that the input checkpoint denied this turn's message.
func (s *guardScope) denyInput(fb valueobject.GuardFeedback) {
	s.mu.Lock()
	s.inputDenied = &fb
	s.mu.Unlock()
}

// inputDenial answers the turn's input denial, nil when the message passed.
func (s *guardScope) inputDenial() *valueobject.GuardFeedback {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inputDenied == nil {
		return nil
	}
	fb := *s.inputDenied
	return &fb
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

// appendGuardFeedback writes a guard denial into the room as a system line
// carrying its record (ADR-0015 §4): the harness model reads the rendered
// feedback as history; the web draws the line from the record. It is never
// the owner's words and never reaches a channel.
func (d Deps) appendGuardFeedback(ctx context.Context, convID string, conv *aggregate.Conversation, fb valueobject.GuardFeedback) (entity.Message, error) {
	msg, err := entity.NewMessage(enum.RoleUser, fb.Text())
	if err != nil {
		return entity.Message{}, err
	}
	msg.SetUserType(enum.LLMUserTypeSystem)
	msg.SetGuardFeedback(fb)
	conv.Append(msg)
	if _, err := d.Convs.AppendMessage(ctx, convID, msg); err != nil {
		return entity.Message{}, err
	}
	return msg, nil
}

// guardDecide runs one checkpoint for a scoped turn. An off checkpoint
// (or no scope) allows without asking. A nil Guard with the checkpoint on
// is fail-closed: a deny with no audit row. It answers the denial as
// feedback, nil when the guard allowed.
func (d Deps) guardDecide(ctx context.Context, scope *guardScope, q valueobject.GuardQuery) *valueobject.GuardFeedback {
	if scope == nil || !scope.on(q.Checkpoint) {
		return nil
	}
	var dec valueobject.GuardDecision
	if d.Guard == nil {
		dec = valueobject.GuardDecision{Verdict: enum.GuardDeny, Reason: "guard unavailable", Failed: true}
	} else {
		dec = d.Guard.Check(ctx, q)
	}
	if dec.Verdict == enum.GuardAllow {
		return nil
	}
	fb := dec.Feedback(q.Checkpoint)
	return &fb
}

// GuardRelayedCall is the guard one bundled MCP call gets inside the
// relay (ADR-0015 §4): the turn's scope decides, and the call's own real
// server and tool name the subject — never the per-turn alias the agent
// reported. "" lets the call run; anything else is the refusal the agent
// reads as the call's failed result. A turn with no scope never reaches
// here, and an input-denied turn's refusal is its own feedback, with no
// guard call and no touch.
func (d Deps) GuardRelayedCall(ctx, turn context.Context, server, tool string, args json.RawMessage) string {
	scope := guardScopeFrom(turn)
	if scope == nil {
		return ""
	}
	if denial := scope.inputDenial(); denial != nil {
		return denial.ForTool().Text()
	}
	category, sensitive := guardSensitiveServer(server, "", scope.guardRules)
	if !sensitive {
		return ""
	}
	scope.markTouched()
	name := "mcp__" + server + "__" + tool
	subject := "tool: " + name + " (" + category + ")\narguments: " + string(args) + "\nrequest: " + scope.requestText()
	if fb := d.guardDecide(ctx, scope, scope.query(enum.GuardTool, subject, "")); fb != nil {
		return fb.Text()
	}
	return ""
}

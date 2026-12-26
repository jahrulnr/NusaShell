package appcontact

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// PolicyView is one access policy as the owner sees it.
type PolicyView struct {
	ID      string                  `json:"id"`
	BuiltIn bool                    `json:"builtIn"`
	Rules   valueobject.AccessRules `json:"rules"`
}

// policy answers a built-in policy from code or a stored one from the
// repository.
func (a *App) policy(ctx context.Context, id valueobject.PolicyID) (aggregate.AccessPolicy, error) {
	if p, ok := aggregate.BuiltinAccessPolicy(id); ok {
		return p, nil
	}
	return a.access.Policy(ctx, id)
}

// policyID parses an owner-supplied policy id and checks it names a policy
// the installation knows. Unknown or malformed ids are a 400; storage
// failures pass through unchanged.
func (a *App) policyID(ctx context.Context, raw string) (valueobject.PolicyID, error) {
	id, ok := valueobject.ParseContactPolicy(raw)
	if !ok {
		return "", apperror.New(400, "unknown contact policy", nil)
	}
	if _, err := a.policy(ctx, id); err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return "", apperror.New(400, "unknown contact policy", err)
		}
		return "", err
	}
	return id, nil
}

// Policies lists the built-ins in their fixed order, then the stored
// owner-defined policies.
func (a *App) Policies(ctx context.Context) ([]PolicyView, error) {
	out := make([]PolicyView, 0, 8)
	for _, id := range []valueobject.PolicyID{
		valueobject.ContactPolicyOwner,
		valueobject.ContactPolicyTrusted,
		valueobject.ContactPolicyGuest,
		valueobject.ContactPolicyBlocked,
	} {
		p, _ := aggregate.BuiltinAccessPolicy(id)
		out = append(out, PolicyView{ID: id.String(), BuiltIn: true, Rules: p.Rules()})
	}
	stored, err := a.access.Policies(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range stored {
		out = append(out, PolicyView{ID: p.ID().String(), BuiltIn: false, Rules: p.Rules()})
	}
	return out, nil
}

// SavePolicy creates or replaces an owner-defined policy. Built-in ids are
// read-only and rejected. A change to the guard checkpoints is audited
// against the stored set — none for a policy that does not exist yet,
// matching the opt-in default a new policy gets (#127).
func (a *App) SavePolicy(ctx context.Context, id string, rules valueobject.AccessRules) (PolicyView, error) {
	p, err := aggregate.NewAccessPolicy(valueobject.PolicyID(id), rules)
	if err != nil {
		return PolicyView{}, bad(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	before := valueobject.NoGuardCheckpoints
	old, err := a.access.Policy(ctx, p.ID())
	if err == nil {
		before = old.Rules().Guard.GuardCheckpoints
	} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return PolicyView{}, err
	}
	audit := a.guardChange(enum.GuardScopePolicy, p.ID().String(), before, p.Rules().Guard.GuardCheckpoints)
	if err := a.access.SavePolicy(ctx, p, audit); err != nil {
		return PolicyView{}, err
	}
	return PolicyView{ID: p.ID().String(), BuiltIn: false, Rules: p.Rules()}, nil
}

// CodeSenderRefused marks a turn whose sender is no longer admitted: turned
// Off, blocked, or removed after the message was accepted. The chat gets no
// text about it, as it would for a message that arrived just now.
const CodeSenderRefused = "sender_refused"

// AuthorizeTurn re-resolves a channel turn's asserted sender identities
// into a fresh admission at execution time — the queued record carries who
// the channel verified, never a grant snapshot, so a policy tightened
// since acceptance still applies. A source without a verified actor, or
// one whose sender is no longer admitted, is refused.
func (a *App) AuthorizeTurn(ctx context.Context, source valueobject.ChatSource) (aggregate.Admission, error) {
	actor := source.Actor
	if source.Channel == "" || actor == nil || actor.ChatID == "" || len(actor.Identities) == 0 {
		return aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "channel sender could not be verified", nil)
	}
	for _, id := range actor.Identities {
		if id.Channel != source.Channel {
			return aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "channel sender could not be verified", nil)
		}
	}
	adm, err := a.Resolve(ctx, ResolveInput{Channel: source.Channel, Sender: actor.Identities, ChatID: actor.ChatID, Group: actor.Group, SenderName: source.Sender})
	if err != nil {
		return aggregate.Admission{}, err
	}
	if !adm.Admit {
		return aggregate.Admission{}, apperror.NewCoded(403, CodeSenderRefused, "channel contact is no longer admitted", nil)
	}
	return adm, nil
}

// ClaimTurn spends one turn of the admitted contact's daily quota. A known
// contact counts under its canonical id — across channels and rooms — and
// an unresolved sender under its asserted channel identity. Call only
// after AuthorizeTurn admitted the turn.
func (a *App) ClaimTurn(ctx context.Context, source valueobject.ChatSource, admission aggregate.Admission) error {
	actor := source.Actor
	if actor == nil || len(actor.Identities) == 0 {
		return apperror.NewCoded(403, "channel_access", "channel sender could not be verified", nil)
	}
	key := "guest:" + source.Channel + ":" + actor.Identities[0].ExternalID
	if admission.Contact != nil {
		key = "contact:" + admission.Contact.ID()
	}
	ok, err := a.access.ClaimTurn(ctx, key, a.now().In(time.Local).Format("2006-01-02"), admission.Access.TurnsPerDay)
	if err != nil {
		return err
	}
	if !ok {
		return apperror.NewCoded(429, "contact_turn_quota", "this contact has reached the daily turn limit", nil)
	}
	return nil
}

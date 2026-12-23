package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// steerAdmits decides whether a channel input may fold into the running turn
// whose access is turnAccess (ADR-0015 §7): the sender's own access must
// cover the turn's, the sender carries no quota, the turn is not
// input-denied, and the sender's input checkpoint (when on) allows the text —
// judged now and recorded under the sender.
//
// It is the mailbox gate a Send turn binds: everything else about the fold —
// the reply's routing, the tool and reply checkpoints — stays the running
// turn's, which the access comparison keeps no broader than the sender's own.
func (d Deps) steerAdmits(ctx context.Context, convID string, turnAccess valueobject.AccessRules, turnScope *guardScope, in valueobject.UserInput) bool {
	if in.Chat == nil || in.Chat.Actor == nil {
		return false
	}
	// A turn whose input was denied serves a request the guard refused;
	// nothing folds into it (ADR-0015 §4).
	if turnScope != nil && turnScope.inputDenial() != nil {
		return false
	}
	if d.Contacts == nil {
		return false
	}
	adm, err := d.Contacts.AuthorizeTurn(ctx, *in.Chat)
	if err != nil {
		return false
	}
	// A fold starts no turn, so it could not claim the sender's quota: a
	// limited sender waits in the queue, where the claim happens.
	if adm.Access.TurnsPerDay > 0 {
		return false
	}
	// The running turn's folders are already resolved, so the sender's @room
	// grant is resolved the same way before the comparison: the two sides
	// must speak about the same folder.
	roomDir := ""
	if d.Convs != nil {
		if conv, cerr := d.Convs.Load(ctx, convID); cerr == nil {
			roomDir = d.chatRoomDir(conv)
		}
	}
	if !turnAccess.Within(adm.Access.ForRoom(roomDir)) {
		return false
	}
	scope := newGuardScope(convID, *in.Chat, adm)
	asked := in.Chat.Asked(in.Text)
	scope.setRequest(asked)
	return d.guardDecide(ctx, scope, scope.query(enum.GuardInput, asked, "")) == nil
}

// ownerTurnAccess is what a turn no channel contact started runs with: the
// owner's full rights. Only an unrestricted sender is within it, so only the
// owner folds into a web/owner turn.
func ownerTurnAccess() valueobject.AccessRules {
	if p, ok := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner); ok {
		return p.Rules()
	}
	return valueobject.AccessRules{}
}

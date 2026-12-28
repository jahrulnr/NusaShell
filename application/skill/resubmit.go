package skill

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ResubmitDeps are what submitting a refused build again needs.
type ResubmitDeps struct {
	Convs   drepo.Conversation
	Builds  drepo.SkillBuildOutcomes
	Running func(roomID string) bool // the room has a running or queued turn
	// Submit runs one recorded skill_manage call again in the room's name.
	Submit func(ctx context.Context, call entity.ToolCall) error
}

// ResubmitBuild submits a builder room's last refused create again, exactly
// as the builder wrote it, and answers the outcome that leaves. The same
// recorded call runs through the same tool and the same rules — no model
// call — so a refusal the library's room caused can succeed once there is
// room again.
func ResubmitBuild(ctx context.Context, deps ResubmitDeps, roomID string) (drepo.SkillBuildOutcome, error) {
	conv, err := deps.Convs.Load(ctx, roomID)
	if err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	if conv.Build().IsZero() {
		return drepo.SkillBuildOutcome{}, apperror.New(404, "no such skill build", nil)
	}
	if deps.Running != nil && deps.Running(roomID) {
		return drepo.SkillBuildOutcome{}, apperror.NewCoded(409, "busy", "this build is still working; wait until it finishes", nil)
	}
	outcomes, err := deps.Builds.All(ctx)
	if err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	if outcome, ok := outcomes[roomID]; !ok || outcome.Result != enum.SkillBuildRefused {
		return drepo.SkillBuildOutcome{}, apperror.NewCoded(409, "nothing_to_submit", "this build has no refused skill to submit", nil)
	}
	msgs, err := deps.Convs.LoadAt(ctx, roomID, 0, 0)
	if err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	// The last create call is the submission the stored outcome describes:
	// every create records its outcome, so the refused row names it.
	var call entity.ToolCall
	found := false
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			if tc.Name() != "skill_manage" {
				continue
			}
			var in struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal([]byte(tc.Input()), &in); err != nil || in.Action != ManageCreate {
				continue
			}
			call, found = tc, true
		}
	}
	if !found {
		return drepo.SkillBuildOutcome{}, apperror.NewCoded(409, "nothing_to_submit", "this build has no refused skill to submit", nil)
	}
	if err := deps.Submit(dservice.WithConversationID(ctx, roomID), call); err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	outcomes, err = deps.Builds.All(ctx)
	if err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	outcome, ok := outcomes[roomID]
	if !ok {
		return drepo.SkillBuildOutcome{}, errors.New("the resubmitted build recorded no outcome")
	}
	return outcome, nil
}

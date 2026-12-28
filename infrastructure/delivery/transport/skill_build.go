package transport

import (
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// SkillBuildOutcomePayload is a builder room's recorded result on the wire
// (#484): installed with its change id, or refused with the reason. Shared
// by POST /api/skill-builds/{id}/submit and the conversations skillBuilds
// list, which embed the same shape.
type SkillBuildOutcomePayload struct {
	Result   string    `json:"result"`
	Skill    string    `json:"skill"`
	Reason   string    `json:"reason,omitempty"`
	ChangeID string    `json:"changeId,omitempty"`
	At       time.Time `json:"at"`
}

// MarshalSkillBuildOutcome projects the stored outcome onto the wire shape.
func MarshalSkillBuildOutcome(o drepo.SkillBuildOutcome) SkillBuildOutcomePayload {
	return SkillBuildOutcomePayload{
		Result: o.Result.String(), Skill: o.Skill, Reason: o.Reason,
		ChangeID: o.ChangeID, At: o.At,
	}
}

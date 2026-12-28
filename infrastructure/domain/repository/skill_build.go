package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// SkillBuildOutcome is what a skill builder room's submissions came to.
type SkillBuildOutcome struct {
	RoomID   string
	Result   enum.SkillBuildResult
	Skill    string // the submitted skill's name
	Reason   string // why it was refused; empty when installed
	ChangeID string // the applied change; empty when refused
	At       time.Time
}

// SkillBuildOutcomes stores one outcome per builder room.
type SkillBuildOutcomes interface {
	// Record writes the room's outcome. A refusal never replaces an
	// installed row, decided in the one statement that writes it.
	Record(ctx context.Context, o SkillBuildOutcome) error
	// All answers every stored outcome by room id.
	All(ctx context.Context) (map[string]SkillBuildOutcome, error)
	// Prune drops the outcomes of rooms that are gone: rows not in keep and
	// last written before the given time, so a room created after keep was
	// read never loses its row.
	Prune(ctx context.Context, keep []string, before time.Time) error
}

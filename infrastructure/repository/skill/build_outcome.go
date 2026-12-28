package reposkill

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// SkillBuildOutcomes keeps what each skill builder room's submissions came
// to in the application database (migration 0083). It owns the row encoding
// only; what a create meant is the manage use case's decision.
type SkillBuildOutcomes struct{ db *sql.DB }

func NewSkillBuildOutcomes(db *sql.DB) *SkillBuildOutcomes {
	return &SkillBuildOutcomes{db: db}
}

var _ drepo.SkillBuildOutcomes = (*SkillBuildOutcomes)(nil)

const buildOutcomeCols = `room_id, result, skill, reason, change_id, updated_at`

func (r *SkillBuildOutcomes) scan(row interface{ Scan(...any) error }) (drepo.SkillBuildOutcome, error) {
	var o drepo.SkillBuildOutcome
	var result string
	var at int64
	err := row.Scan(&o.RoomID, &result, &o.Skill, &o.Reason, &o.ChangeID, &at)
	if err != nil {
		return drepo.SkillBuildOutcome{}, err
	}
	o.Result = enum.SkillBuildResult(result)
	o.At = reviewTimeOf(at)
	return o, nil
}

// Record is one conditional upsert: the row moves only while it still says
// refused, so an installed outcome is never overwritten — not by a later
// refusal and not by a second install.
func (r *SkillBuildOutcomes) Record(ctx context.Context, o drepo.SkillBuildOutcome) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO skill_build_outcomes (`+buildOutcomeCols+`)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(room_id) DO UPDATE SET
			result = excluded.result,
			skill = excluded.skill,
			reason = excluded.reason,
			change_id = excluded.change_id,
			updated_at = excluded.updated_at
		 WHERE skill_build_outcomes.result = 'refused'`,
		o.RoomID, o.Result.String(), o.Skill, o.Reason, o.ChangeID, reviewTime(o.At))
	return err
}

func (r *SkillBuildOutcomes) All(ctx context.Context) (map[string]drepo.SkillBuildOutcome, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+buildOutcomeCols+` FROM skill_build_outcomes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]drepo.SkillBuildOutcome{}
	for rows.Next() {
		o, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out[o.RoomID] = o
	}
	return out, rows.Err()
}

// Prune deletes the outcomes of rooms that are gone: a row survives while
// its room is in keep or while it was written at or after before, so a room
// created after keep was read never loses its row to this sweep.
func (r *SkillBuildOutcomes) Prune(ctx context.Context, keep []string, before time.Time) error {
	var b strings.Builder
	b.WriteString(`DELETE FROM skill_build_outcomes WHERE updated_at < ?`)
	args := []any{reviewTime(before)}
	if len(keep) > 0 {
		b.WriteString(` AND room_id NOT IN (`)
		for i, id := range keep {
			if i > 0 {
				b.WriteString(`, `)
			}
			b.WriteString(`?`)
			args = append(args, id)
		}
		b.WriteString(`)`)
	}
	_, err := r.db.ExecContext(ctx, b.String(), args...)
	return err
}

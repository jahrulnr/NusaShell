package reposkill

import (
	"context"
	"database/sql"
	"errors"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// The per-room cadence counters (migration 0048) live beside the scope row:
// each (scope, source_room) key is one room's own progress, so a finish in
// one room can never read or overwrite another's count.

func (r *ReviewStates) scanRoom(row interface{ Scan(...any) error }) (drepo.SkillReviewRoom, error) {
	var room drepo.SkillReviewRoom
	var reviewed int64
	err := row.Scan(&room.Scope, &room.RoomID, &room.Iterations, &reviewed)
	if err != nil {
		return drepo.SkillReviewRoom{}, err
	}
	room.LastReviewedAt = reviewTimeOf(reviewed)
	return room, nil
}

// AddRoomIterations is one atomic upsert on the room's own key: concurrent
// finishes of different rooms write different rows, and two finishes of the
// same room add instead of the later one replacing the earlier.
func (r *ReviewStates) AddRoomIterations(ctx context.Context, scope, roomID string, n int) (int, error) {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO skill_review_room_iterations (scope, source_room, iterations)
		 VALUES (?, ?, ?)
		 ON CONFLICT(scope, source_room) DO UPDATE SET
			iterations = skill_review_room_iterations.iterations + excluded.iterations`,
		scope, roomID, n)
	if err != nil {
		return 0, err
	}
	room, _, err := r.RoomIterations(ctx, scope, roomID)
	return room.Iterations, err
}

func (r *ReviewStates) RoomIterations(ctx context.Context, scope, roomID string) (drepo.SkillReviewRoom, bool, error) {
	room, err := r.scanRoom(r.db.QueryRowContext(ctx,
		`SELECT scope, source_room, iterations, last_reviewed_at
		 FROM skill_review_room_iterations WHERE scope = ? AND source_room = ?`, scope, roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return drepo.SkillReviewRoom{}, false, nil
	}
	if err != nil {
		return drepo.SkillReviewRoom{}, false, err
	}
	return room, true, nil
}

func (r *ReviewStates) RoomProgress(ctx context.Context, scope string) ([]drepo.SkillReviewRoom, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT scope, source_room, iterations, last_reviewed_at
		 FROM skill_review_room_iterations WHERE scope = ? ORDER BY source_room`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.SkillReviewRoom
	for rows.Next() {
		room, err := r.scanRoom(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, room)
	}
	return out, rows.Err()
}

// ReviewedRoom upserts the room's own row to a clean counter and the mark
// the pass reviewed through: a room that never accrued still gets its mark,
// so its next evidence window starts where this pass ended.
func (r *ReviewStates) ReviewedRoom(ctx context.Context, scope, roomID string, reviewedAt time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO skill_review_room_iterations (scope, source_room, iterations, last_reviewed_at)
		 VALUES (?, ?, 0, ?)
		 ON CONFLICT(scope, source_room) DO UPDATE SET
			iterations = 0,
			last_reviewed_at = excluded.last_reviewed_at`,
		scope, roomID, reviewTime(reviewedAt))
	return err
}

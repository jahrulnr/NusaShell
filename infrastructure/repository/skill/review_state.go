package reposkill

import (
	"context"
	"database/sql"
	"errors"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// ReviewStates keeps the skill-review cadence rows in the application
// database (migration 0043). It owns the row encoding only; what a pass may
// conclude is the application's decision.
type ReviewStates struct{ db *sql.DB }

func NewReviewStates(db *sql.DB) *ReviewStates { return &ReviewStates{db: db} }

var _ drepo.SkillReviewStates = (*ReviewStates)(nil)

const reviewStateCols = `scope, label, last_pass_at, last_result, last_reason,
	last_change_id, room_id, in_flight_until, last_calls, last_input_tokens, last_output_tokens`

func reviewTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func reviewTimeOf(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func (r *ReviewStates) scan(row interface{ Scan(...any) error }) (drepo.SkillReviewState, error) {
	var st drepo.SkillReviewState
	var passAt, flight int64
	err := row.Scan(&st.Scope, &st.Label, &passAt, &st.LastResult,
		&st.LastReason, &st.LastChangeID, &st.RoomID, &flight,
		&st.LastCalls, &st.LastInput, &st.LastOutput)
	if err != nil {
		return drepo.SkillReviewState{}, err
	}
	st.LastPassAt = reviewTimeOf(passAt)
	st.InFlightUntil = reviewTimeOf(flight)
	return st, nil
}

func (r *ReviewStates) Get(ctx context.Context, scope string) (drepo.SkillReviewState, bool, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+reviewStateCols+` FROM skill_review_state WHERE scope = ?`, scope)
	st, err := r.scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return drepo.SkillReviewState{}, false, nil
	}
	if err != nil {
		return drepo.SkillReviewState{}, false, err
	}
	return st, true, nil
}

func (r *ReviewStates) List(ctx context.Context) ([]drepo.SkillReviewState, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+reviewStateCols+` FROM skill_review_state ORDER BY label, scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.SkillReviewState
	for rows.Next() {
		st, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (r *ReviewStates) Save(ctx context.Context, st drepo.SkillReviewState) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO skill_review_state (`+reviewStateCols+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(scope) DO UPDATE SET
			label = excluded.label,
			last_pass_at = excluded.last_pass_at,
			last_result = excluded.last_result,
			last_reason = excluded.last_reason,
			last_change_id = excluded.last_change_id,
			room_id = excluded.room_id,
			in_flight_until = excluded.in_flight_until,
			last_calls = excluded.last_calls,
			last_input_tokens = excluded.last_input_tokens,
			last_output_tokens = excluded.last_output_tokens`,
		st.Scope, st.Label, reviewTime(st.LastPassAt), st.LastResult,
		st.LastReason, st.LastChangeID, st.RoomID, reviewTime(st.InFlightUntil),
		st.LastCalls, st.LastInput, st.LastOutput)
	return err
}

// ClaimInFlight is one conditional upsert: the row's claim column moves only
// while the stored claim is absent or expired, so two racing triggers cannot
// both win and the update touches no other column.
func (r *ReviewStates) ClaimInFlight(ctx context.Context, scope string, now, until time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO skill_review_state (scope, in_flight_until) VALUES (?, ?)
		 ON CONFLICT(scope) DO UPDATE SET in_flight_until = excluded.in_flight_until
		 WHERE skill_review_state.in_flight_until <= ?`,
		scope, reviewTime(until), reviewTime(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *ReviewStates) RoomScope(ctx context.Context, convID string) (string, bool, error) {
	var scope string
	err := r.db.QueryRowContext(ctx,
		`SELECT scope FROM skill_review_state WHERE room_id = ?`, convID).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return scope, true, nil
}

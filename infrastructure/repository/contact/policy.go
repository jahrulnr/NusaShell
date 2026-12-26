package repocontact

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func scanPolicy(id, raw string) (aggregate.AccessPolicy, error) {
	var rules valueobject.AccessRules
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return aggregate.AccessPolicy{}, err
	}
	return aggregate.NewAccessPolicy(valueobject.PolicyID(id), rules)
}

// Policy implements the repository port.
func (r *Repository) Policy(ctx context.Context, id valueobject.PolicyID) (aggregate.AccessPolicy, error) {
	var pid, raw string
	err := r.db.QueryRowContext(ctx, `SELECT id,rules FROM access_policies WHERE id=?`, id.String()).Scan(&pid, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return aggregate.AccessPolicy{}, apperror.NewNotFoundError("access policy "+id.String(), err)
	}
	if err != nil {
		return aggregate.AccessPolicy{}, err
	}
	return scanPolicy(pid, raw)
}

// Policies implements the repository port.
func (r *Repository) Policies(ctx context.Context) ([]aggregate.AccessPolicy, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id,rules FROM access_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aggregate.AccessPolicy{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		p, err := scanPolicy(id, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SavePolicy implements the repository port.
func (r *Repository) SavePolicy(ctx context.Context, p aggregate.AccessPolicy, audit *valueobject.GuardRecord) error {
	raw, err := json.Marshal(p.Rules())
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO access_policies(id,rules) VALUES(?,?)
		ON CONFLICT(id) DO UPDATE SET rules=excluded.rules`, p.ID().String(), string(raw))
	if err != nil {
		return err
	}
	if err := auditTx(ctx, tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// ClaimTurn implements the repository port: one atomic upsert that
// increments only while the day's count stays under limit — or always
// when limit is zero, so an unbounded actor is still counted for a limit
// lowered later the same day.
func (r *Repository) ClaimTurn(ctx context.Context, actor, day string, limit int) (bool, error) {
	res, err := r.db.ExecContext(ctx, `INSERT INTO contact_turn_usage(actor,day,turns) VALUES(?,?,1)
		ON CONFLICT(actor,day) DO UPDATE SET turns=contact_turn_usage.turns+1
		WHERE ?=0 OR contact_turn_usage.turns<?`, actor, day, limit, limit)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

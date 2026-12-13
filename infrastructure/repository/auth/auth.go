// Package repoauth implements the Auth repository port on the application
// database (see infrastructure/repository/store).
package repoauth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite Auth store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.Auth = (*Repository)(nil)

func (r *Repository) OwnerPasswordHash(ctx context.Context) (string, error) {
	var hash string
	err := r.db.QueryRowContext(ctx, `SELECT password_hash FROM owner WHERE id = 1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apperror.NewNotFoundError("owner password", err)
	}
	return hash, err
}

func (r *Repository) SetOwnerPasswordHash(ctx context.Context, hash string) error {
	// An explicit set is the owner's own password: the generated marker
	// clears with it.
	_, err := r.db.ExecContext(ctx, `INSERT INTO owner (id, password_hash, password_generated, updated_at) VALUES (1, ?, 0, ?)
		ON CONFLICT(id) DO UPDATE SET password_hash = excluded.password_hash, password_generated = 0, updated_at = excluded.updated_at`,
		hash, time.Now().Unix())
	return err
}

func (r *Repository) OwnerPasswordGenerated(ctx context.Context) (bool, error) {
	// A database that predates the marker column answers the same
	// NotFound as an absent row: a status probe reports nothing rather
	// than failing or guessing at provenance it cannot see.
	var known int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('owner') WHERE name = 'password_generated'`).Scan(&known); err != nil {
		return false, err
	}
	if known == 0 {
		return false, apperror.NewNotFoundError("owner password", errors.New("owner.password_generated is not in this schema"))
	}
	var generated int
	err := r.db.QueryRowContext(ctx, `SELECT password_generated FROM owner WHERE id = 1`).Scan(&generated)
	if errors.Is(err, sql.ErrNoRows) {
		return false, apperror.NewNotFoundError("owner password", err)
	}
	return generated != 0, err
}

func (r *Repository) SetOwnerPasswordHashIfMissing(ctx context.Context, hash string, generated bool) (bool, error) {
	gen := 0
	if generated {
		gen = 1
	}
	res, err := r.db.ExecContext(ctx, `INSERT INTO owner (id, password_hash, password_generated, updated_at) VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		hash, gen, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (r *Repository) SetOwnerPassword(ctx context.Context, hash string, generated bool) error {
	gen := 0
	if generated {
		gen = 1
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO owner (id, password_hash, password_generated, updated_at) VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET password_hash = excluded.password_hash, password_generated = excluded.password_generated, updated_at = excluded.updated_at`,
		hash, gen, time.Now().Unix())
	return err
}

func (r *Repository) ClearOwner(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM owner WHERE id = 1`)
	return err
}

func (r *Repository) Sessions(ctx context.Context) ([]valueobject.Session, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT token_hash, csrf_token, created_at, last_seen_at, expires_at FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []valueobject.Session
	for rows.Next() {
		var tokenHash, csrf string
		var created, seen, expires int64
		if err := rows.Scan(&tokenHash, &csrf, &created, &seen, &expires); err != nil {
			return nil, err
		}
		s, err := valueobject.NewSession(tokenHash, csrf, time.Unix(created, 0), time.Unix(seen, 0), time.Unix(expires, 0))
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) ReplaceSessions(ctx context.Context, sessions []valueobject.Session) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
		return err
	}
	for _, s := range sessions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
			s.TokenHash(), s.CSRF(), s.CreatedAt().Unix(), s.LastSeen().Unix(), s.ExpiresAt().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) SaveSession(ctx context.Context, s valueobject.Session) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(token_hash) DO UPDATE SET last_seen_at = excluded.last_seen_at, expires_at = excluded.expires_at`,
		s.TokenHash(), s.CSRF(), s.CreatedAt().Unix(), s.LastSeen().Unix(), s.ExpiresAt().Unix())
	return err
}

func (r *Repository) Session(ctx context.Context, tokenHash string) (valueobject.Session, error) {
	var csrf string
	var created, seen, expires int64
	err := r.db.QueryRowContext(ctx, `SELECT csrf_token, created_at, last_seen_at, expires_at FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&csrf, &created, &seen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return valueobject.Session{}, apperror.NewNotFoundError("session", err)
	}
	if err != nil {
		return valueobject.Session{}, err
	}
	return valueobject.NewSession(tokenHash, csrf, time.Unix(created, 0), time.Unix(seen, 0), time.Unix(expires, 0))
}

func (r *Repository) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (r *Repository) DeleteSessions(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}

func (r *Repository) DeleteExpiredSessions(ctx context.Context, now int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	return err
}

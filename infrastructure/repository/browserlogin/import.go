package repobrowserlogin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Import inserts a login with exact timestamps, storing the password under
// the same key Save uses. An identical row (including the password) is a
// no-op; a conflicting id is a storage conflict.
func (r *Repository) Import(ctx context.Context, l *aggregate.BrowserLogin, password string) error {
	digest, err := r.ImportDigest(ctx, l.ID())
	if err == nil {
		if digest == r.loginDigest(ctx, l.ID(), l.Profile(), l.Origin(), l.Username(), l.CreatedAt().UnixNano(), l.UpdatedAt().UnixNano(), password) {
			return nil
		}
		return apperror.New(409, "migration target object conflict: browser login "+l.ID(), fmt.Errorf("existing row differs"))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := r.db.ExecContext(ctx, `INSERT INTO browser_logins (`+cols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		l.ID(), l.Profile(), l.Origin(), l.Username(), l.CreatedAt().UnixNano(), l.UpdatedAt().UnixNano()); err != nil {
		return err
	}
	if err := r.secrets.Set(ctx, key(l.ID()), password); err != nil {
		return err
	}
	r.changed(l.ID(), false)
	return nil
}

// loginDigest hashes the canonical row values plus the password's hash —
// the password itself never leaves the vault and never enters the digest.
func (r *Repository) loginDigest(ctx context.Context, id, profile, origin, username string, created, updated int64, password string) string {
	passwordHash := sha256.Sum256([]byte(password))
	sum := sha256.Sum256([]byte(strings.Join([]string{
		id, profile, origin, username, fmt.Sprint(created), fmt.Sprint(updated), hex.EncodeToString(passwordHash[:]),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// ImportDigest reads the row and the vault value back and hashes both.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	var profile, origin, username string
	var created, updated int64
	err := r.db.QueryRowContext(ctx, `SELECT profile, origin, username, created_at, updated_at FROM browser_logins WHERE id = ?`, id).
		Scan(&profile, &origin, &username, &created, &updated)
	if err != nil {
		return "", err
	}
	password, err := r.secrets.Get(ctx, key(id))
	if err != nil {
		return "", err
	}
	return r.loginDigest(ctx, id, profile, origin, username, created, updated, password), nil
}

package repobrowserhistory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Import writes one visit row with its exact visits count — never through
// Record, which increments. An identical row is a no-op; the same
// (profile,url) with different content is a conflict.
func (r *Repository) Import(ctx context.Context, profile, url, title string, visits int64, visitedAt time.Time) error {
	digest, err := r.ImportDigest(ctx, profile, url)
	if err == nil {
		if digest == historyDigest(profile, url, title, visits, visitedAt.UnixMilli()) {
			return nil
		}
		return apperror.New(409, "migration target object conflict: browser history "+profile+" "+url, fmt.Errorf("existing row differs"))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO browser_history (profile, url, title, visits, visited_at) VALUES (?, ?, ?, ?, ?)`,
		profile, url, title, visits, visitedAt.UnixMilli())
	return err
}

func historyDigest(profile, url, title string, visits, visitedAtMs int64) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{profile, url, title, fmt.Sprint(visits), fmt.Sprint(visitedAtMs)}, "|")))
	return hex.EncodeToString(sum[:])
}

// ImportDigest hashes the stored row's canonical values.
func (r *Repository) ImportDigest(ctx context.Context, profile, url string) (string, error) {
	var title string
	var visits, at int64
	err := r.db.QueryRowContext(ctx, `SELECT title, visits, visited_at FROM browser_history WHERE profile = ? AND url = ?`, profile, url).
		Scan(&title, &visits, &at)
	if err != nil {
		return "", err
	}
	return historyDigest(profile, url, title, visits, at), nil
}

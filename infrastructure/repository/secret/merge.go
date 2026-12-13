package reposecret

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// MergeFrom merges every entry of source into s: a source key name wins
// over the same name in s, target-only keys are preserved, and s's own
// sealing key is kept — values are decrypted under source's key and
// resealed under s's, so ciphertext rows are never copied. Both stores
// must be offline staging vaults whose database and key are already the
// pair the merge intends; callers guarantee they are different stores.
//
// The merge is two-phase: every source row must open before the first
// write, and all writes land in one transaction — a corrupt source row
// fails the merge with nothing published. No plaintext reaches disk,
// logs, or the returned error.
func (s *Store) MergeFrom(ctx context.Context, source *Store) (int, error) {
	if source == nil || source == s || source.db == s.db {
		return 0, errors.New("secret merge needs two different stores")
	}
	rows, err := source.db.QueryContext(ctx, `SELECT key, value FROM secrets ORDER BY key`)
	if err != nil {
		return 0, err
	}
	type pending struct {
		key   string
		plain string
	}
	var items []pending
	for rows.Next() {
		var key, sealed string
		if err := rows.Scan(&key, &sealed); err != nil {
			rows.Close()
			return 0, err
		}
		plain, err := source.open(key, sealed)
		if err != nil {
			rows.Close()
			return 0, fmt.Errorf("secret merge: stored value for %q cannot be opened: %w", key, err)
		}
		items = append(items, pending{key: key, plain: plain})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(items) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO secrets (key, value, created_at, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			it.key, s.seal(it.key, it.plain), now, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(items), nil
}

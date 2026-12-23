package nusamation

import (
	"context"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// BrowserHistory reads the visit rows verbatim in rowid order.
func (Reader) BrowserHistory(ctx context.Context, root string) ([]domain.BrowserHistoryRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceBrowserHistory})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT profile, url, title, visits, visited_at FROM browser_history ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser history rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.BrowserHistoryRecord{}
	for rows.Next() {
		var rec domain.BrowserHistoryRecord
		if err := rows.Scan(&rec.Profile, &rec.URL, &rec.Title, &rec.Visits, &rec.VisitedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser history rows cannot be read. No target data was changed.")
		}
		rec.Source = domain.SourceRef{Kind: "browser_history", IDParts: []string{rec.Profile + "|" + rec.URL}}
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// BrowserLogins reads credential rows and opens each password with the
// source key. password_enc is Sealer output — base64 AES-256-GCM with a
// nonce prefix, never prefixed, never plaintext — so a value that does not
// open means the key is wrong or the row is corrupt, and secrets that
// cannot be migrated are a fatal refusal, never a partial.
func (Reader) BrowserLogins(ctx context.Context, root string) ([]domain.BrowserLoginRecord, []domain.Issue, error) {
	key, _, err := loadSourceKey(root)
	if err != nil {
		return nil, nil, err
	}
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceBrowserLogins})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, profile, origin, username, password_enc, created_at, updated_at FROM browser_credentials ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser credential rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.BrowserLoginRecord{}
	for rows.Next() {
		var rec domain.BrowserLoginRecord
		var id, encrypted string
		if err := rows.Scan(&id, &rec.Profile, &rec.Origin, &rec.Username, &encrypted, &rec.CreatedAtMs, &rec.UpdatedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser credential rows cannot be read. No target data was changed.")
		}
		plaintext, ok := openGCM(encrypted, key)
		if !ok {
			return nil, nil, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be opened with the supplied key. No target data was changed.")
		}
		rec.Source = domain.SourceRef{Kind: "browser_credential", IDParts: []string{id}}
		rec.Password = domain.NewSecretPayload(plaintext)
		clearBytes(plaintext)
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

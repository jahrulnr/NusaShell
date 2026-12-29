// Package repobrowserhistory keeps the pages each browser profile visited
// in the application database.
package repobrowserhistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository is the history store.
type Repository struct{ db *sql.DB }

// New wraps the application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.BrowserHistory = (*Repository)(nil)

func (r *Repository) Record(ctx context.Context, profile, url, title string, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO browser_history (profile, url, title, visits, visited_at)
		VALUES (?, ?, ?, 1, ?)
		ON CONFLICT (profile, url) DO UPDATE SET
		  title = CASE WHEN excluded.title = '' THEN browser_history.title ELSE excluded.title END,
		  visits = browser_history.visits + 1,
		  visited_at = excluded.visited_at`, profile, url, title, at.UnixMilli())
	return err
}

// DeleteProfile removes a profile's history rows.
func (r *Repository) DeleteProfile(ctx context.Context, profile string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM browser_history WHERE profile = ?`, profile)
	return err
}

func (r *Repository) Search(ctx context.Context, profile, query string, limit int) ([]drepo.BrowserVisit, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	var rows *sql.Rows
	var err error
	if q == "" {
		rows, err = r.db.QueryContext(ctx, `SELECT url, title, visits, visited_at FROM browser_history
			WHERE profile = ? ORDER BY visited_at DESC LIMIT ?`, profile, limit)
	} else {
		escaper := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
		// LIKE's wildcards in the query match themselves.
		esc := escaper.Replace(q)
		// Every whitespace-delimited term must occur in the url or the
		// title, in any order and split across them. The terms ride one
		// JSON array so the match stays a bounded query, not a profile
		// scan in Go.
		var terms []string
		for _, f := range strings.Fields(q) {
			terms = append(terms, escaper.Replace(f))
		}
		raw, _ := json.Marshal(terms)
		// A query matches a url after its scheme and "www." too, so
		// "git" starts "https://github.com/".
		rows, err = r.db.QueryContext(ctx, `SELECT url, title, visits, visited_at FROM browser_history
			WHERE profile = ?1 AND NOT EXISTS (
				SELECT 1 FROM json_each(?2) AS je
				WHERE lower(url) NOT LIKE ('%' || je.value || '%') ESCAPE '\'
				  AND lower(title) NOT LIKE ('%' || je.value || '%') ESCAPE '\'
			)
			ORDER BY (lower(url) LIKE ?3 ESCAPE '\' OR lower(url) LIKE 'http://' || ?3 ESCAPE '\'
			  OR lower(url) LIKE 'http://www.' || ?3 ESCAPE '\' OR lower(url) LIKE 'https://' || ?3 ESCAPE '\'
			  OR lower(url) LIKE 'https://www.' || ?3 ESCAPE '\' OR lower(title) LIKE ?3 ESCAPE '\') DESC,
			  visits DESC, visited_at DESC LIMIT ?4`, profile, string(raw), esc+"%", limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.BrowserVisit
	for rows.Next() {
		var v drepo.BrowserVisit
		var at int64
		if err := rows.Scan(&v.URL, &v.Title, &v.Visits, &at); err != nil {
			return nil, err
		}
		v.VisitedAt = time.UnixMilli(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

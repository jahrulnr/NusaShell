package repobrowserprofile

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	_ "modernc.org/sqlite"
)

// FirefoxCookies reads the cookies of a Firefox profile folder. The database
// is copied first, with its write-ahead log, so Firefox's own file is never
// opened.
func (r *Repository) FirefoxCookies(ctx context.Context, profileDir string) ([]valueobject.BrowserCookie, error) {
	tmp, err := os.MkdirTemp("", "nusashell-firefox-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	for _, name := range []string{"cookies.sqlite", "cookies.sqlite-wal", "cookies.sqlite-shm"} {
		var copied int64
		if err := copyFile(filepath.Join(profileDir, name), filepath.Join(tmp, name), 0o600, &copied); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(tmp, "cookies.sqlite"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT name, value, host, path, expiry, isSecure, isHttpOnly, sameSite, originAttributes FROM moz_cookies`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []valueobject.BrowserCookie
	for rows.Next() {
		var c valueobject.BrowserCookie
		var secure, httpOnly int64
		if err := rows.Scan(&c.Name, &c.Value, &c.Host, &c.Path, &c.Expiry, &secure, &httpOnly, &c.SameSite, &c.OriginAttributes); err != nil {
			return nil, err
		}
		c.Secure, c.HTTPOnly = secure != 0, httpOnly != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

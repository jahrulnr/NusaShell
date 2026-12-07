package hostcredentials

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestReadFileReturnsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := New().ReadFile(context.Background(), path)
	if err != nil || string(raw) != `{"token":"x"}` {
		t.Fatalf("ReadFile = %q, %v", raw, err)
	}
}

func TestMissingFileIsNotFound(t *testing.T) {
	_, err := New().ReadFile(context.Background(), filepath.Join(t.TempDir(), "missing.json"))
	if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("missing file error = %v, want 404", err)
	}
}

func TestFileOverOneMiBIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", (1<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New().ReadFile(context.Background(), path); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized file error = %v", err)
	}
}

func TestQuerySQLiteReturnsFirstRowAsStrings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE credential (value TEXT, updated INTEGER); INSERT INTO credential VALUES ('first', 2), ('second', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	row, err := New().QuerySQLite(context.Background(), path, `SELECT value, updated FROM credential ORDER BY updated DESC`)
	if err != nil {
		t.Fatal(err)
	}
	if len(row) != 2 || row[0] != "first" || row[1] != "2" {
		t.Fatalf("row = %#v", row)
	}
}

func TestQuerySQLiteMissingDatabaseIsNotCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	_, err := New().QuerySQLite(context.Background(), path, `SELECT 1`)
	if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("missing database error = %v, want 404", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("missing database exists or stat failed: %v", statErr)
	}
}

func TestQuerySQLiteNoRowIsNotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE credential (value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = New().QuerySQLite(context.Background(), path, `SELECT value FROM credential`)
	if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("empty query error = %v, want 404", err)
	}
}

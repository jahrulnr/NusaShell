package nusamation

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"

	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func browserFixture(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "source")
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return root, db
}

func writeBrowserTestKey(t *testing.T, root string) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

func sealBrowserTestPassword(t *testing.T, key []byte, plaintext string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return base64.RawStdEncoding.EncodeToString(append(nonce, aead.Seal(nil, nonce, []byte(plaintext), nil)...))
}

func TestBrowserHistoryReaderExactVisits(t *testing.T) {
	ctx := context.Background()
	root, db := browserFixture(t)
	if _, err := db.Exec(`INSERT INTO browser_history(profile,url,title,visits,visited_at) VALUES('default','https://x.test','X',7,1700000000000)`); err != nil {
		t.Fatal(err)
	}
	records, issues, err := (Reader{}).BrowserHistory(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Visits != 7 || records[0].VisitedAtMs != 1700000000000 || len(issues) != 0 {
		t.Fatalf("records = %+v issues %v", records, issues)
	}
}

func TestBrowserLoginsReaderSealedAndWrongKey(t *testing.T) {
	ctx := context.Background()
	root, db := browserFixture(t)
	key := writeBrowserTestKey(t, root)
	if _, err := db.Exec(`INSERT INTO browser_credentials(id,profile,origin,username,password_enc,created_at,updated_at) VALUES('bc1','default','https://x.test','u',?,1,2)`,
		sealBrowserTestPassword(t, key, "hunter2")); err != nil {
		t.Fatal(err)
	}
	records, _, err := (Reader{}).BrowserLogins(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || string(records[0].Password.Reveal()) != "hunter2" {
		t.Fatalf("records = %d", len(records))
	}
	// Wrong key: fatal, never a partial.
	other := make([]byte, 32)
	rand.Read(other)
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(other)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = (Reader{}).BrowserLogins(ctx, root)
	if err == nil {
		t.Fatalf("wrong key must be fatal")
	}
}

func TestBrowserRecordingsReaderManifestAndCorruptMeta(t *testing.T) {
	ctx := context.Background()
	root, _ := browserFixture(t)
	rec := filepath.Join(root, "browser-recordings", "rec1")
	if err := os.MkdirAll(filepath.Join(rec, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(rec, "meta.json"), []byte(`{"sessionId":"s1","conversationId":"cv1","profile":"default","status":"recording","env":"local"}`), 0o600)
	os.WriteFile(filepath.Join(rec, "events.jsonl"), []byte("{}\n"), 0o600)
	os.WriteFile(filepath.Join(rec, "artifacts", "a.txt"), []byte("aa"), 0o600)
	// A corrupt sibling becomes an item issue, never a crash.
	bad := filepath.Join(root, "browser-recordings", "bad")
	os.MkdirAll(bad, 0o700)
	os.WriteFile(filepath.Join(bad, "meta.json"), []byte("{not json"), 0o600)
	records, issues, err := (Reader{}).BrowserRecordings(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || len(issues) != 1 {
		t.Fatalf("records=%d issues=%d", len(records), len(issues))
	}
	if len(records[0].Manifest) != 3 || records[0].Conversation == nil {
		t.Fatalf("manifest = %+v", records[0].Manifest)
	}
}

package nusamation

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

// TestSettingsOpensSealedTelegramToken proves the reader hands the writer a
// usable token: NusaMation stores channel.telegram.token sealed with its
// sealer, so a verbatim copy would migrate ciphertext the target cannot use.
func TestSettingsOpensSealedTelegramToken(t *testing.T) {
	root := t.TempDir()
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	const plaintext = "telegram-token-plaintext-canary"
	sealed := sealForTest(t, key, plaintext)

	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,1700000000000)`, "channel.telegram.token", sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,1700000000000)`, "channel.telegram.offset", "12345"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	records, issues, err := Reader{}.Settings(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
	tokens := 0
	for _, record := range records {
		if record.Key != "channel.telegram.token" {
			continue
		}
		tokens++
		if record.Value != plaintext {
			t.Fatalf("token = %q, want the opened plaintext", record.Value)
		}
	}
	if tokens != 1 {
		t.Fatalf("token rows = %d", tokens)
	}
}

// TestSettingsRefusesUnopenableSealedToken keeps a wrong key from migrating a
// token that would fail at the first Telegram call.
func TestSettingsRefusesUnopenableSealedToken(t *testing.T) {
	root := t.TempDir()
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 32)
	if _, err := rand.Read(other); err != nil {
		t.Fatal(err)
	}
	sealed := sealForTest(t, other, "unreadable")
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,1700000000000)`, "channel.telegram.token", sealed); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if _, _, err := (Reader{}).Settings(context.Background(), root); err == nil {
		t.Fatal("unopenable sealed token was accepted")
	} else if !errors.Is(err, domain.ErrSourceSecretUnreadable) {
		t.Fatalf("err = %v", err)
	}
}

func sealForTest(t *testing.T, key []byte, plaintext string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plaintext), nil))
}

package nusamation

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func scratchDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/var/tmp", "bl34-source-test-")
	if err != nil {
		t.Skipf("synthetic /var/tmp is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func fixtureDB(t *testing.T, root string) {
	t.Helper()
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
}

func portableSelection() []domain.SurfaceID {
	all := domain.SelectableSurfaces()
	out := make([]domain.SurfaceID, 0, len(all)-1)
	for _, surface := range all {
		if surface != domain.SurfaceWhatsAppDevice {
			out = append(out, surface)
		}
	}
	return out
}

func TestBrowserRecordingsAreCountedSkippedWhileWorkspaceIsImported(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	for _, id := range []string{"r1", "r2"} {
		if err := os.MkdirAll(filepath.Join(root, "browser-recordings", id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	workspace := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewReader().Read(t.Context(), root, portableSelection())
	if err != nil {
		t.Fatal(err)
	}
	recordings := snapshot.Counts[domain.SurfaceBrowserRecordings]
	if recordings.Source != 2 || recordings.Skipped != 2 {
		t.Fatalf("browser recording counts = %+v, want source=skipped=2", recordings)
	}
	if recordings.Imported != 0 {
		t.Fatalf("browser recordings imported = %d", recordings.Imported)
	}
	workspaceCounts := snapshot.Counts[domain.SurfaceWorkspace]
	if workspaceCounts.Source != 1 || workspaceCounts.Imported != 1 {
		t.Fatalf("workspace counts = %+v, want one imported", workspaceCounts)
	}
}

func TestReadImmutableSnapshotFingerprintsFilesWithoutSidecars(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	workspace := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "Alpha.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "alpha.txt"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := hashFile(filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewReader().Read(context.Background(), root, portableSelection())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SchemaVersion != 14 || len(snapshot.Fingerprint.DBSHA256) != 64 || len(snapshot.PlanDigest) != 64 {
		t.Fatalf("snapshot metadata = %+v", snapshot)
	}
	if got := snapshot.Counts[domain.SurfaceWorkspace].Imported; got != 2 {
		t.Fatalf("workspace imported = %d, want 2", got)
	}
	if len(snapshot.WorkspacePaths) != 2 {
		t.Fatalf("workspace paths = %v", snapshot.WorkspacePaths)
	}
	after, err := hashFile(filepath.Join(root, "nusamation.db"))
	if err != nil || before != after {
		t.Fatalf("DB changed during immutable read: before=%s after=%s err=%v", before, after, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(filepath.Join(root, "nusamation.db") + suffix); !os.IsNotExist(err) {
			t.Fatalf("read created %s: %v", suffix, err)
		}
	}
	emptySum := sha256.Sum256(nil)
	if snapshot.Fingerprint.SecretKeyPresent || snapshot.Fingerprint.SecretKeyHMAC != hex.EncodeToString(emptySum[:]) {
		t.Fatalf("absent key fingerprint = %+v", snapshot.Fingerprint)
	}
}

func TestReadRefusesUncleanSnapshotAndUnsupportedSchema(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	if err := os.WriteFile(filepath.Join(root, "nusamation.db-wal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewReader().Read(context.Background(), root, portableSelection()); !errors.Is(err, domain.ErrSourceSnapshotNotClean) {
		t.Fatalf("WAL error = %v", err)
	}
	if err := os.Remove(filepath.Join(root, "nusamation.db-wal")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=15`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := NewReader().Read(context.Background(), root, portableSelection()); !errors.Is(err, domain.ErrSourceSchemaUnsupported) {
		t.Fatalf("schema error = %v", err)
	}
}

func TestReadRefusesUnsupportedSchemaVersion(t *testing.T) {
	for _, version := range []int{13, 11} {
		t.Run(fmt.Sprintf("schema_%d", version), func(t *testing.T) {
			root := scratchDir(t)
			fixtureDB(t, root)
			db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", version)); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			_, err = NewReader().Read(context.Background(), root, portableSelection())
			if !errors.Is(err, domain.ErrSourceSchemaUnsupported) {
				t.Fatalf("schema error = %v", err)
			}
			message := err.Error()
			if !strings.Contains(message, fmt.Sprintf("schema %d", version)) || !strings.Contains(message, "schema 14") {
				t.Fatalf("schema error message = %q", message)
			}
			if _, _, err := NewReader().ChatHistory(context.Background(), root); !errors.Is(err, domain.ErrSourceSchemaUnsupported) {
				t.Fatalf("openSource schema error = %v", err)
			}
		})
	}
}

func TestReadValidatesEncryptedEnvWithoutExposingCanary(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	key := []byte("0123456789abcdef0123456789abcdef")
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
	canary := "bl34-canary-never-print"
	plaintext, _ := json.Marshal([]map[string]any{{"name": "TOKEN", "value": canary, "hasValue": true}})
	sealed := base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, plaintext, nil))
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agents(id,env_enc) VALUES('ag_source',?)`, sealed); err != nil {
		t.Fatal(err)
	}
	db.Close()
	snapshot, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceAgents, domain.SurfaceSecrets})
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Counts[domain.SurfaceSecrets].Imported; got != 1 {
		t.Fatalf("secret count = %d, want 1", got)
	}
	raw, _ := json.Marshal(snapshot)
	if strings.Contains(string(raw), canary) {
		t.Fatal("snapshot exposed plaintext canary")
	}
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceAgents, domain.SurfaceSecrets}); !errors.Is(err, domain.ErrSourceSecretUnreadable) {
		t.Fatalf("invalid key error = %v", err)
	}
}

func TestReadRefusesWorkspaceSymlinkEscape(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	outside := scratchDir(t)
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "workspace", "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceWorkspace}); !errors.Is(err, domain.ErrSourcePathEscape) {
		t.Fatalf("symlink error = %v", err)
	}
}

func TestReadReportsMissingRequiredParentAsBlockedItem(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversations(id,agent_id) VALUES('c_orphan','ag_missing')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	snapshot, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceConversations, domain.SurfaceAgents})
	if err != nil {
		t.Fatal(err)
	}
	counts := snapshot.Counts[domain.SurfaceConversations]
	if counts.Blocked != 1 || counts.Imported != 0 {
		t.Fatalf("conversation counts = %+v", counts)
	}
	if len(snapshot.Issues[domain.SurfaceConversations]) != 1 || snapshot.Issues[domain.SurfaceConversations][0].Code != "DEPENDENCY_MISSING" {
		t.Fatalf("conversation issues = %+v", snapshot.Issues[domain.SurfaceConversations])
	}
}

func TestReadRefusesOutsideRootUploadPath(t *testing.T) {
	writeUploadFixture := func(t *testing.T, path string, size int) string {
		t.Helper()
		root := scratchDir(t)
		fixtureDB(t, root)
		db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO conversations(id,agent_id) VALUES('cv1','ag1')`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO messages(id,conversation_id,seq,role,kind) VALUES('mm1','cv1',1,'user','text')`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO uploads(id,conversation_id,message_id,name,mime,size,path,created_at) VALUES('up1','cv1','mm1','upload.bin','application/octet-stream',?,?,1)`, size, path); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("outside root is refused", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.png")
		if err := os.WriteFile(outside, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		root := writeUploadFixture(t, outside, 4)

		_, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceUploads})
		if !errors.Is(err, domain.ErrSourcePathEscape) {
			t.Fatalf("outside-root error = %v, want ErrSourcePathEscape", err)
		}
		if !strings.Contains(err.Error(), "original NusaMation data directory") {
			t.Fatalf("outside-root error message = %q", err.Error())
		}
	})

	t.Run("inside root remains readable", func(t *testing.T) {
		root := writeUploadFixture(t, "uploads/present.bin", 4)
		if err := os.MkdirAll(filepath.Join(root, "uploads"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "uploads", "present.bin"), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}

		snapshot, err := NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceUploads})
		if err != nil {
			t.Fatal(err)
		}
		counts := snapshot.Counts[domain.SurfaceUploads]
		if counts.Source != 1 || counts.Imported != 1 || counts.Blocked != 0 {
			t.Fatalf("inside-root counts = %+v, want Source=1 Imported=1 Blocked=0", counts)
		}
		if len(snapshot.Issues[domain.SurfaceUploads]) != 0 {
			t.Fatalf("inside-root snapshot issues = %+v", snapshot.Issues[domain.SurfaceUploads])
		}

		records, readerIssues, err := NewReader().Uploads(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 1 || len(readerIssues) != 0 {
			t.Fatalf("inside-root records = %+v issues = %+v", records, readerIssues)
		}
	})
}

func TestReadRejectsCorruptBrowserLoginCiphertext(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	key := []byte("0123456789abcdef0123456789abcdef")
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO browser_credentials(id,password_enc) VALUES('bc_1','not-valid-ciphertext')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err = NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceBrowserLogins, domain.SurfaceSecrets})
	if !errors.Is(err, domain.ErrSourceSecretUnreadable) {
		t.Fatalf("corrupt browser ciphertext error = %v", err)
	}
}

func TestReadFailsClosedWhenRequiredParentSchemaCannotBeQueried(t *testing.T) {
	root := scratchDir(t)
	fixtureDB(t, root)
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE messages; CREATE TABLE messages(conversation_id TEXT,seq INTEGER,role TEXT,kind TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "upload.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO uploads(id,message_id,path,size) VALUES('up_1','missing','upload.bin',1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err = NewReader().Read(context.Background(), root, []domain.SurfaceID{domain.SurfaceUploads})
	if !errors.Is(err, domain.ErrSourceSchemaUnsupported) {
		t.Fatalf("required-parent schema error = %v", err)
	}
}

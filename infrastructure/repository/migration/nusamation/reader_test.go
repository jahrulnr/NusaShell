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
	"os"
	"path/filepath"
	"strings"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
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
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	script := `
PRAGMA user_version=14;
CREATE TABLE settings(key TEXT PRIMARY KEY,value TEXT NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE agents(id TEXT PRIMARY KEY,env_enc TEXT NOT NULL DEFAULT '',approval_policy TEXT NOT NULL DEFAULT 'ask',enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE mcp_servers(id TEXT PRIMARY KEY,transport TEXT NOT NULL DEFAULT 'stdio',env_enc TEXT NOT NULL DEFAULT '',headers_enc TEXT NOT NULL DEFAULT '');
CREATE TABLE projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,root_paths TEXT NOT NULL);
CREATE TABLE conversations(id TEXT PRIMARY KEY,agent_id TEXT NOT NULL,project_id TEXT NOT NULL DEFAULT '',label TEXT NOT NULL DEFAULT '');
CREATE TABLE messages(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,seq INTEGER NOT NULL,role TEXT NOT NULL,kind TEXT NOT NULL DEFAULT 'text');
CREATE TABLE uploads(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL DEFAULT '',message_id TEXT NOT NULL DEFAULT '',path TEXT NOT NULL,size INTEGER NOT NULL);
CREATE TABLE automations(id TEXT PRIMARY KEY,agent_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',schedule TEXT NOT NULL,timezone TEXT NOT NULL);
CREATE TABLE automation_runs(id TEXT PRIMARY KEY,automation_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL);
CREATE TABLE approval_rules(id TEXT PRIMARY KEY,scope TEXT NOT NULL,agent_id TEXT NOT NULL DEFAULT '',conversation_id TEXT NOT NULL DEFAULT '',tool_name TEXT NOT NULL DEFAULT '',tool_kind TEXT NOT NULL,action TEXT NOT NULL);
CREATE TABLE channel_links(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,channel TEXT NOT NULL);
CREATE TABLE whatsapp_messages(chat_jid TEXT NOT NULL,message_id TEXT NOT NULL);
CREATE TABLE browser_history(profile TEXT NOT NULL,url TEXT NOT NULL,visits INTEGER NOT NULL);
CREATE TABLE browser_credentials(id TEXT PRIMARY KEY,password_enc TEXT NOT NULL);
CREATE TABLE sessions(id TEXT PRIMARY KEY);
CREATE TABLE approvals(id TEXT PRIMARY KEY,status TEXT NOT NULL);
CREATE TABLE turns(id TEXT PRIMARY KEY,status TEXT NOT NULL);
`
	if _, err := db.Exec(script); err != nil {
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

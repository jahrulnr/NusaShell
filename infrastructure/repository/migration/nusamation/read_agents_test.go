package nusamation

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func sealTestSecret(t *testing.T, key []byte, entries [][2]string) string {
	t.Helper()
	type entry struct {
		Name     string `json:"name"`
		Value    string `json:"value,omitempty"`
		HasValue bool   `json:"hasValue,omitempty"`
	}
	list := []entry{}
	for _, pair := range entries {
		list = append(list, entry{Name: pair[0], Value: pair[1], HasValue: pair[1] != ""})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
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
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, raw, nil))
}

func writeTestKey(t *testing.T, root string) []byte {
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

func agentFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "source")
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	return root
}

func insertAgentRow(t *testing.T, root, id, name, command, policy, envEnc string, enabled int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO agents(id,name,slug,command,args_json,env_enc,cwd,enabled,auto_start,approval_policy,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,0,?,1,2)`, id, name, id, command, "[]", envEnc, "", enabled, policy); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsReaderEncryptedAndPlaintextEnv(t *testing.T) {
	ctx := context.Background()
	root := agentFixture(t)
	key := writeTestKey(t, root)
	sealed := sealTestSecret(t, key, [][2]string{{"TOKEN", "secret-one"}, {"SECOND", ""}})
	insertAgentRow(t, root, "ag1", "Alpha", "alpha-cli", "ask", sealed, 1)
	legacy, err := json.Marshal([]map[string]any{{"name": "PLAIN", "value": "legacy-value", "hasValue": true}})
	if err != nil {
		t.Fatal(err)
	}
	insertAgentRow(t, root, "ag2", "Beta", "beta-cli", "auto_safe", string(legacy), 1)
	insertAgentRow(t, root, "ag3", "BadPolicy", "gamma-cli", "yolo", "", 1)
	insertAgentRow(t, root, "ag4", "NoCommand", "", "ask", "", 1)

	records, issues, err := (Reader{}).Agents(ctx, root)
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (policy and command rows are issues)", len(records))
	}
	if len(records[0].Env) != 2 {
		t.Fatalf("env entries = %d", len(records[0].Env))
	}
	if string(records[0].Env[0].Value.Reveal()) != "secret-one" {
		t.Fatalf("env value mismatch")
	}
	if !records[0].Env[0].HasValue || records[0].Env[1].HasValue {
		t.Fatalf("hasValue flags wrong: %+v", records[0].Env)
	}
	if string(records[1].Env[0].Value.Reveal()) != "legacy-value" {
		t.Fatal("legacy plaintext env not decoded")
	}
	codes := map[string]int{}
	for _, issue := range issues {
		codes[issue.Code]++
	}
	if codes["UNSUPPORTED_FIELD"] != 2 {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestAgentsReaderUnreadableEnvIsFatal(t *testing.T) {
	ctx := context.Background()
	root := agentFixture(t)
	writeTestKey(t, root)
	insertAgentRow(t, root, "ag1", "Alpha", "alpha-cli", "ask", "!!!not-base64-not-json!!!", 1)
	_, _, err := (Reader{}).Agents(ctx, root)
	if err == nil || !strings.Contains(err.Error(), "source secret unreadable") {
		t.Fatalf("err = %v, want SOURCE_SECRET_UNREADABLE", err)
	}
}

func TestMCPServersReaderTransportsAndSecrets(t *testing.T) {
	ctx := context.Background()
	root := agentFixture(t)
	key := writeTestKey(t, root)
	sealedHeaders := sealTestSecret(t, key, [][2]string{{"Authorization", "Bearer x"}})
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	insert := func(id, name, transport, headersEnc string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO mcp_servers(id,name,transport,command,args_json,env_enc,url,headers_enc,enabled,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,1,1,2)`, id, name, transport, "cmd", "[]", "", "http://x", headersEnc); err != nil {
			t.Fatal(err)
		}
	}
	insert("m1", "good", "http", sealedHeaders)
	insert("m2", "bad", "websocket", "")
	db.Close()

	records, issues, err := (Reader{}).MCPServers(ctx, root)
	if err != nil {
		t.Fatalf("MCPServers: %v", err)
	}
	if len(records) != 1 || records[0].Name != "good" {
		t.Fatalf("records = %+v", records)
	}
	if len(records[0].Headers) != 1 || string(records[0].Headers[0].Value.Reveal()) != "Bearer x" {
		t.Fatalf("headers = %+v", records[0].Headers)
	}
	if len(issues) != 1 || issues[0].Field != "transport" {
		t.Fatalf("issues = %+v", issues)
	}
}

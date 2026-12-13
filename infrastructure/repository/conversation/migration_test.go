package repoconversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// migFixture builds stored-format lines directly from the record types —
// including tooltype "injection", which the enum no longer names because
// this migration is what retires the stored shape.
func migCallRecord(id, name, typ, input, output string, outputSet bool) toolCallRecord {
	return toolCallRecord{
		ID: id, Name: name, Input: input, Output: output, OutputSet: outputSet,
		Type: typ, CallAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func migMessageLine(t *testing.T, id, role, content, userType string, calls ...toolCallRecord) []byte {
	t.Helper()
	rec := &messageRecord{
		ID: id, Role: role, Content: content, UserType: userType,
		ToolCalls: calls, CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	raw, err := json.Marshal(lineRecord{Type: lineMessage, Data: rec})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func migPatchLine(t *testing.T, callID, output string) []byte {
	t.Helper()
	raw, err := json.Marshal(lineRecord{Type: lineToolOutput, CallID: callID, Output: output, OutputLatency: "12ms"})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func migPartLine(t *testing.T, messageID, toolCallID string) []byte {
	t.Helper()
	raw, err := json.Marshal(lineRecord{
		Type: lineMessagePart, MessageID: messageID,
		Part: &messagePartRecord{Kind: "approval", ToolCallID: toolCallID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func migUserLine(t *testing.T, id, content string) []byte {
	t.Helper()
	return migMessageLine(t, id, enum.RoleUser.String(), content, "")
}

func writeMigFile(t *testing.T, path string, lines ...[]byte) {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		b.Write(l)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// migStorage lays out <storage>/conversations/<convID>/ for the step.
func migStorage(t *testing.T, convID string) (storageDir, convDir string) {
	t.Helper()
	storageDir = t.TempDir()
	convDir = filepath.Join(storageDir, "conversations", convID)
	return storageDir, convDir
}

func migLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, m)
	}
	return out
}

func migData(t *testing.T, line map[string]any) map[string]any {
	t.Helper()
	data, ok := line["data"].(map[string]any)
	if !ok {
		t.Fatalf("line has no data: %v", line)
	}
	return data
}

func TestInjectionToReminderSystemOnlyMessage(t *testing.T) {
	storageDir, convDir := migStorage(t, "c1")
	backupDir := filepath.Join(t.TempDir(), "backups")

	injectionMsg := migMessageLine(t, "m2", enum.RoleSystem.String(), "", "",
		migCallRecord("call_mem", "memory", "injection", `{"path":"/ws"}`, "memory catalog text", true),
		migCallRecord("call_ws", "workspace", "injection", `{"path":"/ws"}`, "workspace changed to /ws", true),
	)
	lines := [][]byte{
		migUserLine(t, "m1", "hello"),
		injectionMsg,
		migPatchLine(t, "call_mem", "patched memory text"),
		migPartLine(t, "m2", "call_ws"),
		migMessageLine(t, "m3", enum.RoleAssistant.String(), "hi there", ""),
	}
	writeMigFile(t, filepath.Join(convDir, activeFile), lines...)

	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	got := migLines(t, filepath.Join(convDir, activeFile))
	if len(got) != 3 {
		t.Fatalf("lines = %d, want 3 (patch + part dropped)", len(got))
	}
	// m1 untouched.
	if got[0]["type"] != "message" || migData(t, got[0])["id"] != "m1" {
		t.Fatalf("m1 = %v", got[0])
	}
	// m2 became a harness reminder with the same id.
	data := migData(t, got[1])
	if data["id"] != "m2" {
		t.Fatalf("reminder id = %v", data["id"])
	}
	if data["role"] != "user" || data["userType"] != "harness" {
		t.Fatalf("role/userType = %v/%v", data["role"], data["userType"])
	}
	if _, has := data["toolCalls"]; has {
		t.Fatalf("toolCalls survived: %v", data["toolCalls"])
	}
	want := "<system-reminder>\n" +
		"Context record \"memory\":\n\npatched memory text\n\n" +
		"Context record \"workspace\":\n\nworkspace changed to /ws\n" +
		"</system-reminder>"
	if data["content"] != want {
		t.Fatalf("content = %q", data["content"])
	}
	// m3 untouched.
	if migData(t, got[2])["id"] != "m3" {
		t.Fatalf("m3 = %v", got[2])
	}
	// Backup holds the original bytes.
	bak, err := os.ReadFile(filepath.Join(backupDir, "c1", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	var orig strings.Builder
	for _, l := range lines {
		orig.Write(l)
		orig.WriteByte('\n')
	}
	if string(bak) != orig.String() {
		t.Fatal("backup does not hold original bytes")
	}
	// Second run: no changes, no new backup.
	before, _ := os.Stat(filepath.Join(convDir, activeFile))
	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(convDir, activeFile))
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("second run rewrote the file")
	}
	entries, _ := os.ReadDir(filepath.Join(backupDir, "c1"))
	if len(entries) != 1 {
		t.Fatalf("backup entries = %d", len(entries))
	}
}

func TestInjectionToReminderMixedMessage(t *testing.T) {
	storageDir, convDir := migStorage(t, "c2")
	backupDir := filepath.Join(t.TempDir(), "backups")

	mixed := migMessageLine(t, "m9", enum.RoleAssistant.String(), "calling tools", "",
		migCallRecord("call_inj", "memory", "injection", `{"path":"/ws"}`, "catalog", true),
		migCallRecord("call_tool", "exec", "origin", `{"cmd":"ls"}`, "", false),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile), mixed)

	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got := migLines(t, filepath.Join(convDir, activeFile))
	data := migData(t, got[0])
	if data["role"] != "assistant" || data["content"] != "calling tools" {
		t.Fatalf("mixed message mutated: %v", data)
	}
	calls, _ := data["toolCalls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("toolCalls = %v", data["toolCalls"])
	}
	kept := calls[0].(map[string]any)
	if kept["id"] != "call_tool" || kept["type"] != "origin" {
		t.Fatalf("kept call = %v", kept)
	}
	// Backup exists for the changed file.
	if _, err := os.Stat(filepath.Join(backupDir, "c2", activeFile)); err != nil {
		t.Fatal("mixed message file was not backed up")
	}
}

func TestInjectionToReminderSealedSegment(t *testing.T) {
	storageDir, convDir := migStorage(t, "c3")
	backupDir := filepath.Join(t.TempDir(), "backups")

	sealed := migMessageLine(t, "old1", enum.RoleSystem.String(), "", "",
		migCallRecord("call_old", "origin", "injection", `{"kind":"web"}`, "turn origin: web", true),
	)
	active := migUserLine(t, "new1", "later")
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"), sealed)
	writeMigFile(t, filepath.Join(convDir, activeFile), active)

	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	seg := migLines(t, filepath.Join(convDir, "0.jsonl"))
	data := migData(t, seg[0])
	if data["role"] != "user" || data["userType"] != "harness" {
		t.Fatalf("sealed segment not converted: %v", data)
	}
	if !strings.Contains(data["content"].(string), `Context record "origin"`) {
		t.Fatalf("sealed content = %q", data["content"])
	}
	// active.jsonl had no injections — untouched, unbacked-up.
	if _, err := os.Stat(filepath.Join(backupDir, "c3", activeFile)); !os.IsNotExist(err) {
		t.Fatal("clean file was backed up")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "c3", "0.jsonl")); err != nil {
		t.Fatal("sealed segment not backed up")
	}
}

func TestInjectionToReminderRewriteFamily(t *testing.T) {
	storageDir, convDir := migStorage(t, "c4")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// A crashed rewrite's payload and parked segment carry the same
	// injection shape — both must convert so whichever copy repair
	// publishes is already migrated.
	inj := migMessageLine(t, "m1", enum.RoleSystem.String(), "", "",
		migCallRecord("call_p", "memory", "injection", `{}`, "catalog", true),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile+".rewrite"), inj)
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"+rewriteParkSuffix), inj)

	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{activeFile + ".rewrite", "0.jsonl" + rewriteParkSuffix} {
		lines := migLines(t, filepath.Join(convDir, name))
		data := migData(t, lines[0])
		if data["userType"] != "harness" {
			t.Fatalf("%s not converted: %v", name, data)
		}
	}
}

func TestInjectionToReminderCleanRoomUntouched(t *testing.T) {
	storageDir, convDir := migStorage(t, "c5")
	backupDir := filepath.Join(t.TempDir(), "backups")

	writeMigFile(t, filepath.Join(convDir, activeFile), migUserLine(t, "m1", "hi"))
	before, err := os.ReadFile(filepath.Join(convDir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(convDir, activeFile))
	if string(before) != string(after) {
		t.Fatal("clean file rewritten")
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatal("backup dir created for a clean room")
	}
}

func TestInjectionToReminderLoad(t *testing.T) {
	storageDir, convDir := migStorage(t, "c6")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// A room as released versions stored it: owner line, then the
	// injection record message, then an assistant reply.
	owner := migUserLine(t, "m1", "what is in memory?")
	inj := migMessageLine(t, "m2", enum.RoleSystem.String(), "", "",
		migCallRecord("call_mem", "memory", "injection", `{"path":"/ws"}`, "memory catalog text", true),
	)
	asst := migMessageLine(t, "m3", enum.RoleAssistant.String(), "the catalog", "")
	writeMigFile(t, filepath.Join(convDir, activeFile), owner, inj, asst)
	meta := metaRecord{
		ID: "c6", Environment: string(enum.EnvironmentLocal),
		MessageCount: 3, ActiveCount: 3, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, metaFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := migrateInjectionToReminder(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	repo := NewConversationRepository(filepath.Join(storageDir, "conversations"))
	conv, err := repo.Load(t.Context(), "c6")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("messages = %d", len(msgs))
	}
	rem := msgs[1]
	if rem.Role() != enum.RoleUser || rem.UserType() != enum.LLMUserTypeHarness {
		t.Fatalf("reminder role/usertype = %v/%v", rem.Role(), rem.UserType())
	}
	if !rem.Reminder() {
		t.Fatal("Reminder() = false on converted line")
	}
	if len(rem.ToolCalls()) != 0 {
		t.Fatalf("toolCalls = %d", len(rem.ToolCalls()))
	}
	want := "<system-reminder>\nContext record \"memory\":\n\nmemory catalog text\n</system-reminder>"
	if rem.Content() != want {
		t.Fatalf("content = %q", rem.Content())
	}
}

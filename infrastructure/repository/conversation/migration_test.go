package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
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
	for l := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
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

// --- steer_part_identity --------------------------------------------------

// migSteerUserLine writes the released shape: a folded steer record whose
// inputId deliberately differs from its message id — the migration keys
// on the id, never the request id.
func migSteerUserLine(t *testing.T, id, content, inputID string) []byte {
	t.Helper()
	rec := &messageRecord{
		ID: id, Role: enum.RoleUser.String(), Content: content,
		Steer: true, InputID: inputID,
		CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	raw, err := json.Marshal(lineRecord{Type: lineMessage, Data: rec})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// migAssistantLine writes an assistant message carrying inline parts.
func migAssistantLine(t *testing.T, id string, parts ...messagePartRecord) []byte {
	t.Helper()
	rec := &messageRecord{
		ID: id, Role: enum.RoleAssistant.String(), Parts: parts,
		CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	raw, err := json.Marshal(lineRecord{Type: lineMessage, Data: rec})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// migSteerPatchLine writes a message_part patch appending one part to a
// message — the shape AppendMessagePart stores.
func migSteerPatchLine(t *testing.T, messageID string, part messagePartRecord) []byte {
	t.Helper()
	raw, err := json.Marshal(lineRecord{
		Type: lineMessagePart, MessageID: messageID, Part: &part,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// migPartSteerInput digs steerInput out of a parsed line: the part at
// parts[idx] of a message line, or the part of a message_part patch.
func migPartSteerInput(t *testing.T, line map[string]any, idx int) (string, bool) {
	t.Helper()
	var part map[string]any
	if line["type"] == lineMessagePart {
		part, _ = line["part"].(map[string]any)
	} else {
		parts, _ := migData(t, line)["parts"].([]any)
		if idx >= len(parts) {
			t.Fatalf("parts has %d entries, want index %d", len(parts), idx)
		}
		part, _ = parts[idx].(map[string]any)
	}
	if part == nil {
		t.Fatal("part is not an object")
	}
	v, ok := part["steerInput"].(string)
	return v, ok
}

func TestSteerPartIdentityUniqueMatch(t *testing.T) {
	storageDir, convDir := migStorage(t, "s1")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// The folded records live in the sealed segment; the parts live in
	// the live tail — one logical stream across both files. inputIds
	// differ from the message ids on purpose.
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"),
		migSteerUserLine(t, "m_u1", "alpha task", "req-1"),
		migSteerUserLine(t, "m_u2", "beta task", "req-2"),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile),
		migAssistantLine(t, "m_a1",
			messagePartRecord{Kind: "text", Text: "working on it"},
			messagePartRecord{Kind: entity.MessagePartSteer, Text: "alpha task"},
		),
		migSteerPatchLine(t, "m_a1", messagePartRecord{Kind: entity.MessagePartSteer, Text: "beta task"}),
	)
	meta := metaRecord{
		ID: "s1", Environment: string(enum.EnvironmentLocal),
		MessageCount: 3, ActiveCount: 1, SealedSegments: 1,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, metaFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	active := migLines(t, filepath.Join(convDir, activeFile))
	if v, ok := migPartSteerInput(t, active[0], 1); !ok || v != "m_u1" {
		t.Fatalf("inline steerInput = %q,%v want m_u1", v, ok)
	}
	if v, ok := migPartSteerInput(t, active[1], 0); !ok || v != "m_u2" {
		t.Fatalf("patch steerInput = %q,%v want m_u2", v, ok)
	}
	// The sealed segment held only candidates — untouched, unbacked-up.
	if _, err := os.Stat(filepath.Join(backupDir, "s1", "0.jsonl")); !os.IsNotExist(err) {
		t.Fatal("candidate-only file was backed up")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "s1", activeFile)); err != nil {
		t.Fatal("changed file not backed up")
	}

	// The read path hydrates the same key onto the entity part.
	repo := NewConversationRepository(filepath.Join(storageDir, "conversations"))
	conv, err := repo.Load(t.Context(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, m := range conv.Messages() {
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartSteer {
				keys = append(keys, p.SteerInput)
			}
		}
	}
	if len(keys) != 2 || keys[0] != "m_u1" || keys[1] != "m_u2" {
		t.Fatalf("hydrated steer keys = %v", keys)
	}
}

func TestSteerPartIdentityAmbiguityStaysKeyless(t *testing.T) {
	storageDir, convDir := migStorage(t, "s2")
	backupDir := filepath.Join(t.TempDir(), "backups")

	steerPart := func(text string) messagePartRecord {
		return messagePartRecord{Kind: entity.MessagePartSteer, Text: text}
	}
	lines := [][]byte{
		// Two candidate records share one text — no unique pair.
		migSteerUserLine(t, "m_d1", "dup text", "req-d1"),
		migSteerUserLine(t, "m_d2", "dup text", "req-d2"),
		migAssistantLine(t, "m_a1", steerPart("dup text")),
		// One candidate, two keyless parts — still ambiguous.
		migSteerUserLine(t, "m_s1", "solo text", "req-s1"),
		migAssistantLine(t, "m_a2", steerPart("solo text")),
		migAssistantLine(t, "m_a3", steerPart("solo text")),
		// The same user id stored twice — the id itself is ambiguous.
		migSteerUserLine(t, "m_x1", "twice id", "req-x1"),
		migSteerUserLine(t, "m_x1", "twice id", "req-x1"),
		migAssistantLine(t, "m_a4", steerPart("twice id")),
		// An already-keyed part reserves its id; a second keyless part
		// with the same text must not steal it.
		migSteerUserLine(t, "m_k1", "keyed text", "req-k1"),
		migAssistantLine(t, "m_a5",
			messagePartRecord{Kind: entity.MessagePartSteer, Text: "keyed text", SteerInput: "m_k1"},
			steerPart("keyed text"),
		),
		// A user record without the steer flag is not a candidate.
		migUserLine(t, "m_p1", "plain text"),
		migAssistantLine(t, "m_a6", steerPart("plain text")),
		// A steer part inside a user message is not assistant context —
		// hand-written because the typed record path would not produce it.
		[]byte(`{"type":"message","data":{"id":"m_u8","role":"user","content":"carrier2","createdAt":"2025-01-02T03:04:05Z","parts":[{"kind":"steer","text":"hidden text"}]}}`),
		migSteerUserLine(t, "m_h1", "hidden text", "req-h1"),
		// A patch targeting a user message does not count.
		migSteerUserLine(t, "m_w1", "patch wrong target", "req-w1"),
		migSteerPatchLine(t, "m_u8", steerPart("patch wrong target")),
	}
	writeMigFile(t, filepath.Join(convDir, activeFile), lines...)

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	got := migLines(t, filepath.Join(convDir, activeFile))
	// Every steer part must still be keyless — except the one part that
	// was already keyed before the run, which keeps exactly its key.
	keyedSeen := 0
	for i, line := range got {
		if line["type"] != lineMessage && line["type"] != lineMessagePart {
			continue
		}
		check := func(part map[string]any, where string) {
			if part["kind"] != entity.MessagePartSteer {
				return
			}
			v, ok := part["steerInput"].(string)
			switch {
			case !ok || v == "":
			case v == "m_k1" && part["text"] == "keyed text":
				keyedSeen++
			default:
				t.Fatalf("line %d %s: unexpected steerInput %q", i, where, v)
			}
		}
		if line["type"] == lineMessagePart {
			part, _ := line["part"].(map[string]any)
			check(part, "patch")
			continue
		}
		parts, _ := migData(t, line)["parts"].([]any)
		for _, p := range parts {
			part, _ := p.(map[string]any)
			check(part, "parts")
		}
	}
	if keyedSeen != 1 {
		t.Fatalf("pre-keyed parts seen = %d, want 1", keyedSeen)
	}
	// Nothing changed → no backup.
	if _, err := os.Stat(filepath.Join(backupDir, "s2")); !os.IsNotExist(err) {
		t.Fatal("ambiguous room was backed up")
	}
}

func TestSteerPartIdentityRewriteFamilyIndependent(t *testing.T) {
	storageDir, convDir := migStorage(t, "s3")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// Canonical stream: record in the sealed segment, part in the tail.
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"),
		migSteerUserLine(t, "m_c1", "canon task", "req-c1"),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile),
		migAssistantLine(t, "m_ca", messagePartRecord{Kind: entity.MessagePartSteer, Text: "canon task"}),
	)
	// The payload is a crashed rewrite's complete alternate stream — it
	// carries its own pair AND verbatim copies of the canonical records.
	// If alternates leaked into canonical matching, m_c1 would count
	// twice and the canonical part would stay keyless.
	writeMigFile(t, filepath.Join(convDir, activeFile+".rewrite"),
		migSteerUserLine(t, "m_c1", "canon task", "req-c1"),
		migSteerUserLine(t, "m_p1", "payload task", "req-p1"),
		migAssistantLine(t, "m_pa", messagePartRecord{Kind: entity.MessagePartSteer, Text: "canon task"}),
		migAssistantLine(t, "m_pb", messagePartRecord{Kind: entity.MessagePartSteer, Text: "payload task"}),
	)
	// A parked segment is an independent fragment: its own pair migrates
	// inside itself.
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"+rewriteParkSuffix),
		migSteerUserLine(t, "m_k1", "parked task", "req-k1"),
		migAssistantLine(t, "m_ka", messagePartRecord{Kind: entity.MessagePartSteer, Text: "parked task"}),
	)

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	// Canonical paired despite the payload's duplicate records.
	active := migLines(t, filepath.Join(convDir, activeFile))
	if v, ok := migPartSteerInput(t, active[0], 0); !ok || v != "m_c1" {
		t.Fatalf("canonical steerInput = %q,%v want m_c1", v, ok)
	}
	// Payload migrated on its own stream: both its parts keyed.
	payload := migLines(t, filepath.Join(convDir, activeFile+".rewrite"))
	if v, ok := migPartSteerInput(t, payload[2], 0); !ok || v != "m_c1" {
		t.Fatalf("payload canon-copy steerInput = %q,%v want m_c1", v, ok)
	}
	if v, ok := migPartSteerInput(t, payload[3], 0); !ok || v != "m_p1" {
		t.Fatalf("payload own steerInput = %q,%v want m_p1", v, ok)
	}
	// Parked fragment paired inside itself.
	parked := migLines(t, filepath.Join(convDir, "0.jsonl"+rewriteParkSuffix))
	if v, ok := migPartSteerInput(t, parked[1], 0); !ok || v != "m_k1" {
		t.Fatalf("parked steerInput = %q,%v want m_k1", v, ok)
	}
	// All three files backed up under their own names.
	for _, name := range []string{activeFile, activeFile + ".rewrite", "0.jsonl" + rewriteParkSuffix} {
		if _, err := os.Stat(filepath.Join(backupDir, "s3", name)); err != nil {
			t.Fatalf("%s not backed up", name)
		}
	}
}

func TestSteerPartIdentityIdempotent(t *testing.T) {
	storageDir, convDir := migStorage(t, "s4")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// Two independent pairs across the segment boundary.
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"),
		migSteerUserLine(t, "m_s1", "sealed task", "req-s1"),
		migAssistantLine(t, "m_sa", messagePartRecord{Kind: entity.MessagePartSteer, Text: "sealed task"}),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile),
		migSteerUserLine(t, "m_l1", "live task", "req-l1"),
		migAssistantLine(t, "m_la", messagePartRecord{Kind: entity.MessagePartSteer, Text: "live task"}),
	)

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	seg := migLines(t, filepath.Join(convDir, "0.jsonl"))
	if v, _ := migPartSteerInput(t, seg[1], 0); v != "m_s1" {
		t.Fatalf("sealed steerInput = %q want m_s1", v)
	}
	tail := migLines(t, filepath.Join(convDir, activeFile))
	if v, _ := migPartSteerInput(t, tail[1], 0); v != "m_l1" {
		t.Fatalf("tail steerInput = %q want m_l1", v)
	}

	// Backup bytes are the pre-migration originals.
	for name, wantID := range map[string]string{"0.jsonl": "m_s1", activeFile: "m_l1"} {
		bak, err := os.ReadFile(filepath.Join(backupDir, "s4", name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(bak), `"steerInput"`) {
			t.Fatalf("%s backup already holds the migrated key", name)
		}
		_ = wantID
	}

	// Second run: byte-identical files, no new backups.
	before := map[string][]byte{}
	for _, name := range []string{"0.jsonl", activeFile} {
		raw, err := os.ReadFile(filepath.Join(convDir, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = raw
	}
	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	for name, raw := range before {
		after, err := os.ReadFile(filepath.Join(convDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(raw) {
			t.Fatalf("%s rewritten on rerun", name)
		}
	}
	entries, err := os.ReadDir(filepath.Join(backupDir, "s4"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("backup entries = %d, want 2", len(entries))
	}
}

func TestSteerPartIdentityPartialRerun(t *testing.T) {
	storageDir, convDir := migStorage(t, "s5")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// The state a crash mid-run leaves: one file already keyed, the
	// other still holding its keyless pair.
	writeMigFile(t, filepath.Join(convDir, "0.jsonl"),
		migSteerUserLine(t, "m_d1", "done task", "req-d1"),
		migAssistantLine(t, "m_da",
			messagePartRecord{Kind: entity.MessagePartSteer, Text: "done task", SteerInput: "m_d1"},
		),
	)
	writeMigFile(t, filepath.Join(convDir, activeFile),
		migSteerUserLine(t, "m_t1", "todo task", "req-t1"),
		migAssistantLine(t, "m_ta", messagePartRecord{Kind: entity.MessagePartSteer, Text: "todo task"}),
	)

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	tail := migLines(t, filepath.Join(convDir, activeFile))
	if v, _ := migPartSteerInput(t, tail[1], 0); v != "m_t1" {
		t.Fatalf("tail steerInput = %q want m_t1", v)
	}
	// The already-migrated file was not rewritten or re-backed-up.
	if _, err := os.Stat(filepath.Join(backupDir, "s5", "0.jsonl")); !os.IsNotExist(err) {
		t.Fatal("already-migrated file was backed up")
	}
	seg := migLines(t, filepath.Join(convDir, "0.jsonl"))
	if v, _ := migPartSteerInput(t, seg[1], 0); v != "m_d1" {
		t.Fatalf("pre-keyed steerInput = %q want m_d1", v)
	}
}

func TestSteerPartIdentityPreservesUnknownFields(t *testing.T) {
	storageDir, convDir := migStorage(t, "s6")
	backupDir := filepath.Join(t.TempDir(), "backups")

	writeMigFile(t, filepath.Join(convDir, activeFile),
		migSteerUserLine(t, "m_u1", "odd task", "req-u1"),
		// Hand-written: unknown keys at envelope, data, and part level —
		// plus a non-string scalar a future field might use.
		[]byte(`{"type":"message","x-top":42,"data":{"id":"m_a1","role":"assistant","content":"","createdAt":"2025-01-02T03:04:05Z","future":{"a":[1,2]},"parts":[{"kind":"steer","text":"odd task","extra":"keep","n":7}]}}`),
	)

	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got := migLines(t, filepath.Join(convDir, activeFile))
	line := got[1]
	if line["x-top"] != float64(42) {
		t.Fatalf("envelope unknown field lost: %v", line)
	}
	data := migData(t, line)
	future, _ := data["future"].(map[string]any)
	if future == nil {
		t.Fatalf("data unknown field lost: %v", data)
	}
	parts, _ := data["parts"].([]any)
	part, _ := parts[0].(map[string]any)
	if part["extra"] != "keep" || part["n"] != float64(7) {
		t.Fatalf("part unknown fields lost: %v", part)
	}
	if part["steerInput"] != "m_u1" {
		t.Fatalf("steerInput = %v want m_u1", part["steerInput"])
	}
}

func TestSteerPartIdentityErrors(t *testing.T) {
	storageDir, convDir := migStorage(t, "s7")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// A corrupt interior line propagates — readLines only forgives a
	// torn tail.
	writeMigFile(t, filepath.Join(convDir, activeFile),
		[]byte(`{not json`),
		migUserLine(t, "m1", "hi"),
	)
	if err := migrateSteerPartIdentity(t.Context(), storageDir, backupDir); err == nil {
		t.Fatal("corrupt line did not surface an error")
	}

	// Cancellation propagates before any file is touched.
	storageDir2, convDir2 := migStorage(t, "s8")
	writeMigFile(t, filepath.Join(convDir2, activeFile), migUserLine(t, "m1", "hi"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := migrateSteerPartIdentity(ctx, storageDir2, backupDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
}

// --- agent_options_map_to_list ---------------------------------------------

// writeMetaRaw plants a meta.json verbatim — the released shapes under
// test are hand-written JSON the current record type cannot produce.
func writeMetaRaw(t *testing.T, convDir, raw string) {
	t.Helper()
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, metaFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentOptionsMapToList(t *testing.T) {
	storageDir, convDir := migStorage(t, "c1")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// Key order is deliberately not alphabetical, and a nested object
	// sits beside the converted member: the rewrite must keep both.
	orig := `{"id":"c1","environment":"local","title":"Room","usage":{"inputTokens":7,"outputTokens":3},"agentOptions":{"reasoning_effort":"max","mode":"bypass"},"createdAt":"2025-01-02T03:04:05Z"}`
	writeMetaRaw(t, convDir, orig)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}

	want := `{"id":"c1","environment":"local","title":"Room","usage":{"inputTokens":7,"outputTokens":3},"agentOptions":[{"id":"mode","value":"bypass"},{"id":"reasoning_effort","value":"max"}],"createdAt":"2025-01-02T03:04:05Z"}`
	got, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("meta.json = %s", got)
	}
	// The backup holds the original bytes.
	bak, err := os.ReadFile(filepath.Join(backupDir, "c1", metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(bak) != orig {
		t.Fatal("backup does not hold original bytes")
	}
}

func TestAgentOptionsEmptyMap(t *testing.T) {
	storageDir, convDir := migStorage(t, "c2")
	backupDir := filepath.Join(t.TempDir(), "backups")

	writeMetaRaw(t, convDir, `{"id":"c2","environment":"local","agentOptions":{}}`)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"id":"c2","environment":"local","agentOptions":[]}` {
		t.Fatalf("meta.json = %s", got)
	}
}

func TestAgentOptionsArrayUntouched(t *testing.T) {
	storageDir, convDir := migStorage(t, "c3")
	backupDir := filepath.Join(t.TempDir(), "backups")

	orig := `{"id":"c3","environment":"local","agentOptions":[{"id":"mode","value":"bypass"}]}`
	writeMetaRaw(t, convDir, orig)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatal("array-shaped meta.json was rewritten")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "c3")); !os.IsNotExist(err) {
		t.Fatal("clean file was backed up")
	}
}

func TestAgentOptionsAbsentUntouched(t *testing.T) {
	storageDir, convDir := migStorage(t, "c4")
	backupDir := filepath.Join(t.TempDir(), "backups")

	orig := `{"id":"c4","environment":"local","title":"no options"}`
	writeMetaRaw(t, convDir, orig)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatal("meta.json without agentOptions was rewritten")
	}
}

func TestAgentOptionsNonStringValue(t *testing.T) {
	storageDir, convDir := migStorage(t, "c5")
	backupDir := filepath.Join(t.TempDir(), "backups")

	orig := `{"id":"c5","environment":"local","agentOptions":{"mode":123,"other":"ok"}}`
	writeMetaRaw(t, convDir, orig)

	err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir)
	if err == nil {
		t.Fatal("non-string option value did not surface an error")
	}
	if !strings.Contains(err.Error(), "c5") || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("error = %v, want room id and key", err)
	}
	got, _ := os.ReadFile(filepath.Join(convDir, metaFile))
	if string(got) != orig {
		t.Fatal("file was rewritten despite the error")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "c5")); !os.IsNotExist(err) {
		t.Fatal("failed room was backed up")
	}
}

func TestAgentOptionsSecondRunNoop(t *testing.T) {
	storageDir, convDir := migStorage(t, "c6")
	backupDir := filepath.Join(t.TempDir(), "backups")

	writeMetaRaw(t, convDir, `{"id":"c6","environment":"local","agentOptions":{"mode":"bypass"}}`)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(convDir, metaFile))
	if string(before) != string(after) {
		t.Fatal("second run rewrote the file")
	}
	entries, _ := os.ReadDir(filepath.Join(backupDir, "c6"))
	if len(entries) != 1 {
		t.Fatalf("backup entries = %d, want 1", len(entries))
	}
}

func TestAgentOptionsStepRegistered(t *testing.T) {
	steps := FileMigrationSteps()
	if len(steps) != 7 {
		t.Fatalf("steps = %d, want 7", len(steps))
	}
	last := steps[6]
	if last.Version != 8 || last.Name != "worker_takeout" || last.Apply == nil {
		t.Fatalf("step 8 = %+v", last)
	}
	if prior := steps[5]; prior.Version != 7 || prior.Name != "dispatch_provenance" || prior.Apply == nil {
		t.Fatalf("step 7 = %+v", prior)
	}
	if steps[4].Version != 6 || steps[4].Name != "agent_options_by_model" || steps[4].Apply == nil {
		t.Fatalf("step 6 = %+v", steps[4])
	}
	if steps[3].Version != 4 || steps[3].Name != "browser_recording_takeout" {
		t.Fatalf("step 4 changed: %+v", steps[3])
	}
}

func TestAgentOptionsByModelMigration(t *testing.T) {
	storageDir, convDir := migStorage(t, "ao-by-model")
	backupDir := filepath.Join(t.TempDir(), "backups")
	writeMetaRaw(t, convDir, `{"id":"c7","modelId":"grok-4.7","agentId":"a","agentOptions":[{"id":"fast","value":"true"}],"messageCount":0,"activeCount":0,"usage":{},"environment":"local","createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"}`)
	if err := migrateAgentOptionsByModel(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(convDir, metaFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["agentOptions"]; ok {
		t.Fatalf("agentOptions survived: %s", got)
	}
	var byModel map[string][]struct {
		ID, Value string
	}
	if err := json.Unmarshal(doc["agentOptionsByModel"], &byModel); err != nil {
		t.Fatal(err)
	}
	picks := byModel["grok-4.7"]
	if len(picks) != 1 || picks[0].ID != "fast" || picks[0].Value != "true" {
		t.Fatalf("agentOptionsByModel = %+v", byModel)
	}
}

func TestAgentOptionsByModelMigrationNoopWhenMapPresent(t *testing.T) {
	storageDir, convDir := migStorage(t, "ao-by-model-noop")
	backupDir := filepath.Join(t.TempDir(), "backups")
	before := `{"id":"c8","modelId":"m","agentOptionsByModel":{"m":[{"id":"x","value":"y"}]},"messageCount":0,"activeCount":0,"usage":{},"environment":"local","createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"}`
	writeMetaRaw(t, convDir, before)
	if err := migrateAgentOptionsByModel(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(convDir, metaFile))
	if before != string(after) {
		t.Fatalf("file changed:\nbefore=%s\nafter=%s", before, after)
	}
}

func TestAgentOptionsByModelMigrationSecondRunNoop(t *testing.T) {
	storageDir, convDir := migStorage(t, "ao-by-model-rerun")
	backupDir := filepath.Join(t.TempDir(), "backups")
	writeMetaRaw(t, convDir, `{"id":"c9","modelId":"grok-4.7","agentOptions":[{"id":"fast","value":"true"}],"messageCount":0,"activeCount":0,"usage":{},"environment":"local","createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"}`)
	if err := migrateAgentOptionsByModel(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(convDir, metaFile))
	if err := migrateAgentOptionsByModel(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(filepath.Join(convDir, metaFile))
	if string(after) != string(again) {
		t.Fatal("second run rewrote the file")
	}
}

func recordingMessageLine(content string, attachments, annotations string) []byte {
	return []byte(`{"type":"message","futureEnvelope":7,"data":{"id":"m1","role":"user","content":` + content + `,"recording":{"id":"rec1","status":"stopped","summary":"  summary text  "},"futureData":{"keep":true},"attachments":` + attachments + `,"annotations":` + annotations + `}}`)
}

func TestBrowserRecordingTakeoutPreservesContentAndUnknownFields(t *testing.T) {
	storageDir, convDir := migStorage(t, "takeout-content")
	backupDir := filepath.Join(t.TempDir(), "backups")
	orig := []byte(`{"type":"message","futureEnvelope":7,"data":{"id":"m1","role":"user","content":"keep this text","recording":{"id":"rec1","status":"stopped","summary":"summary"},"futureData":{"keep":true},"attachments":[],"annotations":[]}}`)
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(convDir, activeFile)
	if err := os.WriteFile(path, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	lines := migLines(t, path)
	if len(lines) != 1 || lines[0]["futureEnvelope"] != float64(7) {
		t.Fatalf("envelope = %#v", lines)
	}
	data := migData(t, lines[0])
	if _, ok := data["recording"]; ok {
		t.Fatalf("recording remains: %#v", data)
	}
	if data["content"] != "keep this text" || data["futureData"].(map[string]any)["keep"] != true || data["attachments"] == nil || data["annotations"] == nil {
		t.Fatalf("data changed unexpectedly: %#v", data)
	}
	backup, err := os.ReadFile(filepath.Join(backupDir, "takeout-content", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != string(orig) {
		t.Fatalf("backup = %s", backup)
	}
}

func TestBrowserRecordingTakeoutRecordingOnlyText(t *testing.T) {
	cases := []struct{ name, recording, want string }{
		{"with-summary", `{"id":"r1","status":"stopped","summary":"  sum  "}`, "Browser recording r1 (stopped)\n\nsum"},
		{"without-summary", `{"id":"r2","status":"done"}`, "Browser recording r2 (done)"},
		{"without-status", `{"id":"r3","summary":""}`, "Browser recording r3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storageDir, convDir := migStorage(t, "only")
			path := filepath.Join(convDir, activeFile)
			line := []byte(`{"type":"message","data":{"id":"m1","role":"user","content":"","recording":` + tc.recording + `}}`)
			writeMigFile(t, path, line)
			if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, t.TempDir()); err != nil {
				t.Fatal(err)
			}
			data := migData(t, migLines(t, path)[0])
			if data["content"] != tc.want {
				t.Fatalf("content = %#v, want %q", data["content"], tc.want)
			}
		})
	}
}

func TestBrowserRecordingTakeoutKeepsEmptyTextWithAttachmentsOrAnnotations(t *testing.T) {
	for _, tc := range []struct{ name, attachments, annotations string }{
		{"attachments", `[{"uri":"u1"}]`, `[]`},
		{"annotations", `[]`, `[{"pickId":"p1"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storageDir, convDir := migStorage(t, "empty-"+tc.name)
			path := filepath.Join(convDir, activeFile)
			writeMigFile(t, path, recordingMessageLine(`""`, tc.attachments, tc.annotations))
			if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, t.TempDir()); err != nil {
				t.Fatal(err)
			}
			data := migData(t, migLines(t, path)[0])
			if data["content"] != "" {
				t.Fatalf("content = %#v", data["content"])
			}
			if _, ok := data["recording"]; ok {
				t.Fatalf("recording remains: %#v", data)
			}
		})
	}
}

func TestBrowserRecordingTakeoutCleansHistoryCopies(t *testing.T) {
	storageDir, convDir := migStorage(t, "copies")
	backupDir := t.TempDir()
	for _, name := range []string{"0.jsonl", activeFile, rewritePayload, "1.jsonl" + rewriteParkSuffix} {
		writeMigFile(t, filepath.Join(convDir, name), recordingMessageLine(`"copy"`, `[]`, `[]`))
	}
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0.jsonl", activeFile, rewritePayload, "1.jsonl" + rewriteParkSuffix} {
		data := migData(t, migLines(t, filepath.Join(convDir, name))[0])
		if _, ok := data["recording"]; ok {
			t.Errorf("%s still has recording", name)
		}
		if _, err := os.Stat(filepath.Join(backupDir, "copies", name)); err != nil {
			t.Errorf("%s backup: %v", name, err)
		}
	}
	forkDir := filepath.Join(storageDir, "conversations", "fork-copy")
	forkPath := filepath.Join(forkDir, activeFile)
	writeMigFile(t, forkPath, recordingMessageLine(`"fork"`, `[]`, `[]`))
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	fork := migData(t, migLines(t, forkPath)[0])
	if _, ok := fork["recording"]; ok {
		t.Fatal("fork copy retains recording")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "fork-copy", activeFile)); err != nil {
		t.Fatalf("fork copy backup: %v", err)
	}
}

func TestBrowserRecordingTakeoutLeavesCleanRoomUntouchedAndCorruptFileIsSafe(t *testing.T) {
	storageDir, convDir := migStorage(t, "clean")
	backupDir := filepath.Join(t.TempDir(), "backups")
	path := filepath.Join(convDir, activeFile)
	writeMigFile(t, path, migUserLine(t, "m1", "plain"))
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	afterInfo, _ := os.Stat(path)
	if string(after) != string(before) || !afterInfo.ModTime().Equal(info.ModTime()) {
		t.Fatal("clean file was changed")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "clean")); !os.IsNotExist(err) {
		t.Fatal("clean file was backed up")
	}

	storageDir2, convDir2 := migStorage(t, "corrupt")
	badPath := filepath.Join(convDir2, activeFile)
	if err := os.MkdirAll(convDir2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storageDir2, "recordings", "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir2, "recordings", "nested", "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := []byte("{not json\n{\"type\":\"message\",\"data\":{\"id\":\"m2\",\"role\":\"user\",\"content\":\"keep\"}}\n")
	if err := os.WriteFile(badPath, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	err = migrateBrowserRecordingTakeout(t.Context(), storageDir2, filepath.Join(t.TempDir(), "backups"))
	if err == nil || !strings.Contains(err.Error(), activeFile) {
		t.Fatalf("error = %v, want filename", err)
	}
	got, _ := os.ReadFile(badPath)
	if string(got) != string(bad) {
		t.Fatal("corrupt file changed")
	}
	if _, err := os.Stat(filepath.Join(storageDir2, "recordings")); err != nil {
		t.Fatalf("recordings removed on error: %v", err)
	}
}

func TestBrowserRecordingTakeoutRemovesRecordingStoreAndIsNoop(t *testing.T) {
	storageDir, _ := migStorage(t, "noop")
	backupDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(storageDir, "recordings", "r1", "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "recordings", "r1", "artifacts", "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(storageDir, "recordings")); !os.IsNotExist(err) {
		t.Fatal("recordings tree remains")
	}
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	if err := migrateBrowserRecordingTakeout(t.Context(), t.TempDir(), t.TempDir()); err != nil {
		t.Fatalf("missing conversations: %v", err)
	}
}

func TestBrowserRecordingTakeoutStepRegisteredAndRoomLoads(t *testing.T) {
	steps := FileMigrationSteps()
	if len(steps) != 7 || steps[5].Version != 7 || steps[5].Name != "dispatch_provenance" || steps[5].Apply == nil {
		t.Fatalf("step = %+v", steps)
	}
	if steps[6].Version != 8 || steps[6].Name != "worker_takeout" || steps[6].Apply == nil {
		t.Fatalf("step 8 = %+v", steps[6])
	}
	if steps[3].Version != 4 || steps[3].Name != "browser_recording_takeout" || steps[3].Apply == nil {
		t.Fatalf("step 4 = %+v", steps[3])
	}
	storageDir, convDir := migStorage(t, "loaded")
	writeMetaRaw(t, convDir, `{"id":"loaded","environment":"local","title":"room","messageCount":1,"activeCount":1,"createdAt":"2025-01-02T03:04:05Z","updatedAt":"2025-01-02T03:04:05Z"}`)
	writeMigFile(t, filepath.Join(convDir, activeFile), recordingMessageLine(`""`, `[]`, `[]`))
	if err := migrateBrowserRecordingTakeout(t.Context(), storageDir, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	repo := NewConversationRepository(filepath.Join(storageDir, "conversations"))
	conv, err := repo.Load(t.Context(), "loaded")
	if err != nil {
		t.Fatalf("Load converted room: %v", err)
	}
	if conv == nil {
		t.Fatal("loaded room is nil")
	}
}

func TestAgentOptionsConvertedRoomLoads(t *testing.T) {
	storageDir, convDir := migStorage(t, "c7")
	backupDir := filepath.Join(t.TempDir(), "backups")

	// The room shape that stopped boot: map agentOptions plus enough
	// meta for Info to project.
	writeMetaRaw(t, convDir, `{"id":"c7","environment":"local","title":"old room","agentId":"a","agentOptions":{"mode":"bypass","reasoning_effort":"max"},"messageCount":0,"activeCount":0,"createdAt":"2025-01-02T03:04:05Z","updatedAt":"2025-01-02T03:04:05Z"}`)

	if err := migrateAgentOptionsToList(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	if err := migrateAgentOptionsByModel(t.Context(), storageDir, backupDir); err != nil {
		t.Fatal(err)
	}
	repo := NewConversationRepository(filepath.Join(storageDir, "conversations"))
	info, err := repo.Info(t.Context(), "c7")
	if err != nil {
		t.Fatalf("Info on converted room: %v", err)
	}
	if info.ID != "c7" {
		t.Fatalf("info id = %q", info.ID)
	}
	conv, err := repo.Load(t.Context(), "c7")
	if err != nil {
		t.Fatalf("Load on converted room: %v", err)
	}
	got := conv.AgentOptions()
	if mode, _ := got.Value("mode"); mode != "bypass" {
		t.Fatalf("converted mode = %q, want bypass (picks=%v)", mode, got)
	}
	if effort, _ := got.Value("reasoning_effort"); effort != "max" {
		t.Fatalf("converted reasoning_effort = %q, want max (picks=%v)", effort, got)
	}
}

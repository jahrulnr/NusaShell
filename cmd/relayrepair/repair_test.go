package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestRepairDryRunWritesNothingAndApplyIsIdempotent(t *testing.T) {
	store := t.TempDir()
	writeFixture(t, store)
	before := snapshot(t, store)

	dry, err := Repair(store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if dry.RelayWithoutUserType != 6 || dry.ParseableHead != 5 || dry.UnparsedHead != 2 {
		t.Fatalf("dry-run counts = untyped %d parseable %d unparsed %d", dry.RelayWithoutUserType, dry.ParseableHead, dry.UnparsedHead)
	}
	if dry.AgentOptionsLegacy != 1 || dry.AgentOptionsUnreadable != 1 {
		t.Fatalf("options = legacy %d unreadable %d", dry.AgentOptionsLegacy, dry.AgentOptionsUnreadable)
	}
	if dry.FilesSelected != 5 || dry.FilesRewritten != 0 || dry.Backup != "" {
		t.Fatalf("dry-run wrote: %+v", dry)
	}
	if !bytes.Equal(snapshot(t, store), before) {
		t.Fatal("dry-run changed a file")
	}
	if _, err := os.Stat(filepath.Join(store, ".relay-repair-backup")); !os.IsNotExist(err) {
		t.Fatal("dry-run created a backup directory")
	}

	preActive := mustRead(t, filepath.Join(store, "conversations", "c_ROOM", "active.jsonl"))
	backup := filepath.Join(t.TempDir(), "backup")
	applied, err := Repair(store, Options{Apply: true, BackupDir: backup})
	if err != nil {
		t.Fatal(err)
	}
	if applied.FilesRewritten != 5 || applied.Backup != backup {
		t.Fatalf("apply = %+v", applied)
	}
	orig, err := os.ReadFile(filepath.Join(backup, "conversations", "c_ROOM", "active.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, preActive) {
		t.Fatal("backup bytes differ from the file dry-run left in place")
	}

	active := mustRead(t, filepath.Join(store, "conversations", "c_ROOM", "active.jsonl"))
	saw := map[string]string{}
	for row := range bytes.SplitSeq(bytes.TrimSuffix(active, []byte("\n")), []byte("\n")) {
		if len(row) == 0 || row[0] != '{' {
			continue
		}
		var env struct {
			Type string `json:"type"`
			Data struct {
				Content  string `json:"content"`
				UserType string `json:"userType"`
			} `json:"data"`
			CallID string `json:"callId"`
		}
		if err := json.Unmarshal(row, &env); err != nil {
			t.Fatal(err)
		}
		if env.Type == "tool_output" {
			if env.CallID != "call_keep" {
				t.Fatalf("tool line = %s", row)
			}
			continue
		}
		saw[env.Data.Content] = env.Data.UserType
	}
	for _, body := range []string{"ship it", "again"} {
		if saw[body] != "relay" {
			t.Fatalf("body %q userType = %q, want relay with the head removed", body, saw[body])
		}
	}
	if content, ut := findContent(saw, "not the notice"); ut != "relay" || !strings.Contains(content, "[From thread ") {
		t.Fatalf("unparsed line content=%q userType=%q", content, ut)
	}
	if content, ut := findContent(saw, "owner typed this"); ut != "origin" || !strings.HasPrefix(content, "[From thread ") {
		t.Fatalf("owner line content=%q userType=%q", content, ut)
	}
	if content, ut := findContent(saw, "blocked"); ut != "relay" || !strings.HasPrefix(content, "[From thread ") {
		t.Fatalf("blocked line content=%q userType=%q", content, ut)
	}
	if _, ut := findContent(saw, "already clean"); ut != "relay" {
		t.Fatalf("clean relay line userType=%q", ut)
	}
	spill := mustRead(t, filepath.Join(store, "conversations", "c_ROOM", "tool-output", "spill.jsonl"))
	if !bytes.Contains(spill, []byte("[From thread @otter Planner")) {
		t.Fatal("tool-output was rewritten")
	}
	part := mustRead(t, filepath.Join(store, "conversations", "c_PART", "active.jsonl"))
	if !bytes.HasSuffix(part, []byte("PARTIAL")) {
		t.Fatalf("torn tail = %q", part[len(part)-20:])
	}
	refFile := mustRead(t, filepath.Join(store, "conversations", "c_REF", "active.jsonl"))
	var env struct {
		Data struct {
			Content    string `json:"content"`
			UserType   string `json:"userType"`
			References []struct {
				Label string `json:"label"`
				Start int    `json:"start"`
				End   int    `json:"end"`
			} `json:"references"`
			Relay struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"relay"`
		} `json:"data"`
	}
	if err := json.Unmarshal(refFile, &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Content != "see main.go please" || env.Data.UserType != "relay" || env.Data.Relay.Label != "otter" {
		t.Fatalf("ref line = %+v", env.Data)
	}
	if len(env.Data.References) != 1 || env.Data.References[0].Start != 4 || env.Data.References[0].End != 11 || env.Data.References[0].Label != "main.go" {
		t.Fatalf("shifted reference = %+v", env.Data.References)
	}
	meta := mustRead(t, filepath.Join(store, "conversations", "c_LEGACY", "meta.json"))
	var sel valueobject.ConfigSelections
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(meta, &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(doc["agentOptions"], &sel); err != nil {
		t.Fatal(err)
	}
	if len(sel) != 2 || sel[0].ID != "effort" || sel[1].Value != "bypass" {
		t.Fatalf("agentOptions = %+v", []valueobject.ConfigSelection(sel))
	}
	array := mustRead(t, filepath.Join(store, "conversations", "c_ARRAY", "meta.json"))
	if !bytes.Contains(array, []byte(`"agentOptions":[{"id":"mode","value":"ask"}]`)) {
		t.Fatal("an array agentOptions was rewritten")
	}

	after := snapshot(t, store)
	second, err := Repair(store, Options{Apply: true, BackupDir: filepath.Join(t.TempDir(), "unused")})
	if err != nil {
		t.Fatal(err)
	}
	if second.RelayWithoutUserType != 0 || second.ParseableHead != 0 || second.UnparsedHead != 2 {
		t.Fatalf("second pass counts = untyped %d parseable %d unparsed %d", second.RelayWithoutUserType, second.ParseableHead, second.UnparsedHead)
	}
	if second.AgentOptionsLegacy != 0 || second.AgentOptionsUnreadable != 1 || second.FilesSelected != 0 || second.FilesRewritten != 0 {
		t.Fatalf("second pass = %+v", second)
	}
	if !bytes.Equal(snapshot(t, store), after) {
		t.Fatal("second pass changed a file")
	}
	if _, err := os.Stat(second.Backup); !os.IsNotExist(err) && second.Backup != "" {
		t.Fatal("second pass created a backup")
	}
}

func writeFixture(t *testing.T, store string) {
	t.Helper()
	head := valueobject.NewRelay("c_src", "otter", "Planner").Head()
	room := filepath.Join(store, "conversations", "c_ROOM")
	if err := os.MkdirAll(filepath.Join(room, "tool-output"), 0o755); err != nil {
		t.Fatal(err)
	}
	var active bytes.Buffer
	active.Write(line(t, head+"ship it", "", nil, nil))
	active.WriteByte('\n')
	active.Write(line(t, head+"again", "relay", nil, nil))
	active.WriteByte('\n')
	active.Write(line(t, "[From thread @a (c_1)]\nnot the notice\n\nleave me", "", nil, nil))
	active.WriteByte('\n')
	active.Write(line(t, head+"owner typed this", "origin", nil, nil))
	active.WriteByte('\n')
	active.Write(line(t, "already clean", "relay", map[string]string{"id": "c_src", "label": "otter"}, nil))
	active.WriteByte('\n')
	active.Write(line(t, head+"blocked", "", nil, []map[string]any{{"kind": "file", "id": "x", "label": "[Fro", "start": 0, "end": 4}}))
	active.WriteByte('\n')
	active.WriteString(`{"type":"tool_output","callId":"call_keep","output":"kept"}`)
	active.WriteByte('\n')
	if err := os.WriteFile(filepath.Join(room, "active.jsonl"), active.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sealed := append(line(t, head+"sealed body", "", nil, nil), '\n')
	if err := os.WriteFile(filepath.Join(room, "0.jsonl"), sealed, 0o644); err != nil {
		t.Fatal(err)
	}
	spill := append(line(t, head+"not a transcript", "", nil, nil), '\n')
	if err := os.WriteFile(filepath.Join(room, "tool-output", "spill.jsonl"), spill, 0o644); err != nil {
		t.Fatal(err)
	}
	building := filepath.Join(store, "conversations", ".building", "c_ROOM")
	if err := os.MkdirAll(building, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(building, "meta.json"), []byte(`{"agentOptions":{"mode":"ghost"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	partDir := filepath.Join(store, "conversations", "c_PART")
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	part := append(line(t, head+"partial body", "", nil, nil), '\n')
	part = append(part, []byte("PARTIAL")...)
	if err := os.WriteFile(filepath.Join(partDir, "active.jsonl"), part, 0o644); err != nil {
		t.Fatal(err)
	}

	refDir := filepath.Join(store, "conversations", "c_REF")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "see main.go please"
	content := head + body
	start := len(head) + len("see ")
	refLine := append(line(t, content, "", nil, []map[string]any{{
		"kind": "file", "id": "main.go", "label": "main.go", "start": start, "end": start + len("main.go"),
	}}), '\n')
	if err := os.WriteFile(filepath.Join(refDir, "active.jsonl"), refLine, 0o644); err != nil {
		t.Fatal(err)
	}

	writeMeta(t, store, "c_LEGACY", `{"id":"c_LEGACY","title":"Room","agentOptions":{"mode":"bypass","effort":"high"}}`+"\n")
	writeMeta(t, store, "c_ARRAY", `{"id":"c_ARRAY","agentOptions":[{"id":"mode","value":"ask"}]}`+"\n")
	writeMeta(t, store, "c_BAD", `{"id":"c_BAD","agentOptions":{"mode":1}}`+"\n")
}

func writeMeta(t *testing.T, store, id, doc string) {
	t.Helper()
	dir := filepath.Join(store, "conversations", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

func line(t *testing.T, content, userType string, relay any, refs any) []byte {
	t.Helper()
	data := map[string]any{
		"id":        "m_test",
		"role":      "user",
		"content":   content,
		"createdAt": "2026-11-01T00:00:00Z",
	}
	if userType != "" {
		data["userType"] = userType
	}
	if relay != nil {
		data["relay"] = relay
	}
	if refs != nil {
		data["references"] = refs
	}
	raw, err := json.Marshal(map[string]any{"type": "message", "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// snapshot records every file under conversations so a dry run can be
// compared byte for byte. The key is the path relative to conversations.
func snapshot(t *testing.T, store string) []byte {
	t.Helper()
	var b bytes.Buffer
	root := filepath.Join(store, "conversations")
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.WriteString(rel)
		b.WriteByte('\n')
		b.Write(body)
		b.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func findContent(saw map[string]string, needle string) (string, string) {
	for content, userType := range saw {
		if strings.Contains(content, needle) {
			return content, userType
		}
	}
	return "", ""
}

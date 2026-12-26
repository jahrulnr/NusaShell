package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispatchProvenanceMigration(t *testing.T) {
	storageDir, convDir := migStorage(t, "c_disp")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	untouched := []string{
		`{"type":"message","data":{"id":"m_event","role":"user","content":"wake","origin":"board","userType":"event","event":{"source":"board","severity":"routine","title":"Tickets"}}}`,
		`{"type":"message","data":{"id":"m_owner","role":"user","content":"hi","origin":"web"}}`,
		`{"type":"message","data":{"id":"m_relay","role":"user","content":"ask","origin":"conversation","userType":"relay","relay":{"id":"c_1"}}}`,
		`{"type":"message","data":{"id":"m_hand","role":"user","content":"brief","origin":"conversation","userType":"relay","handoff":{"kind":"first"}}}`,
		`{"type":"message","data":{"id":"m_chat","role":"user","content":"yo","origin":"channel","chat":{"channel":"telegram"}}}`,
	}
	active := strings.Join(append([]string{
		`{"type":"message","data":{"id":"m_auto","role":"user","content":"run","origin":"automation"}}`,
		`{"type":"message","data":{"id":"m_board","role":"user","content":"ticket","origin":"board","userType":"origin"}}`,
	}, untouched...), "\n") + "\n"
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(convDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(activeFile, active)
	write("1.jsonl", `{"type":"message","data":{"id":"m_old","role":"user","content":"old","origin":"automation","userType":"origin"}}`+"\n")
	write(rewritePayload, `{"type":"message","data":{"id":"m_pay","role":"user","content":"pay","origin":"board"}}`+"\n")
	write("2.jsonl"+rewriteParkSuffix, `{"type":"message","data":{"id":"m_park","role":"user","content":"park","origin":"automation"}}`+"\n")
	clean := `{"type":"message","data":{"id":"m_clean","role":"user","content":"clean","origin":"web"}}` + "\n"
	write("3.jsonl", clean)

	backup := filepath.Join(t.TempDir(), "backup")
	if err := migrateDispatchProvenance(t.Context(), storageDir, backup); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(convDir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, `"id":"m_auto"`) || !strings.Contains(text, `"dispatch":{"source":"automation"}`) {
		t.Fatalf("automation line:\n%s", text)
	}
	if !strings.Contains(text, `"id":"m_board"`) || !strings.Contains(text, `"dispatch":{"source":"board"}`) {
		t.Fatalf("board origin line:\n%s", text)
	}
	for _, line := range untouched {
		if !strings.Contains(text, line) {
			t.Fatalf("untouched line changed:\n%s", text)
		}
	}
	for _, name := range []string{"1.jsonl", rewritePayload, "2.jsonl" + rewriteParkSuffix} {
		raw, err := os.ReadFile(filepath.Join(convDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"userType":"dispatch"`) {
			t.Fatalf("%s = %s", name, raw)
		}
		if _, err := os.Stat(filepath.Join(backup, "c_disp", name)); err != nil {
			t.Fatalf("backup missing for %s: %v", name, err)
		}
	}
	same, _ := os.ReadFile(filepath.Join(convDir, "3.jsonl"))
	if string(same) != clean {
		t.Fatalf("clean file changed: %s", same)
	}
	if _, err := os.Stat(filepath.Join(backup, "c_disp", "3.jsonl")); !os.IsNotExist(err) {
		t.Fatal("backup written for an unchanged file")
	}
	before := text
	if err := migrateDispatchProvenance(t.Context(), storageDir, backup); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(filepath.Join(convDir, activeFile))
	if string(again) != before {
		t.Fatal("second run changed the file")
	}

	// An interrupted run: one file already rewritten, the others not, and
	// no ledger row. The next run finishes the rest and leaves the first.
	storage2, conv2 := migStorage(t, "c_part")
	if err := os.MkdirAll(conv2, 0o700); err != nil {
		t.Fatal(err)
	}
	done := `{"type":"message","data":{"id":"m_done","role":"user","content":"done","origin":"automation","userType":"dispatch","dispatch":{"source":"automation"}}}` + "\n"
	todo := `{"type":"message","data":{"id":"m_todo","role":"user","content":"todo","origin":"board"}}` + "\n"
	if err := os.WriteFile(filepath.Join(conv2, "1.jsonl"), []byte(done), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv2, activeFile), []byte(todo), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateDispatchProvenance(t.Context(), storage2, filepath.Join(t.TempDir(), "b2")); err != nil {
		t.Fatal(err)
	}
	kept, _ := os.ReadFile(filepath.Join(conv2, "1.jsonl"))
	if string(kept) != done {
		t.Fatalf("already rewritten file changed: %s", kept)
	}
	finished, _ := os.ReadFile(filepath.Join(conv2, activeFile))
	if !strings.Contains(string(finished), `"userType":"dispatch"`) {
		t.Fatalf("interrupted run did not finish: %s", finished)
	}
}

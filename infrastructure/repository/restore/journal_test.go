package reporestore

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
)

func TestJournalRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ops := []valueobject.RestoreJournalOp{
		{Op: valueobject.RestoreJournalDisplace, Rel: "conversations/c1"},
		{Op: valueobject.RestoreJournalPlace, Rel: "conversations/c1", Staged: "storage/conversations/c1"},
		{Op: valueobject.RestoreJournalPlace, Rel: "logs/restored-20260102T030405Z", Staged: "storage/logs"},
	}
	for _, op := range ops {
		if err := JournalAppend(OSFS{}, dir, op); err != nil {
			t.Fatal(err)
		}
	}
	got, err := JournalRead(OSFS{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(ops) {
		t.Fatalf("ops %d", len(got))
	}
	for i := range ops {
		if got[i] != ops[i] {
			t.Fatalf("op %d = %+v want %+v", i, got[i], ops[i])
		}
	}
}

func TestJournalMissingIsEmpty(t *testing.T) {
	got, err := JournalRead(OSFS{}, t.TempDir())
	if err != nil || got != nil {
		t.Fatalf("got %v err %v", got, err)
	}
}

// A final line without its newline is a torn append — the operation it
// could describe never ran, so it is dropped rather than failing the
// whole journal.
func TestJournalTornFinalLine(t *testing.T) {
	dir := t.TempDir()
	if err := JournalAppend(OSFS{}, dir, valueobject.RestoreJournalOp{Op: valueobject.RestoreJournalDisplace, Rel: "uploads/f.bin"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(JournalPath(dir), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"op":"place","rel":"uploads/f.bin","staged":"storage/u`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	got, err := JournalRead(OSFS{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Op != valueobject.RestoreJournalDisplace {
		t.Fatalf("ops %+v", got)
	}
	// A file that is ONLY a torn line reads as empty.
	dir2 := t.TempDir()
	if err := os.WriteFile(JournalPath(dir2), []byte(`{"op":"place","rel":"x"`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = JournalRead(OSFS{}, dir2)
	if err != nil || len(got) != 0 {
		t.Fatalf("torn-only journal: got %v err %v", got, err)
	}
}

func TestJournalCorruptMiddleLine(t *testing.T) {
	dir := t.TempDir()
	if err := JournalAppend(OSFS{}, dir, valueobject.RestoreJournalOp{Op: valueobject.RestoreJournalDisplace, Rel: "uploads/f.bin"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(JournalPath(dir), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{not json}\n")
	f.Close()
	if err := JournalAppend(OSFS{}, dir, valueobject.RestoreJournalOp{Op: valueobject.RestoreJournalPlace, Rel: "uploads/f.bin", Staged: "storage/uploads/f.bin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := JournalRead(OSFS{}, dir); err == nil {
		t.Fatal("corrupt middle line should fail the read")
	}
}

func TestJournalRejectsUnsafeOps(t *testing.T) {
	cases := map[string]valueobject.RestoreJournalOp{
		"unknown op":        {Op: "delete", Rel: "conversations/c1"},
		"rel escapes":       {Op: valueobject.RestoreJournalDisplace, Rel: "../outside"},
		"rel absolute":      {Op: valueobject.RestoreJournalDisplace, Rel: "/etc/passwd"},
		"rel backslash":     {Op: valueobject.RestoreJournalDisplace, Rel: `conversations\c1`},
		"rel bare root":     {Op: valueobject.RestoreJournalDisplace, Rel: "conversations"},
		"rel domains":       {Op: valueobject.RestoreJournalPlace, Rel: "domains/x.json", Staged: "storage/domains/x.json"},
		"place no staged":   {Op: valueobject.RestoreJournalPlace, Rel: "conversations/c1"},
		"place bad staged":  {Op: valueobject.RestoreJournalPlace, Rel: "conversations/c1", Staged: "root/conversations/c1"},
		"place staged esc":  {Op: valueobject.RestoreJournalPlace, Rel: "conversations/c1", Staged: "storage/../x"},
		"displace w/staged": {Op: valueobject.RestoreJournalDisplace, Rel: "conversations/c1", Staged: "storage/conversations/c1"},
		// Source→destination pairs: merged databases publish only from
		// their exact work products, payload keeps its storage name,
		// input/ is never a publication source, and sidecars are
		// displace-only.
		"place db from payload":   {Op: valueobject.RestoreJournalPlace, Rel: "nusashell.db", Staged: "storage/nusashell.db"},
		"place db wrong work":     {Op: valueobject.RestoreJournalPlace, Rel: "secrets.db", Staged: "work/nusashell.db"},
		"place db missing work":   {Op: valueobject.RestoreJournalPlace, Rel: "nusashell.db", Staged: "work/vault/nusashell.db"},
		"place key wrong source":  {Op: valueobject.RestoreJournalPlace, Rel: "secrets.key", Staged: "work/vault/secrets.db"},
		"place sidecar":           {Op: valueobject.RestoreJournalPlace, Rel: "nusashell.db-wal", Staged: "work/nusashell.db"},
		"place sidecar payload":   {Op: valueobject.RestoreJournalPlace, Rel: "whatsapp.db-wal", Staged: "storage/whatsapp.db-wal"},
		"place from input":        {Op: valueobject.RestoreJournalPlace, Rel: "config.json", Staged: "input/config.json"},
		"place input as storage":  {Op: valueobject.RestoreJournalPlace, Rel: "providers/gw.json", Staged: "input/providers/gw.json"},
		"place mismatched names":  {Op: valueobject.RestoreJournalPlace, Rel: "providers/other.json", Staged: "storage/providers/gw.json"},
		"place topfile as file":   {Op: valueobject.RestoreJournalPlace, Rel: "secrets.db", Staged: "storage/secrets.db"},
		"place logs wrong source": {Op: valueobject.RestoreJournalPlace, Rel: "logs/restored-1", Staged: "storage/logs/app.log"},
	}
	for name, op := range cases {
		// The writer refuses — a bad op never reaches the journal.
		if err := JournalAppend(OSFS{}, t.TempDir(), op); err == nil {
			t.Fatalf("%s: unsafe op accepted on append: %+v", name, op)
		}
		// And a hand-written line carrying it fails the read — the
		// journal is untrusted state at recovery time.
		dir := t.TempDir()
		raw, _ := json.Marshal(op)
		if err := os.WriteFile(JournalPath(dir), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := JournalRead(OSFS{}, dir); err == nil {
			t.Fatalf("%s: unsafe op accepted on read: %+v", name, op)
		}
	}
}

// The extended allow-list: top-level database names and their sidecars,
// the settings/credentials payload roots, and the exact work→live
// publication pairs are all valid journal ops now.
func TestJournalAcceptsExtendedOps(t *testing.T) {
	ops := []valueobject.RestoreJournalOp{
		{Op: valueobject.RestoreJournalDisplace, Rel: "nusashell.db-wal"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "secrets.db-shm"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "whatsapp.db-journal"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "providers/gw.json"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "agents/a1/config.json"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "browser/profile1"},
		{Op: valueobject.RestoreJournalPlace, Rel: "nusashell.db", Staged: "work/nusashell.db"},
		{Op: valueobject.RestoreJournalPlace, Rel: "secrets.db", Staged: "work/vault/secrets.db"},
		{Op: valueobject.RestoreJournalPlace, Rel: "secrets.key", Staged: "work/vault/secrets.key"},
		{Op: valueobject.RestoreJournalPlace, Rel: "whatsapp.db", Staged: "storage/whatsapp.db"},
		{Op: valueobject.RestoreJournalPlace, Rel: "providers/gw.json", Staged: "storage/providers/gw.json"},
		{Op: valueobject.RestoreJournalPlace, Rel: "agents/a1/config.json", Staged: "storage/agents/a1/config.json"},
		{Op: valueobject.RestoreJournalPlace, Rel: "browser/profile1", Staged: "storage/browser/profile1"},
	}
	for _, op := range ops {
		if err := JournalAppend(OSFS{}, t.TempDir(), op); err != nil {
			t.Fatalf("valid op rejected on append: %+v: %v", op, err)
		}
		dir := t.TempDir()
		raw, _ := json.Marshal(op)
		if err := os.WriteFile(JournalPath(dir), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := JournalRead(OSFS{}, dir); err != nil {
			t.Fatalf("valid op rejected on read: %+v: %v", op, err)
		}
	}
}

func TestJournalReadFailureSurfaces(t *testing.T) {
	dir := t.TempDir()
	// A directory where the journal file should be → ReadFile errors.
	if err := os.MkdirAll(JournalPath(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := JournalRead(OSFS{}, dir); err == nil {
		t.Fatal("unreadable journal should surface an error, not an empty list")
	}
}

func TestRetiredRecordingsAreSkippedByReplaceAndExtendStaging(t *testing.T) {
	var buf bytes.Buffer
	archive := repobackup.NewArchive(&buf)
	for _, entry := range []struct {
		category   valueobject.BackupCategory
		name, body string
	}{
		{valueobject.BackupChats, "storage/conversations/c1/meta.json", "meta"},
		{valueobject.BackupLogs, "storage/logs/app.log", "log"},
		{valueobject.BackupLogs, "storage/recordings/r1/nested/event.jsonl", "recording"},
		{valueobject.BackupUploads, "storage/uploads/u1.bin", "upload"},
	} {
		if err := archive.Add(entry.category, entry.name, bytes.NewBufferString(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := archive.Finish(valueobject.BackupManifest{AppVersion: "test", MigrationNumber: 66, CreatedAt: time.Now(), Categories: valueobject.AllBackupCategories}); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "archive.zip")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	read, err := repobackup.OpenArchive(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()

	staging := filepath.Join(t.TempDir(), "replace")
	var staged []valueobject.BackupFile
	if err := StageArchive(read, staging, OSFS{}, func(f valueobject.BackupFile) { staged = append(staged, f) }); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"conversations/c1/meta.json", "logs/app.log", "uploads/u1.bin"} {
		if _, err := os.Stat(filepath.Join(staging, "root", filepath.FromSlash(rel))); err != nil {
			t.Errorf("non-recording entry %s not staged: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(staging, "root", "recordings")); !os.IsNotExist(err) {
		t.Fatalf("recordings staged: %v", err)
	}
	for _, f := range staged {
		if strings.HasPrefix(f.Name, "storage/recordings/") {
			t.Fatalf("onFile included retired entry: %+v", f)
		}
	}
	if len(staged) != 3 {
		t.Fatalf("onFile count = %d, want 3: %+v", len(staged), staged)
	}

	for _, selected := range []bool{true, false} {
		entries, err := ExtendEntries(read.Entries(), valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{valueobject.BackupLogs: selected}})
		if err != nil {
			t.Fatalf("logs selected=%v: %v", selected, err)
		}
		for _, f := range entries {
			if strings.HasPrefix(f.Name, "storage/recordings/") {
				t.Fatalf("logs selected=%v returned recording: %+v", selected, f)
			}
			if f.Category == valueobject.BackupLogs && !selected {
				t.Fatalf("unselected logs returned: %+v", f)
			}
		}
		if selected {
			foundLog := false
			for _, f := range entries {
				if f.Name == "storage/logs/app.log" {
					foundLog = true
				}
			}
			if !foundLog {
				t.Fatal("selected log is absent")
			}
		}
	}
}

func TestStageArchiveCategories(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	mk := func(entries map[string][]byte, cats map[string]valueobject.BackupCategory) *fakeArchive {
		return &fakeArchive{entries: entries, cats: cats}
	}

	t.Run("empty selection still creates extend/storage", func(t *testing.T) {
		arc := mk(map[string][]byte{
			"storage/conversations/c1/meta.json": []byte("{}"),
			"config.json":                        []byte("{}"),
		}, map[string]valueobject.BackupCategory{
			"storage/conversations/c1/meta.json": valueobject.BackupChats,
			"config.json":                        valueobject.BackupSettings,
		})
		if err := StageArchiveCategories(arc, staging, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{valueobject.BackupUploads: true}}, OSFS{}, nil); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(filepath.Join(staging, ExtendName, "storage"))
		if err != nil || !fi.IsDir() {
			t.Fatalf("extend/storage missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(staging, ExtendName, "storage", "conversations")); !os.IsNotExist(err) {
			t.Fatal("unselected category staged")
		}
	})

	t.Run("category owns its roots", func(t *testing.T) {
		arc := mk(map[string][]byte{
			"storage/conversations/c1/meta.json": []byte("meta"),
			"storage/uploads/f.bin":              []byte("up"),
			"storage/picks/p.bin":                []byte("pk"),
			"storage/recordings/r1/x.bin":        []byte("rc"),
			"storage/logs/app.log":               []byte("lg"),
			"storage/nusashell.db":               []byte("DB"),
		}, map[string]valueobject.BackupCategory{
			"storage/conversations/c1/meta.json": valueobject.BackupChats,
			"storage/uploads/f.bin":              valueobject.BackupUploads,
			"storage/picks/p.bin":                valueobject.BackupUploads,
			"storage/recordings/r1/x.bin":        valueobject.BackupLogs,
			"storage/logs/app.log":               valueobject.BackupLogs,
			"storage/nusashell.db":               valueobject.BackupSettings,
		})
		cats := map[valueobject.BackupCategory]bool{
			valueobject.BackupChats: true, valueobject.BackupUploads: true, valueobject.BackupLogs: true,
		}
		if err := StageArchiveCategories(arc, staging, valueobject.RestoreSelection{Categories: cats}, OSFS{}, nil); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{
			"conversations/c1/meta.json", "uploads/f.bin", "picks/p.bin",
			"logs/app.log",
		} {
			if _, err := os.Stat(filepath.Join(staging, ExtendName, "storage", filepath.FromSlash(p))); err != nil {
				t.Fatalf("%s not staged: %v", p, err)
			}
		}
		// settings was not selected — the DB never lands.
		if _, err := os.Stat(filepath.Join(staging, ExtendName, "storage", "nusashell.db")); !os.IsNotExist(err) {
			t.Fatal("nusashell.db staged for file-only extend")
		}
	})

	t.Run("mistagged path refused without mutation", func(t *testing.T) {
		staging2 := filepath.Join(dir, "staging2")
		arc := mk(map[string][]byte{
			"storage/providers/gw.json":       []byte("{}"),
			"storage/conversations/c1/m.json": []byte("m"),
			"storage/nusashell.db":            []byte("DB"),
		}, map[string]valueobject.BackupCategory{
			"storage/providers/gw.json":       valueobject.BackupChats, // lies: providers is settings territory
			"storage/conversations/c1/m.json": valueobject.BackupChats,
			"storage/nusashell.db":            valueobject.BackupChats, // the DB is never a chat file
		})
		cats := map[valueobject.BackupCategory]bool{valueobject.BackupChats: true}
		err := StageArchiveCategories(arc, staging2, valueobject.RestoreSelection{Categories: cats}, OSFS{}, nil)
		if err == nil {
			t.Fatal("mistagged entry should be refused")
		}
		// Entries iterate in manifest order — either mistagged entry may
		// be the one refused; both must be absent from disk.
		for _, bad := range []string{"providers/gw.json", "nusashell.db"} {
			if _, statErr := os.Stat(filepath.Join(staging2, ExtendName, "storage", filepath.FromSlash(bad))); !os.IsNotExist(statErr) {
				t.Fatalf("%s written despite refusal", bad)
			}
		}
	})

	t.Run("mistagged entry ignored until its owner is selected", func(t *testing.T) {
		staging3 := filepath.Join(dir, "staging3")
		arc := mk(map[string][]byte{
			"storage/uploads/f.bin": []byte("u"),
		}, map[string]valueobject.BackupCategory{
			"storage/uploads/f.bin": valueobject.BackupMemory, // memory owns no storage roots
		})
		// Memory is selected but uploads content is not wanted — the
		// entry's canonical owner decides, so it is ignored.
		sel := valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{valueobject.BackupMemory: true}}
		if err := StageArchiveCategories(arc, staging3, sel, OSFS{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(staging3, ExtendName, "storage", "uploads", "f.bin")); !os.IsNotExist(err) {
			t.Fatal("unselected owner content staged")
		}
		// Selecting the true owner exposes the mistag: refuse.
		staging4 := filepath.Join(dir, "staging4")
		sel.Categories[valueobject.BackupUploads] = true
		if err := StageArchiveCategories(arc, staging4, sel, OSFS{}, nil); err == nil {
			t.Fatal("mistagged entry should be refused once its owner is selected")
		}
	})
}

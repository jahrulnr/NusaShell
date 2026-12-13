package valueobject

import (
	"strings"
	"testing"
	"time"
)

func goodManifest() BackupManifest {
	return BackupManifest{
		AppVersion:     "test",
		CreatedAt:      time.Now(),
		Categories:     []BackupCategory{BackupChats, BackupSettings},
		RunningThreads: []string{"c_1"},
		Files: []BackupFile{
			{Name: "config.json", Category: BackupSettings, Size: 12, SHA256: strings.Repeat("a", 64)},
			{Name: "storage/conversations/c_1/meta.json", Category: BackupChats, Size: 0, SHA256: strings.Repeat("b", 64)},
		},
	}
}

func TestBackupManifestValidate(t *testing.T) {
	if err := goodManifest().Validate(); err != nil {
		t.Fatalf("good manifest rejected: %v", err)
	}
	bad := map[string]func(*BackupManifest){
		"unknown category": func(m *BackupManifest) {
			m.Categories = []BackupCategory{"everything"}
		},
		"duplicate category": func(m *BackupManifest) {
			m.Categories = []BackupCategory{BackupChats, BackupChats}
		},
		"file unknown category": func(m *BackupManifest) {
			m.Files[0].Category = "misc"
		},
		"duplicate file name": func(m *BackupManifest) {
			m.Files = append(m.Files, m.Files[0])
		},
		"parent reference": func(m *BackupManifest) {
			m.Files[0].Name = "../escape"
		},
		"absolute name": func(m *BackupManifest) {
			m.Files[0].Name = "/abs/path"
		},
		"empty segment": func(m *BackupManifest) {
			m.Files[0].Name = "a//b"
		},
		"dot segment": func(m *BackupManifest) {
			m.Files[0].Name = "a/./b"
		},
		"backslash": func(m *BackupManifest) {
			m.Files[0].Name = `a\b`
		},
		"short sha": func(m *BackupManifest) {
			m.Files[0].SHA256 = "abc"
		},
		"non-hex sha": func(m *BackupManifest) {
			m.Files[0].SHA256 = strings.Repeat("z", 64)
		},
		"negative size": func(m *BackupManifest) {
			m.Files[0].Size = -1
		},
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			m := goodManifest()
			mutate(&m)
			if err := m.Validate(); err == nil {
				t.Fatalf("manifest with %s validated", name)
			}
		})
	}
}

func TestParseBackupCategory(t *testing.T) {
	for _, c := range AllBackupCategories {
		got, ok := ParseBackupCategory(string(c))
		if !ok || got != c {
			t.Fatalf("ParseBackupCategory(%q) = %q, %v", c, got, ok)
		}
	}
	if _, ok := ParseBackupCategory("nope"); ok {
		t.Fatal("unknown category parsed")
	}
	if len(AllBackupCategories) != 6 {
		t.Fatalf("AllBackupCategories holds %d entries", len(AllBackupCategories))
	}
}

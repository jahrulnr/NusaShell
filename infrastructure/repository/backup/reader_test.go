package repobackup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func zipBytes(t *testing.T, entries map[string]string, extra ...func(*zip.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, fn := range extra {
		fn(zw)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func goodManifest(t *testing.T, files []valueobject.BackupFile) valueobject.BackupManifest {
	t.Helper()
	return valueobject.BackupManifest{
		AppVersion: "test", MigrationNumber: 1, CreatedAt: time.Now(),
		Categories: valueobject.AllBackupCategories, Files: files,
	}
}

func manifestJSON(t *testing.T, m valueobject.BackupManifest) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func fileEntry(name, body string) valueobject.BackupFile {
	sum := sha256Sum(body)
	return valueobject.BackupFile{Name: name, Category: valueobject.BackupSettings, Size: int64(len(body)), SHA256: sum}
}

func sha256Sum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeArchive(t *testing.T, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func archiveErrorCode(t *testing.T, err error) string {
	t.Helper()
	ae, ok := err.(*ArchiveError)
	if !ok {
		t.Fatalf("err = %T %v, want *ArchiveError", err, err)
	}
	return ae.Code
}

func TestOpenArchiveGood(t *testing.T) {
	files := []valueobject.BackupFile{fileEntry("config.json", "{}"), fileEntry("storage/x.txt", "data")}
	entries := map[string]string{
		"config.json":   "{}",
		"storage/x.txt": "data",
		"manifest.json": manifestJSON(t, goodManifest(t, files)),
	}
	path := writeArchive(t, zipBytes(t, entries))
	r, err := OpenArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := r.Manifest().AppVersion; got != "test" {
		t.Fatalf("appVersion = %q", got)
	}
	if err := r.Verify(); err != nil {
		t.Fatal(err)
	}
	rc, err := r.Open("config.json")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rc)
	rc.Close()
	if string(body) != "{}" {
		t.Fatalf("entry body = %q", body)
	}
	if _, err := r.Open("manifest.json"); archiveErrorCode(t, err) != CodeEntryUnlisted {
		t.Fatalf("Open(manifest.json) code = %v", err)
	}
}

func TestOpenArchiveNotAZip(t *testing.T) {
	path := writeArchive(t, []byte("this is not a zip at all"))
	_, err := OpenArchive(path)
	if archiveErrorCode(t, err) != CodeManifestMissing {
		t.Fatalf("code = %v", err)
	}
}

func TestOpenArchiveManifestMissing(t *testing.T) {
	path := writeArchive(t, zipBytes(t, map[string]string{"config.json": "{}"}))
	_, err := OpenArchive(path)
	if archiveErrorCode(t, err) != CodeManifestMissing {
		t.Fatalf("code = %v", err)
	}
}

func TestOpenArchiveManifestInvalid(t *testing.T) {
	// syntactically broken JSON
	path := writeArchive(t, zipBytes(t, map[string]string{"manifest.json": "{not json"}))
	_, err := OpenArchive(path)
	if archiveErrorCode(t, err) != CodeManifestInvalid {
		t.Fatalf("code = %v", err)
	}
	// structurally invalid: file listed twice
	dup := valueobject.BackupFile{Name: "a.txt", Category: valueobject.BackupSettings, Size: 1, SHA256: sha256Sum("x")}
	m := goodManifest(t, []valueobject.BackupFile{dup, dup})
	path = writeArchive(t, zipBytes(t, map[string]string{
		"manifest.json": manifestJSON(t, m), "a.txt": "x",
	}))
	_, err = OpenArchive(path)
	if archiveErrorCode(t, err) != CodeManifestInvalid {
		t.Fatalf("code = %v", err)
	}
}

func TestVerifyEntryUnlisted(t *testing.T) {
	files := []valueobject.BackupFile{fileEntry("config.json", "{}")}
	path := writeArchive(t, zipBytes(t, map[string]string{
		"manifest.json":   manifestJSON(t, goodManifest(t, files)),
		"config.json":     "{}",
		"secret/extra.db": "x",
	}))
	r, err := OpenArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if archiveErrorCode(t, r.Verify()) != CodeEntryUnlisted {
		t.Fatalf("code = %v", r.Verify())
	}
}

func TestVerifyEntryMissing(t *testing.T) {
	files := []valueobject.BackupFile{fileEntry("config.json", "{}"), fileEntry("gone.txt", "y")}
	path := writeArchive(t, zipBytes(t, map[string]string{
		"manifest.json": manifestJSON(t, goodManifest(t, files)),
		"config.json":   "{}",
	}))
	r, err := OpenArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if archiveErrorCode(t, r.Verify()) != CodeEntryMissing {
		t.Fatalf("code = %v", r.Verify())
	}
}

func TestVerifyChecksumMismatch(t *testing.T) {
	// manifest tells the truth about size but a wrong sha256
	bad := valueobject.BackupFile{Name: "config.json", Category: valueobject.BackupSettings, Size: 2, SHA256: sha256Sum("no")}
	path := writeArchive(t, zipBytes(t, map[string]string{
		"manifest.json": manifestJSON(t, goodManifest(t, []valueobject.BackupFile{bad})),
		"config.json":   "{}",
	}))
	r, err := OpenArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if archiveErrorCode(t, r.Verify()) != CodeChecksumMismatch {
		t.Fatalf("code = %v", r.Verify())
	}
}

func TestVerifySizeMismatch(t *testing.T) {
	// manifest declares 5 bytes; the entry holds 100 — the size+1 guard
	// stops the read before the whole entry is consumed.
	big := strings.Repeat("z", 100)
	wrong := valueobject.BackupFile{Name: "big.bin", Category: valueobject.BackupSettings, Size: 5, SHA256: sha256Sum(big)}
	path := writeArchive(t, zipBytes(t, map[string]string{
		"manifest.json": manifestJSON(t, goodManifest(t, []valueobject.BackupFile{wrong})),
		"big.bin":       big,
	}))
	r, err := OpenArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if archiveErrorCode(t, r.Verify()) != CodeSizeMismatch {
		t.Fatalf("code = %v", r.Verify())
	}
}

func TestOpenArchiveNameInvalid(t *testing.T) {
	for _, name := range []string{"../evil", "/abs", `back\slash`, "a//b", "./dot"} {
		path := writeArchive(t, zipBytes(t, map[string]string{
			"manifest.json": "{}",
			name:            "x",
		}))
		_, err := OpenArchive(path)
		if archiveErrorCode(t, err) != CodeNameInvalid {
			t.Fatalf("name %q: code = %v", name, err)
		}
	}
	// duplicate entry names: zip allows them; the reader refuses at open.
	var buf2 bytes.Buffer
	zw2 := zip.NewWriter(&buf2)
	w, _ := zw2.Create("manifest.json")
	w.Write([]byte("{}"))
	for i := 0; i < 2; i++ {
		w, _ := zw2.Create("dup.txt")
		w.Write([]byte("x"))
	}
	zw2.Close()
	path := writeArchive(t, buf2.Bytes())
	_, err := OpenArchive(path)
	if archiveErrorCode(t, err) != CodeNameInvalid {
		t.Fatalf("dup names: code = %v", err)
	}
}

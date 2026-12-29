package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestViewerFor(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G'}
	for _, tc := range []struct {
		name string
		head []byte
		want ViewerKind
	}{
		{"photo.PNG", png, ViewerImage},
		{"clip.Mp4", nil, ViewerVideo},
		{"song.mp3", nil, ViewerAudio},
		{"paper.pdf", nil, ViewerPDF},
		{"notes.md", nil, ViewerMarkdown},
		{"graph.mmd", nil, ViewerDiagram},
		{"data.csv", nil, ViewerTable},
		{"page.html", nil, ViewerHTML},
		{"page.htm", nil, ViewerHTML},
		{"sheet.xlsx", nil, ViewerOffice},
		{"doc.odt", nil, ViewerOffice},
		{"plain.txt", []byte("hello world"), ViewerText},
		{"noext", []byte("plain text\n"), ViewerText},
		{"empty", nil, ViewerText},
		{"binary", []byte{0x00, 0x01, 0x02}, ViewerUnsupported},
		{"badutf8", []byte{'a', 0xFF, 'b'}, ViewerUnsupported},
		// A rune the 512-byte head cut off still reads as text.
		{"cutrune", append([]byte(strings.Repeat("a", 511)), 0xC3), ViewerText},
		{"cutrune3", append([]byte(strings.Repeat("a", 510)), 0xE2, 0x82), ViewerText},
		// …but a genuinely invalid tail is not text.
		{"badlead", append([]byte(strings.Repeat("a", 511)), 0xFF), ViewerUnsupported},
		{"badcont", append([]byte(strings.Repeat("a", 511)), 0xC3, 0x28), ViewerUnsupported},
	} {
		if got := ViewerFor(tc.name, tc.head); got != tc.want {
			t.Errorf("ViewerFor(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestViewerKindEditable(t *testing.T) {
	for _, k := range []ViewerKind{ViewerText, ViewerMarkdown, ViewerTable, ViewerDiagram} {
		if !k.Editable() {
			t.Errorf("%s must be editable", k)
		}
	}
	for _, k := range []ViewerKind{ViewerImage, ViewerVideo, ViewerAudio, ViewerPDF, ViewerHTML, ViewerOffice, ViewerUnsupported} {
		if k.Editable() {
			t.Errorf("%s must not be editable", k)
		}
	}
}

func TestRevision(t *testing.T) {
	data := []byte("the file's bytes")
	sum := sha256.Sum256(data)
	if got, want := Revision(data), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("Revision = %q, want %q", got, want)
	}
}

func TestDocumentHostLabel(t *testing.T) {
	label := "d-0123456789abcdef0123456789abcdef.localhost"
	for _, host := range []string{label, label + ":8080", label + ":1"} {
		got, ok := DocumentHostLabel(host)
		if !ok || got != label {
			t.Errorf("DocumentHostLabel(%q) = %q, %v; want %q, true", host, got, ok, label)
		}
	}
	for _, host := range []string{
		"",
		"example.com",
		"d-0123456789abcdef0123456789abcde.localhost",   // 31 hex
		"d-0123456789abcdef0123456789abcdef0.localhost", // 33 hex
		"d-0123456789ABCDEF0123456789abcdef.localhost",  // uppercase
		"d-0123456789abcdef0123456789abcdeg.localhost",  // non-hex
		"x-0123456789abcdef0123456789abcdef.localhost",
		"d-0123456789abcdef0123456789abcdef.example.com",
		"localhost",
		"d-0123456789abcdef0123456789abcdef.localhost.evil.com",
	} {
		if got, ok := DocumentHostLabel(host); ok {
			t.Errorf("DocumentHostLabel(%q) = %q, true; want false", host, got)
		}
	}
}

func TestDocumentAsset(t *testing.T) {
	for _, rel := range []string{
		"style.css", "css/site.css", "a b.png", "report.final.html",
		"deep/nested/dir/file.js",
	} {
		if !DocumentAsset(rel) {
			t.Errorf("DocumentAsset(%q) = false, want true", rel)
		}
	}
	for _, rel := range []string{
		"", "/abs/path", "../escape", "a/../../b", "a/./b", ".env",
		".git/config", "a//b", "a/", "/", "\\win\\path", "a\\b",
		"_ns/meta", "_ns/app/x.js", "C:/win/path", "c:\\win",
		"~/home/file", "~user/file",
	} {
		if DocumentAsset(rel) {
			t.Errorf("DocumentAsset(%q) = true, want false", rel)
		}
	}
	// "_ns" is banned only as the first segment.
	if !DocumentAsset("sub/_ns/file.txt") {
		t.Error("DocumentAsset(\"sub/_ns/file.txt\") = false, want true")
	}
}

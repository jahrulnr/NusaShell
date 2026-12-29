package transport

import (
	"mime"
	"net/http"
	"testing"
)

const sandboxCSP = "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox"

func servedHeaders(t *testing.T, name, kind string, head []byte, download bool) http.Header {
	t.Helper()
	h := http.Header{}
	ServeFileHeaders(h, name, kind, head, download)
	return h
}

func dispositionOf(t *testing.T, h http.Header) (string, string) {
	t.Helper()
	d, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil {
		t.Fatalf("Content-Disposition %q: %v", h.Get("Content-Disposition"), err)
	}
	return d, params["filename"]
}

// The one rule every owner-file route shares: media and PDF open in
// place, text opens as plain text even when its extension or content
// type says otherwise, and everything else — or download=1 — saves.
func TestServeFileHeaders(t *testing.T) {
	md := []byte("# Title\n\nsome **markdown** text\n")
	html := []byte("<!doctype html><html><body><script>alert(1)</script></body></html>")
	jsonDoc := []byte(`{"a": 1}`)
	ts := []byte("const x: number = 1;\nexport default x;\n")
	mp4 := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, make([]byte, 32)...)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	pdf := append([]byte("%PDF-1.7\n"), make([]byte, 64)...)
	zip := append([]byte("PK\x03\x04"), make([]byte, 64)...)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	utf16 := append([]byte{0xFF, 0xFE, 'h', 0, 'i', 0}, make([]byte, 32)...)

	for _, c := range []struct {
		name       string
		file       string
		kind       string
		head       []byte
		download   bool
		wantType   string
		wantDisp   string
		wantCSP    string
		wantNamed  string
		wantViewer string
	}{
		{"markdown", "notes.md", "text/markdown", md, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "notes.md", "markdown"},
		{"html shows source", "page.html", "text/html", html, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "page.html", "html"},
		{"json", "data.json", "application/json", jsonDoc, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "data.json", "text"},
		{"ts is text not video", "main.ts", "video/mp2t", ts, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "main.ts", "text"},
		{"mp4 plays", "clip.mp4", "video/mp4", mp4, false, "video/mp4", "inline", sandboxCSP, "clip.mp4", "video"},
		{"svg sandboxed", "icon.svg", "image/svg+xml", svg, false, "image/svg+xml", "inline", sandboxCSP, "icon.svg", "image"},
		{"pdf no CSP", "doc.pdf", "application/pdf", pdf, false, "application/pdf", "inline", "", "doc.pdf", "pdf"},
		{"zip downloads", "bundle.zip", "application/zip", zip, false, "application/zip", "attachment", sandboxCSP, "bundle.zip", "unsupported"},
		{"md with download", "notes.md", "text/markdown", md, true, "text/plain; charset=utf-8", "attachment", sandboxCSP, "notes.md", "markdown"},
		{"utf16 keeps charset", "old.txt", "text/plain", utf16, false, "text/plain; charset=utf-16le", "inline", sandboxCSP, "old.txt", "unsupported"},
		{"png off the head", "pic.png", "", png, false, "image/png", "inline", sandboxCSP, "pic.png", "image"},
		{"spaced name", "my file.md", "text/markdown", md, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "my file.md", "markdown"},
		{"non-ascii name", "résumé.md", "text/markdown", md, false, "text/plain; charset=utf-8", "inline", sandboxCSP, "résumé.md", "markdown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := servedHeaders(t, c.file, c.kind, c.head, c.download)
			if got := h.Get("Content-Type"); got != c.wantType {
				t.Errorf("Content-Type = %q, want %q", got, c.wantType)
			}
			disp, name := dispositionOf(t, h)
			if disp != c.wantDisp || name != c.wantNamed {
				t.Errorf("disposition = %q name %q, want %q %q", disp, name, c.wantDisp, c.wantNamed)
			}
			if got := h.Get("Content-Security-Policy"); got != c.wantCSP {
				t.Errorf("CSP = %q, want %q", got, c.wantCSP)
			}
			if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("nosniff = %q", got)
			}
			if got := h.Get("X-Viewer-Kind"); got != c.wantViewer {
				t.Errorf("X-Viewer-Kind = %q, want %q", got, c.wantViewer)
			}
		})
	}
}

// A kind carrying parameters compares on its base type.
func TestServeFileHeadersBaseType(t *testing.T) {
	h := servedHeaders(t, "x.bin", "IMAGE/PNG; foo=bar", []byte("not really an image"), false)
	if got := h.Get("Content-Type"); got != "IMAGE/PNG; foo=bar" {
		t.Fatalf("Content-Type = %q", got)
	}
	if disp, _ := dispositionOf(t, h); disp != "inline" {
		t.Fatalf("disposition = %q — image/ base is media even mixed-case", disp)
	}
}

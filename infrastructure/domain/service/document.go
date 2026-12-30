package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"unicode/utf8"
)

// ViewerKind is how the document page shows a local file: a built-in
// viewer, a text surface, or nothing yet.
type ViewerKind string

const (
	ViewerImage       ViewerKind = "image"
	ViewerVideo       ViewerKind = "video"
	ViewerAudio       ViewerKind = "audio"
	ViewerPDF         ViewerKind = "pdf"
	ViewerMarkdown    ViewerKind = "markdown" // .md .markdown
	ViewerDiagram     ViewerKind = "diagram"  // .mmd .mermaid
	ViewerTable       ViewerKind = "table"    // .csv .tsv
	ViewerHTML        ViewerKind = "html"     // .html .htm
	ViewerText        ViewerKind = "text"
	ViewerOffice      ViewerKind = "office" // .doc .docx .xls .xlsx .ppt .pptx .odt .ods .odp .rtf
	ViewerUnsupported ViewerKind = "unsupported"
)

// viewerByExtension maps a lower-case file extension (with its dot) to
// the viewer that plays it. Anything absent falls through to the head
// sniff in ViewerFor.
var viewerByExtension = map[string]ViewerKind{
	".png": ViewerImage, ".jpg": ViewerImage, ".jpeg": ViewerImage,
	".gif": ViewerImage, ".webp": ViewerImage, ".svg": ViewerImage,
	".bmp": ViewerImage, ".ico": ViewerImage, ".avif": ViewerImage,
	".tif": ViewerImage, ".tiff": ViewerImage,
	".mp4": ViewerVideo, ".webm": ViewerVideo, ".mov": ViewerVideo,
	".m4v": ViewerVideo, ".ogv": ViewerVideo,
	".mp3": ViewerAudio, ".wav": ViewerAudio, ".ogg": ViewerAudio,
	".oga": ViewerAudio, ".m4a": ViewerAudio, ".flac": ViewerAudio,
	".aac": ViewerAudio, ".opus": ViewerAudio, ".weba": ViewerAudio,
	".pdf": ViewerPDF,
	".md":  ViewerMarkdown, ".markdown": ViewerMarkdown,
	".mmd": ViewerDiagram, ".mermaid": ViewerDiagram,
	".csv": ViewerTable, ".tsv": ViewerTable,
	".html": ViewerHTML, ".htm": ViewerHTML,
	".doc": ViewerOffice, ".docx": ViewerOffice, ".xls": ViewerOffice,
	".xlsx": ViewerOffice, ".ppt": ViewerOffice, ".pptx": ViewerOffice,
	".odt": ViewerOffice, ".ods": ViewerOffice, ".odp": ViewerOffice,
	".rtf": ViewerOffice,
}

// ViewerFor answers how a file named name showing head — its first
// bytes, at most 512 — is viewed. The extension decides the media kinds;
// anything else is text when head is UTF-8 without NUL — a rune cut by
// the head's end does not count against it — and unsupported otherwise.
func ViewerFor(name string, head []byte) ViewerKind {
	if k, ok := viewerByExtension[strings.ToLower(path.Ext(name))]; ok {
		return k
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return ViewerUnsupported
	}
	if utf8Head(head) {
		return ViewerText
	}
	return ViewerUnsupported
}

// utf8Head reports whether head is UTF-8, forgiving a multi-byte rune
// the head cut off at its end: the scan stops clean at the last whole
// rune, and what remains must be a strict prefix of one encoding.
func utf8Head(head []byte) bool {
	for i := 0; i < len(head); {
		r, size := utf8.DecodeRune(head[i:])
		if r == utf8.RuneError && size <= 1 {
			return utf8CutTail(head[i:])
		}
		i += size
	}
	return true
}

// utf8CutTail reports whether tail is the beginning of a UTF-8 encoding
// the head truncated: a valid lead byte then only continuation bytes,
// fewer than the sequence needs.
func utf8CutTail(tail []byte) bool {
	if len(tail) == 0 || len(tail) > 3 {
		return false
	}
	var need int
	switch b := tail[0]; {
	case b >= 0xC2 && b <= 0xDF:
		need = 2
	case b >= 0xE0 && b <= 0xEF:
		need = 3
	case b >= 0xF0 && b <= 0xF4:
		need = 4
	default:
		return false
	}
	if len(tail) >= need {
		return false
	}
	for _, b := range tail[1:] {
		if b < 0x80 || b > 0xBF {
			return false
		}
	}
	return true
}

// Editable reports whether the kind's content the owner can change in
// the document page: the text-like viewers.
func (k ViewerKind) Editable() bool {
	switch k {
	case ViewerText, ViewerMarkdown, ViewerTable, ViewerDiagram:
		return true
	}
	return false
}

// Visual reports whether the kind is a file the owner looks at — a
// document, sheet, slides, PDF, image, video, or HTML page — rather than
// reads as text or plays as sound. The agent-page watcher's file
// candidates keep only these; a 3D model has no kind yet, so nothing
// claims it here.
func (k ViewerKind) Visual() bool {
	switch k {
	case ViewerImage, ViewerVideo, ViewerPDF, ViewerHTML, ViewerOffice:
		return true
	}
	return false
}

// Revision is the content digest a document save names: sha256 hex of
// the bytes, the same digest filemanager's text read/write uses.
func Revision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TextMaxBytes caps an editable text body — 1 MiB, shared by the Files
// pane's text read/write and a document capability's save.
const TextMaxBytes = 1 << 20

// TextBytes reports whether data is text the editor may hold: valid
// UTF-8 without a NUL.
func TextBytes(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

// documentHostPrefix and documentHostSuffix frame a capability host
// label: "d-" + 32 lowercase hex + ".localhost".
const (
	documentHostPrefix = "d-"
	documentHostSuffix = ".localhost"
	documentHostHex    = 32
)

// DocumentHostLabel validates host — "d-"+32 lowercase hex+".localhost",
// with or without a port — and answers the capability's label, the host
// name without the port. Anything else answers false.
func DocumentHostLabel(host string) (string, bool) {
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	if !strings.HasPrefix(host, documentHostPrefix) || !strings.HasSuffix(host, documentHostSuffix) {
		return "", false
	}
	middle := host[len(documentHostPrefix) : len(host)-len(documentHostSuffix)]
	if len(middle) != documentHostHex {
		return "", false
	}
	for i := 0; i < len(middle); i++ {
		c := middle[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", false
		}
	}
	return host, true
}

// DocumentAsset reports whether rel may name a file inside an HTML
// document's folder: relative, no "..", no segment starting with ".",
// the first segment not "_ns" (the listener's own prefix), no backslash.
func DocumentAsset(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") ||
		strings.HasPrefix(rel, "~") || strings.Contains(rel, "\\") {
		return false
	}
	if len(rel) >= 2 && rel[1] == ':' &&
		(rel[0] >= 'A' && rel[0] <= 'Z' || rel[0] >= 'a' && rel[0] <= 'z') {
		return false
	}
	segs := strings.Split(rel, "/")
	if segs[0] == "_ns" {
		return false
	}
	for _, s := range segs {
		if s == "" || strings.HasPrefix(s, ".") {
			return false
		}
	}
	return true
}

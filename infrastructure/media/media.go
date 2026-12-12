// Package media holds the byte-level rules about a payload — what media type it
// is and whether it is text — so the tools that read a file and the adapters
// that send it can never disagree.
package media

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// SniffMediaType names a payload by its bytes, with the file's extension as
// the tie-breaker where the byte sniffer is blind or wrong: an Ogg container
// is audio unless the name says .ogv, an MPEG-4 audio file sniffs as video,
// and some audio containers (aac, flac without a tag) sniff as
// application/octet-stream. These are rules about the payload's bytes alone —
// no I/O — and one rule for every caller that has to know what a file is: the
// tools that read it, the channels and agent runner that carry it, and the
// wire adapters that send it to a provider, so no two paths can disagree: a
// voice note that transcribes fine must not be refused as an unreadable
// "file" one layer up.
func SniffMediaType(raw []byte, path string) string {
	t, _, _ := strings.Cut(http.DetectContentType(raw), ";")
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case t == "application/ogg":
		if ext == ".ogv" {
			return "video/ogg"
		}
		return "audio/ogg"
	case t == "video/mp4" && ext == ".m4a":
		return "audio/mp4"
	case t == "video/webm" && ext == ".weba":
		return "audio/webm"
	case t != "application/octet-stream":
		return t
	}
	switch ext {
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".flac":
		return "audio/flac"
	case ".opus", ".oga":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".mov":
		return "video/quicktime"
	}
	return t
}

// IsTextPayload reports whether a payload's bytes are words a model reads. The
// bytes decide what a name cannot: a magic number the sniffer recognizes (pdf,
// a zip container, an image) belongs to a document only a parser opens, while a
// payload it calls text is text — once the bytes themselves are valid UTF-8
// without a NUL byte. No extension is consulted: a host's mime table leaves an
// unfamiliar suffix untyped, so a list of suffixes would only rot. It reads the
// same SniffMediaType a tool reads, so one payload cannot be text here and a
// document there.
func IsTextPayload(raw []byte) bool {
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return false
	}
	return strings.HasPrefix(SniffMediaType(raw, ""), "text/")
}

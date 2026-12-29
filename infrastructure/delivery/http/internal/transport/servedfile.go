package transport

import (
	"mime"
	"net/http"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ServeFileHeaders writes the headers one of the owner's files is served
// under, and is the single rule every file route shares. An image, video,
// audio, or PDF opens in place. So does any other file whose content is
// text, always as plain text: an HTML file shows its source and never runs
// as a page of this origin. Anything else, or download, is saved instead.
// head is the start of the content, up to 512 bytes; kind is the file's own
// media type, or empty to read it off head.
func ServeFileHeaders(h http.Header, name, kind string, head []byte, download bool) {
	sniffed := http.DetectContentType(head)
	if kind == "" {
		kind = sniffed
	}
	base, _, err := mime.ParseMediaType(kind)
	if err != nil || base == "" {
		base = strings.ToLower(kind)
	} else {
		base = strings.ToLower(base)
	}
	// Text is read off the content, not the name: a .ts file is a video
	// type on Linux, and an HTML file must show its source. Only an image
	// or a PDF keeps its own type — the media rule below decides those.
	text := strings.HasPrefix(sniffed, "text/") &&
		!strings.HasPrefix(base, "image/") && base != "application/pdf"
	media := strings.HasPrefix(base, "image/") || strings.HasPrefix(base, "video/") ||
		strings.HasPrefix(base, "audio/") || base == "application/pdf"
	contentType := kind
	if text {
		contentType = "text/plain; charset=utf-8"
		if strings.HasPrefix(sniffed, "text/plain") {
			// utf-16 declarations ride the sniffed type's charset.
			contentType = sniffed
		}
	}
	disposition := "attachment"
	if !download && (text || media) {
		disposition = "inline"
	}
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	// The preview picks its viewer off the one kind rule the document
	// page shares, so a CSV previews as the same table there.
	h.Set("X-Viewer-Kind", string(dservice.ViewerFor(name, head)))
	// A served file never runs as a page of this origin (an SVG opened in
	// a tab would). The browser's PDF viewer does not work sandboxed.
	if base != "application/pdf" {
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox")
	}
	if d := mime.FormatMediaType(disposition, map[string]string{"filename": name}); d != "" {
		h.Set("Content-Disposition", d)
	} else {
		h.Set("Content-Disposition", disposition)
	}
}

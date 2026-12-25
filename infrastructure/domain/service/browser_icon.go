package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// MaxBrowserIconBytes bounds a site icon; a larger one is not shown.
const MaxBrowserIconBytes = 256 << 10

// BrowserIcon is the icon of the site a tab shows. ID names the content, so
// an address that carries it never serves another image.
type BrowserIcon struct {
	ID        string
	MediaType string
	Data      []byte
}

// NewBrowserIcon takes the bytes a site answered for its icon. The type is
// read from the bytes, never from what the site claims; false when they are
// not an image a browser shows, or too many.
func NewBrowserIcon(data []byte) (BrowserIcon, bool) {
	if len(data) == 0 || len(data) > MaxBrowserIconBytes {
		return BrowserIcon{}, false
	}
	mediaType := http.DetectContentType(data)
	if !strings.HasPrefix(mediaType, "image/") {
		text := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
		if !bytes.HasPrefix(text, []byte("<")) || !bytes.Contains(text[:min(len(text), 4096)], []byte("<svg")) || strings.HasPrefix(mediaType, "text/html") {
			return BrowserIcon{}, false
		}
		mediaType = "image/svg+xml"
	}
	sum := sha256.Sum256(data)
	return BrowserIcon{ID: hex.EncodeToString(sum[:8]), MediaType: mediaType, Data: data}, true
}

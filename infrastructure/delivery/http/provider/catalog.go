package provider

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// gzipMinBody is the smallest uncompressed catalog body worth compressing:
// below it the gzip framing costs more than it saves.
const gzipMinBody = 1024

// catalogTransport wraps the providers list read. The catalog is the
// largest JSON body the API serves and it is identical between provider
// changes, so the response carries a strong ETag over the uncompressed
// body — a matching If-None-Match answers 304 — and is gzip-compressed
// when the client accepts it and the body is large enough to pay for it.
// The handler's JSON is untouched; this is transport mechanics only, and
// it mounts on GET /api/providers alone.
func catalogTransport(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		w := &catalogWriter{ResponseWriter: c.Writer, status: http.StatusOK}
		c.Writer = w
		next(c)
		c.Writer = w.ResponseWriter
		w.serve(c)
	}
}

// catalogWriter buffers the handler's response so the ETag and the
// compression decision can be made over the finished body. Nothing
// reaches the client until serve writes it.
type catalogWriter struct {
	gin.ResponseWriter
	status  int
	written bool
	buf     bytes.Buffer
}

func (w *catalogWriter) WriteHeader(code int) {
	if code > 0 && !w.written {
		w.status = code
	}
}

// WriteHeaderNow is a no-op: headers go out once, at commit.
func (w *catalogWriter) WriteHeaderNow() {}

func (w *catalogWriter) Write(b []byte) (int, error) {
	w.written = true
	return w.buf.Write(b)
}

func (w *catalogWriter) WriteString(s string) (int, error) {
	w.written = true
	return w.buf.WriteString(s)
}

func (w *catalogWriter) Written() bool { return w.written }

func (w *catalogWriter) Status() int { return w.status }

func (w *catalogWriter) Size() int { return w.buf.Len() }

// Flush stays a no-op: a flush mid-handler would commit headers before the
// ETag and encoding are known. The list answer is never streamed.
func (w *catalogWriter) Flush() {}

// serve commits the buffered answer. Errors and empty bodies pass through
// byte-for-byte; a 200 JSON body gets the ETag, the 304 shortcut, and
// gzip when the request accepts it and the body is large enough.
func (w *catalogWriter) serve(c *gin.Context) {
	body := w.buf.Bytes()
	if w.status != http.StatusOK || len(body) == 0 {
		w.ResponseWriter.WriteHeader(w.status)
		_, _ = w.ResponseWriter.Write(body)
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	h := w.ResponseWriter.Header()
	h.Set("ETag", etag)
	h.Set("Vary", "Accept-Encoding")
	if ifNoneMatch(c.GetHeader("If-None-Match"), etag) {
		w.ResponseWriter.WriteHeader(http.StatusNotModified)
		return
	}
	out := body
	if len(body) > gzipMinBody && acceptsGzip(c.GetHeader("Accept-Encoding")) {
		var gz bytes.Buffer
		zw := gzip.NewWriter(&gz)
		_, _ = zw.Write(body)
		_ = zw.Close()
		out = gz.Bytes()
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.ResponseWriter.WriteHeader(http.StatusOK)
	_, _ = w.ResponseWriter.Write(out)
}

// acceptsGzip reports whether Accept-Encoding names gzip with a nonzero
// quality — "gzip", "br, gzip;q=0.8", and friends — while "gzip;q=0"
// refuses it.
func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		token, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(token), "gzip") {
			continue
		}
		refused := false
		for p := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && q <= 0 {
					refused = true
				}
			}
		}
		if !refused {
			return true
		}
	}
	return false
}

// ifNoneMatch answers whether an If-None-Match header names tag: a list,
// the wildcard, or the weak form a client may echo back.
func ifNoneMatch(header, tag string) bool {
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || part == tag || part == "W/"+tag {
			return true
		}
	}
	return false
}

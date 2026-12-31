// Package document serves one opened file to its capability host — the
// loopback listener every d-<hex>.localhost address lands on. It parses,
// calls the application, and renders; every rule about what a document
// is lives in the domain and the use case.
package document

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the document use case. *appbrowser.App satisfies it.
type Service interface {
	// Document proves the host label names a live capability and
	// answers what it covers.
	Document(ctx context.Context, label string) (appbrowser.Document, error)
	// SetDocumentDirty marks the capability's document as carrying — or
	// no longer carrying — unsaved edits.
	SetDocumentDirty(label string, dirty bool)
	// DocumentFile resolves the label to the file's handle.
	DocumentFile(ctx context.Context, label string) (appbrowser.DocumentOps, error)
}

// endedText is the one answer a dead capability gives — a plain-text
// 404 a browser shows as a page, not a problem body.
const endedText = "This file view has ended. Open the file again."

// shellCSP is the viewer shell's policy: its own origin only, inline
// styles for the vendored build, and nothing that reaches outside.
const shellCSP = "default-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"script-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; " +
	"frame-src 'self'; connect-src 'self'; font-src 'self' data:"

// liveJS is the script every HTML response gets: it carries the
// version the page was served with, reloads when the stream's first
// event names a different one — the file moved between serve and
// subscribe — and on every later change keeps the scroll position and
// reloads, so an edited file refreshes the page the owner watches.
const liveJS = `(() => {
	const KEY = "ns-document-scroll";
	const SERVED = %s;
	try {
		const saved = sessionStorage.getItem(KEY);
		if (saved) {
			sessionStorage.removeItem(KEY);
			const at = saved.split(",").map(Number);
			if (at.length === 2 && at.every(Number.isFinite)) {
				addEventListener("load", () => scrollTo(at[0], at[1]), { once: true });
			}
		}
	} catch {}
	const events = new EventSource("/_ns/events");
	let first = true;
	events.addEventListener("change", (e) => {
		let v = "";
		try {
			v = JSON.parse(e.data)?.version || "";
		} catch {}
		if (first) {
			first = false;
			if (!SERVED || v === SERVED) return;
		}
		try {
			sessionStorage.setItem(KEY, scrollX + "," + scrollY);
		} catch {}
		location.reload();
	});
})();
`

// liveTag is the script tag appended to every text/html response; the
// version it carries is the one the page was served with.
func liveTag(version string) string {
	return `<script src="/_ns/live.js?v=` + url.QueryEscape(version) + `"></script>`
}

// seenAssetCap bounds how many folder assets one capability's version
// tracks — a page's own folder stays small; past it the version simply
// stops growing.
const seenAssetCap = 200

type ctxKey struct{}

type docCtx struct {
	doc   appbrowser.Document
	label string
}

// New returns the handler for one capability host: svc proves liveness
// and reaches the files, assets is the embedded web bundle the viewer
// shell and its scripts come from. Stop ends its event streams so the
// server's Shutdown does not wait on them.
func New(svc Service, assets fs.FS) *handler {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	h := &handler{
		svc: svc, assets: assets,
		seen:    map[string]map[string]bool{},
		stopCtx: stopCtx, stopCancel: stopCancel,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_ns/meta", h.meta)
	mux.HandleFunc("GET /_ns/file", h.file)
	mux.HandleFunc("GET /_ns/text", h.text)
	mux.HandleFunc("PUT /_ns/text", h.putText)
	mux.HandleFunc("POST /_ns/dirty", h.dirty)
	mux.HandleFunc("GET /_ns/events", h.events)
	mux.HandleFunc("GET /_ns/live.js", h.liveJS)
	mux.HandleFunc("GET /_ns/app/", h.appAsset)
	mux.HandleFunc("GET /vendor/", h.vendorAsset)
	mux.HandleFunc("GET /", h.root)
	h.mux = mux
	return h
}

// Handler is the document listener's handler; Stop ends its streams.
type Handler = handler

type handler struct {
	svc    Service
	assets fs.FS
	mux    *http.ServeMux
	// seen tracks the folder assets each capability has served — the
	// html version's second half. stopCtx ends the event streams.
	seenMu     sync.Mutex
	seen       map[string]map[string]bool
	stopCtx    context.Context
	stopCancel context.CancelFunc
}

// Stop ends every open event stream; the server's Shutdown then does
// not wait on them.
func (h *handler) Stop() { h.stopCancel() }

// seeAsset records a folder asset the capability served, up to the cap.
func (h *handler) seeAsset(label, rel string) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	set := h.seen[label]
	if set == nil {
		set = map[string]bool{}
		h.seen[label] = set
	}
	if len(set) >= seenAssetCap {
		return
	}
	set[rel] = true
}

// unsee drops a dead capability's asset set.
func (h *handler) unsee(label string) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	delete(h.seen, label)
}

// assetRels lists the assets the capability served, sorted so the
// version string is deterministic.
func (h *handler) assetRels(label string) []string {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	set := h.seen[label]
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for rel := range set {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	label, ok := dservice.DocumentHostLabel(r.Host)
	if !ok {
		h.ended(w)
		return
	}
	doc, err := h.svc.Document(r.Context(), label)
	if err != nil {
		if errors.Is(err, appbrowser.ErrDocumentEnded) {
			h.unsee(label)
		}
		h.fail(w, err)
		return
	}
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		if !jsonBody(r) || r.Header.Get("Origin") != "http://"+r.Host {
			h.problem(w, http.StatusForbidden, "forbidden_origin",
				"document writes need a JSON body from the document's own page")
			return
		}
	}
	h.mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{},
		&docCtx{doc: doc, label: label})))
}

// doc returns the request's capability facts.
func doc(r *http.Request) *docCtx { return r.Context().Value(ctxKey{}).(*docCtx) }

// docFile resolves the capability's file handle, rendering the failure.
func (h *handler) docFile(w http.ResponseWriter, r *http.Request) (appbrowser.DocumentOps, bool) {
	f, err := h.svc.DocumentFile(r.Context(), doc(r).label)
	if err != nil {
		h.fail(w, err)
		return nil, false
	}
	return f, true
}

// ended writes the dead-capability answer.
func (h *handler) ended(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, endedText)
}

// fail renders an application error: the ended 404 as text, a named
// code with its own status, anything else through the shared mapping.
func (h *handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, appbrowser.ErrDocumentEnded) {
		h.ended(w)
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		h.problem(w, http.StatusNotFound, "not_found", "the file is missing, unreadable, or not a regular file")
		return
	}
	if ae := apperror.As(err); ae.Code() != "" {
		h.problem(w, ae.StatusCode(), ae.Code(), ae.Error())
		return
	}
	status, code, detail := dtransport.ClassifyError(err)
	h.problem(w, status, code, detail)
}

// problem writes the RFC 9457 body.
func (h *handler) problem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(dtransport.NewProblem(status, code, detail))
}

// jsonBody reports whether the request's Content-Type is
// application/json, parameters allowed.
func jsonBody(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "application/json"
}

// meta answers the file's facts: name, path, kind, size, the
// size-mtime version, and whether it edits.
func (h *handler) meta(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	size, mtime, err := f.Stat(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":     f.Name(),
		"path":     doc(r).doc.Path,
		"kind":     string(doc(r).doc.Kind),
		"size":     size,
		"version":  fmt.Sprintf("%d-%d", size, mtime.UnixNano()),
		"editable": doc(r).doc.Kind.Editable(),
	})
}

// file streams the bytes under the shared serving rule — media, PDF,
// and text open inline, anything else downloads; Range works through
// http.ServeContent when the reader can seek.
func (h *handler) file(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	rc, info, err := f.Open(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	defer rc.Close()
	name := f.Name()
	kind := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	var head []byte
	if seeker, canSeek := rc.(io.ReadSeeker); canSeek {
		var buf [512]byte
		n, _ := io.ReadFull(seeker, buf[:])
		head = buf[:n]
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			h.fail(w, err)
			return
		}
		transport.ServeFileHeaders(w.Header(), name, kind, head, false)
		http.ServeContent(w, r, name, info.ModTime(), seeker)
		return
	}
	// A reader that cannot seek still gives its head to the sniffer; the
	// bytes go back out in front of the rest, Range unsupported.
	var buf [512]byte
	n, _ := io.ReadFull(rc, buf[:])
	head = buf[:n]
	transport.ServeFileHeaders(w.Header(), name, kind, head, false)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(head), rc))
}

// text answers the editable body.
func (h *handler) text(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	t, err := f.ReadText(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(t)
}

// putText saves the editable body — over the file under its revision,
// or beside it as a "copy" when the body's copy is true.
func (h *handler) putText(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	var body struct {
		Text     string `json:"text"`
		Revision string `json:"revision"`
		Copy     bool   `json:"copy"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, transport.TextBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			h.problem(w, http.StatusRequestEntityTooLarge, "input_too_large", "request body exceeds 8 MiB")
			return
		}
		h.problem(w, http.StatusBadRequest, "invalid_argument", "the body is not a JSON text save")
		return
	}
	out, err := f.WriteText(r.Context(), body.Text, body.Revision, body.Copy)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// dirty marks the document as carrying unsaved edits — or clear once
// they are saved.
func (h *handler) dirty(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dirty bool `json:"dirty"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.problem(w, http.StatusBadRequest, "invalid_argument", "the body is not a JSON dirty mark")
		return
	}
	h.svc.SetDocumentDirty(doc(r).label, body.Dirty)
	w.WriteHeader(http.StatusNoContent)
}

// version is the document's change token: the file's size-mtime, and
// for an HTML document the size-mtime of every folder asset the
// capability has served — a CSS-only edit moves it too.
func (h *handler) version(ctx context.Context, f appbrowser.DocumentOps, label string, kind dservice.ViewerKind) (string, error) {
	size, mtime, err := f.Stat(ctx)
	if err != nil {
		return "", err
	}
	v := fmt.Sprintf("%d-%d", size, mtime.UnixNano())
	if kind != dservice.ViewerHTML {
		return v, nil
	}
	rels := h.assetRels(label)
	if len(rels) == 0 {
		return v, nil
	}
	stats, err := f.StatAssets(ctx, rels)
	if err != nil {
		return v, nil
	}
	for _, s := range stats {
		v += fmt.Sprintf("|%s:%d-%d", s.Rel, s.Size, s.Mtime.UnixNano())
	}
	return v, nil
}

// events is the change stream: the current version on connect, a change
// event once a new version held for two sightings 400 ms apart, and gone
// when the file disappears — the watch never ends on it, so a rewrite by
// rename keeps streaming. A file that returns after gone always reports
// a change, even at the version last held: the client forgot it.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		h.problem(w, http.StatusInternalServerError, "internal", "the response cannot stream")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Connection", "keep-alive")
	send := func(event, data string) {
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		flusher.Flush()
	}
	stat := func() (string, error) {
		return h.version(r.Context(), f, doc(r).label, doc(r).doc.Kind)
	}
	last, _ := stat()
	if last != "" {
		send("change", fmt.Sprintf(`{"version":%q}`, last))
	}
	var pending string
	var pendingAt time.Time
	goneSent := false
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.stopCtx.Done():
			return
		case <-ticker.C:
		}
		v, err := stat()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && !goneSent {
				send("gone", "{}")
				goneSent = true
			}
			pending = ""
			continue
		}
		back := goneSent
		goneSent = false
		if back {
			// The file is back after gone: report it at once — the
			// client forgot the version it held, so even the same
			// stat is news.
			send("change", fmt.Sprintf(`{"version":%q}`, v))
			last, pending = v, ""
			continue
		}
		if v == last {
			pending = ""
			continue
		}
		if pending == v && time.Since(pendingAt) >= 400*time.Millisecond {
			send("change", fmt.Sprintf(`{"version":%q}`, v))
			last, pending = v, ""
			continue
		}
		if pending != v {
			pending, pendingAt = v, time.Now()
		}
	}
}

// liveJS serves the reload script every HTML response references; the
// ?v= query carries the version that response was served with.
func (h *handler) liveJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	fmt.Fprintf(w, liveJS, strconv.Quote(r.URL.Query().Get("v")))
}

// vendorAsset serves the vendored libraries at their app paths: the
// viewer shell's modules import /vendor/... absolutely, and those
// specifiers must resolve on this origin too. An HTML document's own
// vendor/ folder wins — the embedded bundle is only the fallback, so a
// page's vendored files are never shadowed.
func (h *handler) vendorAsset(w http.ResponseWriter, r *http.Request) {
	rel := "vendor/" + strings.TrimPrefix(r.URL.Path, "/vendor/")
	if doc(r).doc.Kind == dservice.ViewerHTML && dservice.DocumentAsset(rel) {
		if f, err := h.svc.DocumentFile(r.Context(), doc(r).label); err == nil {
			if a, err := f.OpenAsset(r.Context(), rel); err == nil {
				defer a.Close()
				h.seeAsset(doc(r).label, rel)
				serveAsset(w, a, a.Info, path.Base(rel), "")
				return
			}
		}
	}
	h.assetUnder(w, r, rel)
}

// appAsset serves one embedded web asset to the viewer shell.
func (h *handler) appAsset(w http.ResponseWriter, r *http.Request) {
	h.assetUnder(w, r, strings.TrimPrefix(r.URL.Path, "/_ns/app/"))
}

// assetUnder serves one embedded asset by its web/-relative name.
func (h *handler) assetUnder(w http.ResponseWriter, r *http.Request, rel string) {
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "\\") {
		h.problem(w, http.StatusNotFound, "not_found", "no such asset")
		return
	}
	f, err := h.assets.Open(clean)
	if err != nil {
		h.problem(w, http.StatusNotFound, "not_found", "no such asset")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		h.problem(w, http.StatusNotFound, "not_found", "no such asset")
		return
	}
	serveAsset(w, f, info, clean, "")
}

// root routes on the viewer kind: HTML gets its folder, every other
// kind the viewer shell at "/" alone — any other path is a 404.
func (h *handler) root(w http.ResponseWriter, r *http.Request) {
	if doc(r).doc.Kind == dservice.ViewerHTML {
		h.html(w, r)
		return
	}
	if r.URL.Path != "/" {
		h.problem(w, http.StatusNotFound, "not_found", "no such page")
		return
	}
	h.shell(w, r)
}

// shell answers the viewer page for the non-HTML kinds.
func (h *handler) shell(w http.ResponseWriter, r *http.Request) {
	f, err := h.assets.Open("document.html")
	if err != nil {
		h.problem(w, http.StatusNotFound, "not_found", "the viewer is not installed")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", shellCSP)
	_, _ = io.Copy(w, f)
}

// html serves an HTML document's folder: "/" redirects to the file's
// name, "/<name>" is the file itself under OpenFile's rules, and any
// other path is a confined folder asset — ".." and dot segments never
// reach the session.
func (h *handler) html(w http.ResponseWriter, r *http.Request) {
	f, ok := h.docFile(w, r)
	if !ok {
		return
	}
	p := r.URL.Path
	if p == "/" || p == "" {
		http.Redirect(w, r, "/"+url.PathEscape(f.Name()), http.StatusFound)
		return
	}
	if p == "/"+f.Name() {
		h.serveHTMLFile(w, r, f)
		return
	}
	rel := strings.TrimPrefix(p, "/")
	if !dservice.DocumentAsset(rel) {
		h.problem(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	a, err := f.OpenAsset(r.Context(), rel)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer a.Close()
	h.seeAsset(doc(r).label, rel)
	// A folder HTML page gets the same live script as the document
	// itself, carrying the version it was served with.
	tag := ""
	if ext := strings.ToLower(path.Ext(rel)); ext == ".html" || ext == ".htm" {
		if v, verr := h.version(r.Context(), f, doc(r).label, doc(r).doc.Kind); verr == nil {
			tag = liveTag(v)
		}
	}
	serveAsset(w, a, a.Info, path.Base(rel), tag)
}

// serveHTMLFile streams the document's own HTML — OpenFile's rules, so
// a link out of the folder still serves — with the live script appended.
func (h *handler) serveHTMLFile(w http.ResponseWriter, r *http.Request, f appbrowser.DocumentOps) {
	rc, info, err := f.Open(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	defer rc.Close()
	v, err := h.version(r.Context(), f, doc(r).label, doc(r).doc.Kind)
	if err != nil {
		h.fail(w, err)
		return
	}
	tag := liveTag(v)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size()+int64(len(tag)), 10))
	_, _ = io.Copy(w, rc)
	_, _ = io.WriteString(w, tag)
}

// assetTypes pins the media types the extension table and the sniffer
// can miss — module scripts need a JavaScript type to run.
var assetTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".svg":   "image/svg+xml",
	".wasm":  "application/wasm",
	".json":  "application/json",
	".map":   "application/json",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// serveAsset writes one folder asset or app asset: content type by
// extension (sniffed when the extension says nothing), nosniff, and —
// for live, the document's own HTML — the reload script tag appended.
// tag is empty for every non-HTML response.
func serveAsset(w http.ResponseWriter, body io.Reader, info fs.FileInfo, name, tag string) {
	ext := strings.ToLower(path.Ext(name))
	ct := assetTypes[ext]
	if ct == "" {
		ct = mime.TypeByExtension(ext)
	}
	var head []byte
	if ct == "" {
		var buf [512]byte
		n, _ := io.ReadFull(body, buf[:])
		head = buf[:n]
		ct = http.DetectContentType(head)
		body = io.MultiReader(bytes.NewReader(head), body)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if tag != "" && strings.HasPrefix(ct, "text/html") {
		_, _ = io.Copy(w, body)
		_, _ = io.WriteString(w, tag)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, _ = io.Copy(w, body)
}

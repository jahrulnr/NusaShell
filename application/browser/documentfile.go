package appbrowser

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DocumentOps is the file side a document listener drives: the file's
// name, its stat version, byte reads, the editable text save, and HTML
// folder assets. *DocumentFile satisfies it.
type DocumentOps interface {
	Name() string
	Stat(ctx context.Context) (size int64, mtime time.Time, err error)
	Open(ctx context.Context) (io.ReadCloser, fs.FileInfo, error)
	ReadText(ctx context.Context) (DocumentText, error)
	WriteText(ctx context.Context, text, revision string, asCopy bool) (DocumentWrite, error)
	OpenAsset(ctx context.Context, rel string) (*DocumentAssetStream, error)
	// StatAssets reports size and mtime for the folder siblings rels
	// names, in one anchored session — the live version's asset half.
	// A rel that does not stat is omitted, so its absence changes the
	// version like any other edit.
	StatAssets(ctx context.Context, rels []string) ([]AssetStat, error)
}

// AssetStat is one folder sibling's version facts.
type AssetStat struct {
	Rel   string
	Size  int64
	Mtime time.Time
}

// DocumentFile is the document listener's handle on one capability's
// file: stat, byte reads, editable text, and HTML folder assets. The
// listener proves liveness through Document first; this resolves the
// same label to the capability's file facts — it does not re-check
// tabs.
type DocumentFile struct {
	Document
	d   *documentCaps
	cap *documentCap
}

// DocumentFile resolves label to its file handle; an unknown label is
// the same 404 Document answers.
func (a *App) DocumentFile(ctx context.Context, label string) (DocumentOps, error) {
	canon, ok := dservice.DocumentHostLabel(label)
	if !ok {
		return nil, documentEnded()
	}
	d := a.docs()
	a.docMu.Lock()
	var c *documentCap
	if d != nil {
		c = d.byLabel[canon]
	}
	a.docMu.Unlock()
	if c == nil {
		return nil, documentEnded()
	}
	return &DocumentFile{
		Document: Document{
			ConversationID: c.convID, Path: c.path,
			Machine: c.machine, Kind: c.kind,
		},
		d: d, cap: c,
	}, nil
}

// Name is the file's base name — the HTML address's last segment and
// the name meta and errors report.
func (f *DocumentFile) Name() string { return f.cap.name }

// Stat reports the file's size and modification time — the version the
// listener's meta and events read. The open follows OpenFile's rules,
// so a link out of the folder still stats.
func (f *DocumentFile) Stat(ctx context.Context) (size int64, mtime time.Time, err error) {
	rc, info, _, err := f.d.files.Open(ctx, f.cap.convID, f.cap.path)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer rc.Close()
	return info.Size(), info.ModTime(), nil
}

// Open streams the file's bytes under OpenFile's rules — links work.
func (f *DocumentFile) Open(ctx context.Context) (io.ReadCloser, fs.FileInfo, error) {
	rc, info, _, err := f.d.files.Open(ctx, f.cap.convID, f.cap.path)
	if err != nil {
		return nil, nil, err
	}
	return rc, info, nil
}

// DocumentText is the editable body's read: its text and the revision
// a save names.
type DocumentText struct {
	Text     string `json:"text"`
	Revision string `json:"revision"`
}

// ReadText reads the editable body — the same 1 MiB cap and not_text
// rule /api/fs/text enforces, decided once in the domain.
func (f *DocumentFile) ReadText(ctx context.Context) (DocumentText, error) {
	rc, info, err := f.Open(ctx)
	if err != nil {
		return DocumentText{}, err
	}
	defer rc.Close()
	if !info.Mode().IsRegular() {
		return DocumentText{}, documentNotText(f.cap.name)
	}
	if info.Size() > dservice.TextMaxBytes {
		return DocumentText{}, apperror.New(http.StatusRequestEntityTooLarge, "file is larger than 1 MiB", nil)
	}
	data, err := io.ReadAll(io.LimitReader(rc, dservice.TextMaxBytes+1))
	if err != nil {
		return DocumentText{}, err
	}
	if len(data) > dservice.TextMaxBytes {
		return DocumentText{}, apperror.New(http.StatusRequestEntityTooLarge, "file is larger than 1 MiB", nil)
	}
	if !dservice.TextBytes(data) {
		return DocumentText{}, documentNotText(f.cap.name)
	}
	return DocumentText{Text: string(data), Revision: dservice.Revision(data)}, nil
}

// DocumentWrite is a save's answer: the new revision, and the path when
// the save went to a "copy" sibling instead of the file itself.
type DocumentWrite struct {
	Path     string `json:"path,omitempty"`
	Revision string `json:"revision"`
}

// WriteText saves text over the file — or beside it as "<stem> copy.ext"
// when asCopy — under the revision the client read. Reads go through
// OpenFile's rules; the write rides the confined session of the file's
// folder, so a link leaving it is refused.
func (f *DocumentFile) WriteText(ctx context.Context, text, revision string, asCopy bool) (DocumentWrite, error) {
	if !f.cap.kind.Editable() {
		return DocumentWrite{}, apperror.NewCoded(http.StatusForbidden, "not_editable",
			"this file cannot be edited here", nil)
	}
	if len(text) > dservice.TextMaxBytes {
		return DocumentWrite{}, apperror.New(http.StatusRequestEntityTooLarge, "text is larger than 1 MiB", nil)
	}
	data := []byte(text)
	if !dservice.TextBytes(data) {
		return DocumentWrite{}, documentNotText(f.cap.name)
	}
	if !asCopy {
		changed, err := f.fileChanged(ctx, revision)
		if err != nil {
			return DocumentWrite{}, err
		}
		if changed {
			return DocumentWrite{}, documentFileChanged(f.cap.name)
		}
	}
	sess, rel, err := f.d.files.Anchor(ctx, f.cap.convID, f.cap.path)
	if err != nil {
		return DocumentWrite{}, err
	}
	defer sess.Close()
	if asCopy {
		return f.writeCopy(sess, rel, data)
	}
	if err := sess.WriteFile(rel, data, 0o666); err != nil {
		return DocumentWrite{}, documentWriteErr(err)
	}
	return DocumentWrite{Revision: dservice.Revision(data)}, nil
}

// fileChanged reports whether the file's current bytes no longer hash
// to revision — a file already past the text cap cannot be verified, so
// it is changed from the stat alone.
func (f *DocumentFile) fileChanged(ctx context.Context, revision string) (bool, error) {
	rc, info, err := f.Open(ctx)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	if info.Size() > dservice.TextMaxBytes {
		return true, nil
	}
	current, err := io.ReadAll(io.LimitReader(rc, dservice.TextMaxBytes+1))
	if err != nil {
		return false, err
	}
	if len(current) > dservice.TextMaxBytes {
		return true, nil
	}
	return dservice.Revision(current) != revision, nil
}

// writeCopy saves beside the file under the first free "copy" name —
// "<stem> copy.<ext>", then "<stem> copy 2.<ext>" — never overwriting.
func (f *DocumentFile) writeCopy(sess drepo.WorkspaceSession, rel string, data []byte) (DocumentWrite, error) {
	// rel is the file's name inside the anchored folder — its base name
	// in practice; the folder part is kept so a deeper anchor still
	// lands the copy beside the file.
	dir := ""
	if slash := strings.LastIndexAny(rel, "/\\"); slash >= 0 {
		dir = rel[:slash+1]
	}
	for n := 1; n <= 10000; n++ {
		candRel := dir + documentCopyName(f.cap.name, n)
		_, err := sess.Stat(candRel)
		switch {
		case err == nil:
			continue
		case errors.Is(err, drepo.ErrPathEscapes):
			continue // a link that leaves — the name is unusable, try the next
		case errors.Is(err, fs.ErrNotExist):
		default:
			return DocumentWrite{}, err
		}
		if err := sess.WriteFile(candRel, data, 0o666); err != nil {
			return DocumentWrite{}, documentWriteErr(err)
		}
		return DocumentWrite{
			Path:     documentJoin(documentDir(f.cap.path), candRel),
			Revision: dservice.Revision(data),
		}, nil
	}
	return DocumentWrite{}, apperror.New(http.StatusConflict, "no free copy name", nil)
}

// DocumentAssetStream is an opened HTML folder sibling: the bytes plus
// the session they stream through — Close releases both.
type DocumentAssetStream struct {
	io.ReadCloser
	Info fs.FileInfo
	sess drepo.WorkspaceSession
}

// Close closes the bytes, then the session they borrowed.
func (s *DocumentAssetStream) Close() error {
	err := s.ReadCloser.Close()
	if s.sess != nil {
		_ = s.sess.Close()
	}
	return err
}

// OpenAsset opens a folder sibling for an HTML document, confined to
// the file's directory — a link leaving it is refused, and the listener
// renders that as the asset's 404.
func (f *DocumentFile) OpenAsset(ctx context.Context, rel string) (*DocumentAssetStream, error) {
	sess, _, err := f.d.files.Anchor(ctx, f.cap.convID, f.cap.path)
	if err != nil {
		return nil, err
	}
	rc, info, err := sess.OpenRegular(rel)
	if err != nil {
		_ = sess.Close()
		if errors.Is(err, drepo.ErrLiveDatabase) {
			return nil, apperror.NewCoded(http.StatusConflict, "live_database_file", drepo.ErrLiveDatabase.Error(), err)
		}
		return nil, apperror.New(http.StatusNotFound, "the file is missing, unreadable, or not a regular file", err)
	}
	return &DocumentAssetStream{ReadCloser: rc, Info: info, sess: sess}, nil
}

// StatAssets stats the named folder siblings through one anchored
// session — cheaper than opening each for the events version's poll.
func (f *DocumentFile) StatAssets(ctx context.Context, rels []string) ([]AssetStat, error) {
	if len(rels) == 0 {
		return nil, nil
	}
	sess, _, err := f.d.files.Anchor(ctx, f.cap.convID, f.cap.path)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	out := make([]AssetStat, 0, len(rels))
	for _, rel := range rels {
		info, err := sess.Stat(rel)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, AssetStat{Rel: rel, Size: info.Size(), Mtime: info.ModTime()})
	}
	return out, nil
}

// documentCopyName is the n-th save-as-copy name for name: "<stem>
// copy.<ext>", then "<stem> copy 2.<ext>" and up. A leading-dot name
// has no extension to keep.
func documentCopyName(name string, n int) string {
	stem, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		stem, ext = name[:i], name[i:]
	}
	if n <= 1 {
		return stem + " copy" + ext
	}
	return stem + " copy " + strconv.Itoa(n) + ext
}

// documentJoin joins a folder and a child on the path's own separator.
func documentJoin(dir, name string) string {
	if dir == "" {
		return name
	}
	if strings.HasSuffix(dir, "/") || strings.HasSuffix(dir, "\\") {
		return dir + name
	}
	sep := "/"
	if i := strings.LastIndexAny(dir, "/\\"); i >= 0 && dir[i] == '\\' {
		sep = "\\"
	}
	return dir + sep + name
}

// documentWriteErr maps a confined write's escape refusal onto the
// contract's link_leaves_folder answer.
func documentWriteErr(err error) error {
	if errors.Is(err, drepo.ErrPathEscapes) {
		return apperror.NewCoded(http.StatusForbidden, "link_leaves_folder",
			"This file is a link that leaves its folder, so it cannot be saved here.", err)
	}
	return err
}

// documentFileChanged is the revision-mismatch answer — the same code
// and text filemanager's text save gives.
func documentFileChanged(name string) error {
	return apperror.NewCoded(http.StatusConflict, "file_changed",
		"the file changed since it was read: "+name, nil)
}

// documentNotText is the not-a-text-file answer, shared with
// filemanager's text route.
func documentNotText(name string) error {
	return apperror.NewCoded(http.StatusBadRequest, "not_text",
		"not a text file: "+name, nil)
}

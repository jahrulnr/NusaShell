package conversation

import (
	"context"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// WorkspaceSurface is what the composer and the side pane read about the
// folders a room works in. *appconversation.ConversationApp satisfies it.
type WorkspaceSurface interface {
	Roots(ctx context.Context, p appconversation.Place) (drepo.Workspace, []string, error)
	ReferenceCandidates(ctx context.Context, p appconversation.Place, query string, kinds []string) ([]appconversation.ReferenceCandidate, bool, error)
	OpenFile(ctx context.Context, p appconversation.Place, path string) (io.ReadCloser, fs.FileInfo, string, error)
	ResolveLinkedPath(ctx context.Context, p appconversation.Place, path string) (appconversation.LinkedPath, error)
	LinkFrom(ctx context.Context, p appconversation.Place, from, path string) (string, error)
}

type workspace struct{ svc WorkspaceSurface }

func registerWorkspace(api *gin.RouterGroup, svc WorkspaceSurface) {
	w := &workspace{svc: svc}
	api.GET("/references", w.references)
	api.GET("/roots", w.roots)
	api.GET("/files", w.file)
	api.GET("/conversations/:id/files", w.file)
}

func (w *workspace) references(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	items, truncated, err := w.svc.ReferenceCandidates(c.Request.Context(), p, c.Query("q"), referenceKinds(c.Query("kinds")))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if items == nil {
		items = []appconversation.ReferenceCandidate{}
	}
	c.JSON(200, gin.H{"items": items, "truncated": truncated})
}

// referenceKinds decodes the kinds= filter — a comma-separated list of
// candidate kind names; an empty value is the omitted default. Whether a
// name is known is the application's call, not the transport's.
func referenceKinds(raw string) []string {
	var out []string
	for k := range strings.SplitSeq(raw, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

func (w *workspace) roots(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	_, roots, err := w.svc.Roots(c.Request.Context(), p)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if roots == nil {
		roots = []string{}
	}
	c.JSON(200, gin.H{"roots": roots})
}

// localPath — the file: / ~ / %VAR% expansion a linked file needs — lives
// in localfile.go, next to the helper every surface now shares.

// file streams a linked file under the shared serving rule: media, PDF,
// and text open inline, anything else — or download=1 — downloads. Range
// requests work, so a preview can read just the head of a large file.
func (w *workspace) file(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	if id := c.Param("id"); id != "" {
		if err := valueobject.ValidID(id); err != nil {
			transport.RespondError(c, apperror.New(400, "invalid conversation id", err))
			return
		}
		p = appconversation.Place{ConversationID: id}
	}
	path, err := localPath(c.Query("path"))
	if err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), err))
		return
	}
	// from names the document a link is written in: a relative path then
	// resolves from that document's folder instead of the place's primary
	// folder. The answer is absolute, so the resolve/open branches below
	// see a path that ignores it.
	if from := c.Query("from"); from != "" {
		from, err = localPath(from)
		if err != nil {
			transport.RespondError(c, apperror.New(400, err.Error(), err))
			return
		}
		path, err = w.svc.LinkFrom(c.Request.Context(), p, from, path)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
	}
	// resolve=1 asks what the path is instead of streaming it: a file the
	// preview serves, or a folder inside the place's roots the Files tab
	// can list. Everything else keeps the file answer's own errors.
	if c.Query("resolve") == "1" {
		lp, err := w.svc.ResolveLinkedPath(c.Request.Context(), p, path)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, lp)
		return
	}
	rc, info, path, err := w.svc.OpenFile(c.Request.Context(), p, path)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	defer rc.Close()
	name := filepath.Base(path)
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	seeker, canSeek := rc.(io.ReadSeeker)
	var head []byte
	if canSeek {
		var buf [512]byte
		n, _ := io.ReadFull(seeker, buf[:])
		head = buf[:n]
		if _, err := seeker.Seek(0, io.SeekStart); err != nil {
			transport.RespondError(c, err)
			return
		}
	} else {
		// A reader that cannot seek gives no head to sniff, and a nil
		// head reads as text — a byte the sniffer cannot mistake keeps
		// the extension's own verdict: media opens, the rest downloads.
		head = []byte{0}
	}
	transport.ServeFileHeaders(c.Writer.Header(), name, kind, head, c.Query("download") == "1")
	h := c.Writer.Header()
	h.Set("Cache-Control", "no-cache")
	if canSeek {
		http.ServeContent(c.Writer, c.Request, name, info.ModTime(), seeker)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, _ = io.Copy(c.Writer, rc)
}

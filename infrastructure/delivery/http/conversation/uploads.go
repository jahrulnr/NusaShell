package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Uploader keeps files the owner attaches before sending and serves them
// back for preview.
// *appconversation.ConversationApp satisfies it.
type Uploader interface {
	Upload(ctx context.Context, name, mediaType string, data []byte) (appconversation.Upload, error)
	UploadFromFile(ctx context.Context, p appconversation.Place, path string) (appconversation.Upload, error)
	ReadPreviewUpload(ctx context.Context, id string) (data []byte, name string, mediaType string, err error)
}

// upload takes one multipart "file", or a JSON {path} naming a file in the
// place's folders, and answers 201 with its id.
func upload(svc Uploader) gin.HandlerFunc {
	return func(c *gin.Context) {
		if mt, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); mt == "application/json" {
			uploadPath(svc, c)
			return
		}
		const slack = 1 << 20 // multipart framing around the file
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, appconversation.MaxUpload+slack)
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
				transport.RespondError(c, apperror.New(413, "the file is larger than 25 MB", err))
				return
			}
			transport.RespondError(c, apperror.New(400, "send one file in the \"file\" field", err))
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, appconversation.MaxUpload+1))
		if err != nil {
			transport.RespondError(c, apperror.New(400, "could not read the file", err))
			return
		}
		up, err := svc.Upload(c.Request.Context(), header.Filename, header.Header.Get("Content-Type"), data)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"upload": up})
	}
}

// uploadPath keeps the file a JSON {path} names. The place says which folders
// a relative path resolves in; the transport decoder bounds the body.
func uploadPath(svc Uploader, c *gin.Context) {
	var body struct {
		Path string `json:"path"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	up, err := svc.UploadFromFile(c.Request.Context(), p, body.Path)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"upload": up})
}

// uploadPreview serves one stored upload by id — the request never names
// a path — with the same headers and range behavior every owner file
// preview gets.
func uploadPreview(svc Uploader) gin.HandlerFunc {
	return func(c *gin.Context) {
		data, name, mediaType, err := svc.ReadPreviewUpload(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		head := data
		if len(head) > 512 {
			head = head[:512]
		}
		transport.ServeFileHeaders(c.Writer.Header(), name, mediaType, head, c.Query("download") == "1")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		// The verified bytes' digest is the ETag: stable across requests,
		// and ServeContent's If-Range check compares it strongly. A zero
		// modtime keeps Last-Modified — and date-based conditionals — out.
		sum := sha256.Sum256(data)
		c.Writer.Header().Set("Etag", `"`+hex.EncodeToString(sum[:])+`"`)
		http.ServeContent(c.Writer, c.Request, name, time.Time{}, bytes.NewReader(data))
	}
}

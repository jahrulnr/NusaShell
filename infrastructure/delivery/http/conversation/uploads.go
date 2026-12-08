package conversation

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Uploader keeps files the owner attaches before sending.
// *appconversation.ConversationApp satisfies it.
type Uploader interface {
	Upload(ctx context.Context, name, mediaType string, data []byte) (appconversation.Upload, error)
	UploadFromFile(ctx context.Context, p appconversation.Place, path string) (appconversation.Upload, error)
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

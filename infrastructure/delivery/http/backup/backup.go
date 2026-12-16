// Package backup is the WebUI backup boundary: the preflight read that
// sizes a selection, the job start and progress poll, the archive
// download, and the discard. A failed or refused job is data (the error
// field or a problem code), not a hidden state; the password never
// appears in any response.
package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Service is the backup use case. *appbackup.App satisfies it.
type Service interface {
	Preflight(ctx context.Context, cats []valueobject.BackupCategory) (appbackup.Preflight, error)
	Start(req appbackup.Request) (appbackup.Progress, error)
	Progress() appbackup.Progress
	Open() (*appbackup.Download, error)
	Discard()
}

// Deps wires the use case; a nil Service leaves the routes unregistered.
type Deps struct {
	Backup Service
}

// Register mounts this boundary's routes under /api.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Backup == nil {
		return
	}
	s := &server{backup: d.Backup}
	api.GET("/backup/preflight", s.preflight)
	api.POST("/backup", s.start)
	api.GET("/backup", s.progress)
	api.GET("/backup/download", s.download)
	api.DELETE("/backup", s.discard)
}

type server struct{ backup Service }

type categorySizeDTO struct {
	Category string `json:"category"`
	Size     int64  `json:"size"`
	Units    int    `json:"units"`
}

type busyThreadDTO struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	Running        bool   `json:"running"`
	Queued         bool   `json:"queued"`
}

type preflightDTO struct {
	Categories          []categorySizeDTO `json:"categories"`
	Whole               bool              `json:"whole"`
	IncludesCredentials bool              `json:"includesCredentials"`
	BusyThreads         []busyThreadDTO   `json:"busyThreads"`
}

type progressDTO struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Phase      string     `json:"phase"`
	UnitsDone  int        `json:"unitsDone"`
	UnitsTotal int        `json:"unitsTotal"`
	BytesDone  int64      `json:"bytesDone"`
	BytesTotal int64      `json:"bytesTotal"`
	Current    string     `json:"current"`
	Sealed     bool       `json:"sealed"`
	FileName   string     `json:"fileName"`
	FileSize   int64      `json:"fileSize"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	Skipped    int        `json:"skipped"`
	Error      string     `json:"error"`
}

type startRequest struct {
	Categories []string `json:"categories"`
	Password   string   `json:"password"`
}

func projectPreflight(p appbackup.Preflight) preflightDTO {
	dto := preflightDTO{
		Whole:               p.Whole,
		IncludesCredentials: p.IncludesCredentials,
		BusyThreads:         make([]busyThreadDTO, 0, len(p.BusyThreads)),
	}
	for _, c := range p.Categories {
		dto.Categories = append(dto.Categories, categorySizeDTO{
			Category: string(c.Category), Size: c.Size, Units: c.Units,
		})
	}
	for _, b := range p.BusyThreads {
		dto.BusyThreads = append(dto.BusyThreads, busyThreadDTO{
			ConversationID: b.ConversationID, Title: b.Title,
			Running: b.Running, Queued: b.Queued,
		})
	}
	return dto
}

func projectProgress(p appbackup.Progress) progressDTO {
	dto := progressDTO{
		ID: p.ID, State: string(p.State), Phase: string(p.Phase),
		UnitsDone: p.UnitsDone, UnitsTotal: p.UnitsTotal,
		BytesDone: p.BytesDone, BytesTotal: p.BytesTotal,
		Current: p.Current, Sealed: p.Sealed,
		FileName: p.FileName, FileSize: p.FileSize,
		Skipped: p.Skipped, Error: p.Error,
	}
	if !p.ExpiresAt.IsZero() {
		at := p.ExpiresAt.UTC()
		dto.ExpiresAt = &at
	}
	return dto
}

// preflight reads ?categories=a,b,c — empty or missing is the
// no-categories problem, an unknown name invalid_argument.
func (s *server) preflight(c *gin.Context) {
	raw := c.Query("categories")
	if raw == "" {
		transport.WriteProblem(c, http.StatusBadRequest, "backup_no_categories", "choose at least one category")
		return
	}
	var cats []valueobject.BackupCategory
	for name := range strings.SplitSeq(raw, ",") {
		name = strings.TrimSpace(name)
		cat, ok := valueobject.ParseBackupCategory(name)
		if !ok {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "unknown backup category "+strconv.Quote(name))
			return
		}
		cats = append(cats, cat)
	}
	p, err := s.backup.Preflight(c.Request.Context(), cats)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, projectPreflight(p))
}

// start begins the job and answers 202 with its first state.
func (s *server) start(c *gin.Context) {
	var req startRequest
	if !transport.DecodeJSON(c, &req) {
		return
	}
	cats := make([]valueobject.BackupCategory, 0, len(req.Categories))
	for _, name := range req.Categories {
		cat, ok := valueobject.ParseBackupCategory(name)
		if !ok {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "unknown backup category "+strconv.Quote(name))
			return
		}
		cats = append(cats, cat)
	}
	progress, err := s.backup.Start(appbackup.Request{Categories: cats, Password: req.Password})
	if err != nil {
		status, code, detail := startProblem(err)
		transport.WriteProblem(c, status, code, detail)
		return
	}
	c.JSON(http.StatusAccepted, projectProgress(progress))
}

func (s *server) progress(c *gin.Context) {
	c.JSON(http.StatusOK, projectProgress(s.backup.Progress()))
}

// download streams the ready archive. Exactly Size bytes with no error
// means the owner got it all — Done deletes the file; anything else
// Releases it for a retry until expiry.
func (s *server) download(c *gin.Context) {
	d, err := s.backup.Open()
	if err != nil {
		transport.WriteProblem(c, http.StatusConflict, "backup_not_ready", err.Error())
		return
	}
	contentType := "application/zip"
	if strings.HasSuffix(d.Name, ".nsbak") {
		contentType = "application/octet-stream"
	}
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", `attachment; filename="`+d.Name+`"`)
	c.Header("Content-Length", strconv.FormatInt(d.Size, 10))
	c.Header("Cache-Control", "no-store")

	written, err := io.CopyN(c.Writer, d.File, d.Size)
	if err == nil && written == d.Size {
		d.Done()
		return
	}
	d.Release()
}

func (s *server) discard(c *gin.Context) {
	s.backup.Discard()
	c.Status(http.StatusNoContent)
}

func startProblem(err error) (status int, code, detail string) {
	switch {
	case errors.Is(err, appbackup.ErrBusy):
		return http.StatusConflict, "backup_busy", err.Error()
	case errors.Is(err, appbackup.ErrNoCategories):
		return http.StatusBadRequest, "backup_no_categories", err.Error()
	default:
		// apperror carries its own status (unknown category is a 400).
		if se, ok := err.(interface{ StatusCode() int }); ok {
			return se.StatusCode(), "invalid_argument", err.Error()
		}
		return http.StatusInternalServerError, "backup_failed", err.Error()
	}
}

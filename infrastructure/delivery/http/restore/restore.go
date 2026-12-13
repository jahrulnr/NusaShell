// Package restore is the WebUI restore boundary: the raw archive upload,
// the password unlock, the intake+preview read, and the discard. The
// upload body streams straight through — it is never buffered — and the
// password appears in no response, log line, or stored state.
package restore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	apprestore "github.com/jahrulnr/nusashell/application/restore"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

// Service is the restore use case. *apprestore.App satisfies it.
type Service interface {
	Upload(ctx context.Context, name string, body io.Reader) (apprestore.Intake, error)
	Unlock(ctx context.Context, password string) (apprestore.Intake, error)
	State(ctx context.Context) (apprestore.Intake, *apprestore.Preview, error)
	Discard()
	Confirm(ctx context.Context, req apprestore.ConfirmRequest) (apprestore.Progress, error)
	ConfirmProgress() apprestore.Progress
	LastResult() (*reporestore.ResultRecord, error)
	ClearResult() error
}

// Deps wires the use case; a nil Service leaves the routes unregistered.
type Deps struct {
	Restore Service
}

// Register mounts this boundary's routes under /api.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Restore == nil {
		return
	}
	s := &server{restore: d.Restore}
	api.POST("/restore/upload", s.upload)
	api.POST("/restore/unlock", s.unlock)
	api.GET("/restore", s.state)
	api.DELETE("/restore", s.discard)
	api.POST("/restore/confirm", s.confirm)
	api.GET("/restore/confirm", s.confirmProgress)
	api.DELETE("/restore/result", s.clearResult)
}

type server struct{ restore Service }

type problemDTO struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type intakeDTO struct {
	State         string      `json:"state"`
	Name          string      `json:"name"`
	Size          int64       `json:"size"`
	BytesReceived int64       `json:"bytesReceived"`
	Sealed        bool        `json:"sealed"`
	Reason        *problemDTO `json:"reason"`
}

type categoryCountDTO struct {
	Category string `json:"category"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

type archiveInfoDTO struct {
	Name                string             `json:"name"`
	Size                int64              `json:"size"`
	Sealed              bool               `json:"sealed"`
	CreatedAt           time.Time          `json:"createdAt"`
	AppVersion          string             `json:"appVersion"`
	MigrationNumber     int                `json:"migrationNumber"`
	Whole               bool               `json:"whole"`
	Categories          []categoryCountDTO `json:"categories"`
	IncludesCredentials bool               `json:"includesCredentials"`
	HasOwnerPassword    bool               `json:"hasOwnerPassword"`
}

type threadRefDTO struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Label string `json:"label,omitempty"`
}

type threadsPreviewDTO struct {
	InArchive   int            `json:"inArchive"`
	Current     int            `json:"current"`
	Overwritten []threadRefDTO `json:"overwritten"`
	Removed     []threadRefDTO `json:"removed"`
	Added       int            `json:"added"`
}

type busyThreadDTO struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	Running        bool   `json:"running"`
	Queued         bool   `json:"queued"`
}

type loginPreviewDTO struct {
	Outcome string `json:"outcome"`
	Message string `json:"message"`
}

type collisionDTO struct {
	ConversationID string `json:"conversationId"`
	Kind           string `json:"kind"` // "label"|"title"
	Old            string `json:"old"`
	New            string `json:"new"`
}

type previewDTO struct {
	Archive      archiveInfoDTO    `json:"archive"`
	Modes        []string          `json:"modes"`
	Threads      threadsPreviewDTO `json:"threads"`
	MissingPaths []string          `json:"missingPaths"`
	Interrupted  []busyThreadDTO   `json:"interrupted"`
	Login        loginPreviewDTO   `json:"login"`
	Collisions   []collisionDTO    `json:"collisions"`
	StagingPath  string            `json:"stagingPath"`
}

type stateDTO struct {
	Intake     intakeDTO                 `json:"intake"`
	Preview    *previewDTO               `json:"preview"`
	LastResult *reporestore.ResultRecord `json:"lastResult"`
	Confirm    apprestore.Progress       `json:"confirm"`
}

func projectIntake(i apprestore.Intake) intakeDTO {
	dto := intakeDTO{
		State: string(i.State), Name: i.Name, Size: i.Size,
		BytesReceived: i.BytesReceived, Sealed: i.Sealed,
	}
	if i.Reason != nil {
		dto.Reason = &problemDTO{Code: i.Reason.Code, Detail: i.Reason.Detail}
	}
	return dto
}

func projectPreview(p *apprestore.Preview) *previewDTO {
	if p == nil {
		return nil
	}
	dto := &previewDTO{
		Modes:        p.Modes,
		MissingPaths: p.MissingPaths,
		StagingPath:  p.StagingPath,
		Login:        loginPreviewDTO{Outcome: p.Login.Outcome, Message: p.Login.Message},
	}
	a := p.Archive
	dto.Archive = archiveInfoDTO{
		Name: a.Name, Size: a.Size, Sealed: a.Sealed,
		CreatedAt:  a.CreatedAt.UTC(),
		AppVersion: a.AppVersion, MigrationNumber: a.MigrationNumber,
		Whole: a.Whole, IncludesCredentials: a.IncludesCredentials,
		HasOwnerPassword: a.HasOwnerPassword,
	}
	for _, c := range a.Categories {
		dto.Archive.Categories = append(dto.Archive.Categories, categoryCountDTO{
			Category: string(c.Category), Files: c.Files, Bytes: c.Bytes,
		})
	}
	if dto.Archive.Categories == nil {
		dto.Archive.Categories = []categoryCountDTO{}
	}
	t := p.Threads
	dto.Threads.InArchive = t.InArchive
	dto.Threads.Current = t.Current
	dto.Threads.Added = t.Added
	for _, r := range t.Overwritten {
		dto.Threads.Overwritten = append(dto.Threads.Overwritten, threadRefDTO{ID: r.ID, Title: r.Title, Label: r.Label})
	}
	for _, r := range t.Removed {
		dto.Threads.Removed = append(dto.Threads.Removed, threadRefDTO{ID: r.ID, Title: r.Title, Label: r.Label})
	}
	if dto.Threads.Overwritten == nil {
		dto.Threads.Overwritten = []threadRefDTO{}
	}
	if dto.Threads.Removed == nil {
		dto.Threads.Removed = []threadRefDTO{}
	}
	for _, b := range p.Interrupted {
		dto.Interrupted = append(dto.Interrupted, busyThreadDTO{
			ConversationID: b.ConversationID, Title: b.Title,
			Running: b.Running, Queued: b.Queued,
		})
	}
	if dto.Interrupted == nil {
		dto.Interrupted = []busyThreadDTO{}
	}
	for _, c := range p.Collisions {
		dto.Collisions = append(dto.Collisions, collisionDTO{
			ConversationID: c.ConversationID, Kind: c.Kind, Old: c.Old, New: c.New,
		})
	}
	if dto.Collisions == nil {
		dto.Collisions = []collisionDTO{}
	}
	if dto.MissingPaths == nil {
		dto.MissingPaths = []string{}
	}
	if dto.Modes == nil {
		dto.Modes = []string{}
	}
	return dto
}

// upload takes the raw octet-stream body — never the JSON decoder, and
// never buffered: the use case streams it into staging. ?name= carries
// the file name for display.
func (s *server) upload(c *gin.Context) {
	name := c.Query("name")
	intake, err := s.restore.Upload(c.Request.Context(), name, c.Request.Body)
	if err != nil {
		uploadProblem(c, err)
		return
	}
	c.JSON(http.StatusOK, projectIntake(intake))
}

func (s *server) unlock(c *gin.Context) {
	var req struct {
		Password string `json:"password"`
	}
	if !transport.DecodeJSON(c, &req) {
		return
	}
	intake, err := s.restore.Unlock(c.Request.Context(), req.Password)
	if err != nil {
		switch {
		case errors.Is(err, apprestore.ErrWrongPassword):
			transport.WriteProblem(c, http.StatusBadRequest, "restore_wrong_password", err.Error())
		case errors.Is(err, apprestore.ErrNotLocked):
			transport.WriteProblem(c, http.StatusConflict, "restore_not_locked", err.Error())
		case errors.Is(err, apprestore.ErrBusy):
			transport.WriteProblem(c, http.StatusConflict, "restore_busy", err.Error())
		default:
			transport.RespondError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, projectIntake(intake))
}

func (s *server) state(c *gin.Context) {
	intake, preview, err := s.restore.State(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	lastResult, err := s.restore.LastResult()
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, stateDTO{
		Intake:     projectIntake(intake),
		Preview:    projectPreview(preview),
		LastResult: lastResult,
		Confirm:    s.restore.ConfirmProgress(),
	})
}

func (s *server) discard(c *gin.Context) {
	s.restore.Discard()
	c.Status(http.StatusNoContent)
}

// confirm takes the owner's mode and D9 choice. The use case stages the
// archive and requests the restart; 202 carries the job's opening
// progress, polled through GET /api/restore/confirm.
func (s *server) confirm(c *gin.Context) {
	var req struct {
		Mode                 string   `json:"mode"`
		Categories           []string `json:"categories"`
		RestoreOwnerPassword bool     `json:"restoreOwnerPassword"`
	}
	if !transport.DecodeJSON(c, &req) {
		return
	}
	cr := apprestore.ConfirmRequest{
		Mode:                 req.Mode,
		RestoreOwnerPassword: req.RestoreOwnerPassword,
	}
	for _, cat := range req.Categories {
		cr.Categories = append(cr.Categories, valueobject.BackupCategory(cat))
	}
	prog, err := s.restore.Confirm(c.Request.Context(), cr)
	if err != nil {
		confirmProblem(c, err)
		return
	}
	c.JSON(http.StatusAccepted, prog)
}

func (s *server) confirmProgress(c *gin.Context) {
	c.JSON(http.StatusOK, s.restore.ConfirmProgress())
}

func (s *server) clearResult(c *gin.Context) {
	if err := s.restore.ClearResult(); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func uploadProblem(c *gin.Context, err error) {
	switch {
	case errors.Is(err, apprestore.ErrStagingUnavailable):
		transport.WriteProblem(c, http.StatusConflict, "restore_unavailable", err.Error())
	case errors.Is(err, apprestore.ErrTooLarge):
		transport.WriteProblem(c, http.StatusRequestEntityTooLarge, "restore_too_large", err.Error())
	case errors.Is(err, apprestore.ErrBusy):
		transport.WriteProblem(c, http.StatusConflict, "restore_busy", err.Error())
	default:
		transport.RespondError(c, err)
	}
}

func confirmProblem(c *gin.Context, err error) {
	switch {
	case errors.Is(err, apprestore.ErrBusy):
		transport.WriteProblem(c, http.StatusConflict, "restore_busy", err.Error())
	case errors.Is(err, apprestore.ErrNotReady):
		transport.WriteProblem(c, http.StatusConflict, "restore_not_ready", err.Error())
	case errors.Is(err, apprestore.ErrModeUnavailable):
		transport.WriteProblem(c, http.StatusBadRequest, "restore_mode_unavailable", err.Error())
	case errors.Is(err, apprestore.ErrInvalidChoice):
		transport.WriteProblem(c, http.StatusBadRequest, "restore_invalid_choice", err.Error())
	default:
		transport.RespondError(c, err)
	}
}

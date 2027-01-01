// Package board is the WebUI boundary for project ticket boards.
package board

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	appboard "github.com/jahrulnr/nusashell/application/board"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Deps wires the board use case and the project existence check.
type Deps struct {
	Board    *appboard.App
	Projects drepo.Project
}

// Register mounts project ticket routes under /api. Nil pieces register nothing.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Board == nil || d.Projects == nil {
		return
	}
	s := &server{board: d.Board, projects: d.Projects}
	api.GET("/projects/:id/tickets", s.project(s.list))
	api.POST("/projects/:id/tickets", s.project(s.create))
	api.POST("/projects/:id/tickets/actor-status", s.project(s.actorStatus))
	api.GET("/projects/:id/tickets/:ref", s.project(s.get))
	api.PATCH("/projects/:id/tickets/:ref", s.project(s.update))
	api.POST("/projects/:id/tickets/:ref/watch", s.project(s.watch))
	api.DELETE("/projects/:id/tickets/:ref/watch", s.project(s.watch))
	api.POST("/projects/:id/tickets/:ref/comments", s.project(s.comment))
	api.GET("/projects/:id/tickets/:ref/comments/:commentId", s.project(s.getComment))
	api.PATCH("/projects/:id/tickets/:ref/comments/:commentId", s.project(s.editComment))
	api.DELETE("/projects/:id/tickets/:ref/comments/:commentId", s.project(s.deleteComment))
	api.POST("/projects/:id/tickets/:ref/archive", s.project(s.archive))
	api.POST("/projects/:id/tickets/:ref/restore", s.project(s.restore))
	api.DELETE("/projects/:id/tickets/:ref", s.project(s.delete))
	api.GET("/projects/:id/tickets/:ref/files/:fid", s.project(s.file))
	api.POST("/projects/:id/tickets/:ref/files", s.project(s.attach))
	api.DELETE("/projects/:id/tickets/:ref/files/:fid", s.project(s.detach))
}

type server struct {
	board    *appboard.App
	projects drepo.Project
}

type handler func(c *gin.Context, projectID string)

func (s *server) project(fn handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		projectID, ok := transport.PathID(c)
		if !ok {
			return
		}
		if _, err := s.projects.Get(c.Request.Context(), projectID); err != nil {
			transport.RespondError(c, err)
			return
		}
		fn(c, projectID)
	}
}

func (s *server) list(c *gin.Context, projectID string) {
	filter := drepo.TicketFilter{Query: c.Query("q"), Label: c.Query("label"), Assignee: c.Query("assignee"), Archived: c.Query("archived") == "1" || c.Query("archived") == "true", Unread: c.Query("unread") == "1" || c.Query("unread") == "true", Blocked: c.Query("blocked") == "1" || c.Query("blocked") == "true", Sort: c.Query("sort")}
	var err error
	if filter.Limit, err = atoiQuery(c, "limit", 0); err != nil || filter.Limit < 0 {
		transport.WriteProblem(c, 400, "invalid_argument", "limit must be a non-negative integer")
		return
	}
	if filter.Offset, err = atoiQuery(c, "offset", 0); err != nil || filter.Offset < 0 {
		transport.WriteProblem(c, 400, "invalid_argument", "offset must be a non-negative integer")
		return
	}
	for _, raw := range csv(c, "status") {
		v, ok := enum.ParseTicketStatus(raw)
		if !ok {
			transport.WriteProblem(c, 400, "invalid_argument", "status must be one of backlog, todo, in_progress, review, done, canceled")
			return
		}
		filter.Status = append(filter.Status, v)
	}
	for _, raw := range csv(c, "kind") {
		v, ok := enum.ParseTicketKind(raw)
		if !ok {
			transport.WriteProblem(c, 400, "invalid_argument", "kind must be one of feature, bug, task")
			return
		}
		filter.Kind = append(filter.Kind, v)
	}
	for _, raw := range csv(c, "priority") {
		v, ok := enum.ParseTicketPriority(raw)
		if !ok {
			transport.WriteProblem(c, 400, "invalid_argument", "priority must be one of low, medium, high, urgent")
			return
		}
		filter.Priority = append(filter.Priority, v)
	}
	out, err := s.board.List(c.Request.Context(), projectID, filter)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func atoiQuery(c *gin.Context, key string, def int) (int, error) {
	if raw := c.Query(key); raw != "" {
		return strconv.Atoi(raw)
	}
	return def, nil
}

func int64Query(c *gin.Context, key string) (int64, error) {
	if raw := c.Query(key); raw != "" {
		return strconv.ParseInt(raw, 10, 64)
	}
	return 0, nil
}

func csv(c *gin.Context, key string) []string {
	var out []string
	for part := range strings.SplitSeq(c.Query(key), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func stripPaths(detail appboard.TicketDetail) appboard.TicketDetail {
	for j := range detail.Ticket.Files {
		detail.Ticket.Files[j].Path = ""
	}
	for i := range detail.Comments {
		for j := range detail.Comments[i].Files {
			detail.Comments[i].Files[j].Path = ""
		}
	}
	return detail
}

// readMultipart parses a multipart body bounded by the ticket file caps and
// reads its "files" parts. Create, attach, and comment share it.
func readMultipart(c *gin.Context) (*multipart.Form, []appboard.FileInput, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 10*(25<<20)+(1<<20))
	if err := c.Request.ParseMultipartForm(32 << 20); err != nil || c.Request.MultipartForm == nil {
		transport.WriteProblem(c, 413, "input_too_large", "multipart body exceeds the ticket file cap")
		return nil, nil, false
	}
	form := c.Request.MultipartForm
	var files []appboard.FileInput
	for _, head := range form.File["files"] {
		if len(files) >= 10 {
			transport.WriteProblem(c, 400, "invalid_argument", "at most 10 files")
			return nil, nil, false
		}
		f, err := head.Open()
		if err != nil {
			transport.RespondError(c, err)
			return nil, nil, false
		}
		data, err := io.ReadAll(io.LimitReader(f, (25<<20)+1))
		f.Close()
		if err != nil {
			transport.RespondError(c, err)
			return nil, nil, false
		}
		if len(data) > 25<<20 {
			transport.WriteProblem(c, 413, "input_too_large", "each file is at most 25 MiB")
			return nil, nil, false
		}
		files = append(files, appboard.FileInput{Name: head.Filename, MediaType: head.Header.Get("Content-Type"), Data: data})
	}
	return form, files, true
}

// create takes JSON, or multipart whose "ticket" field is the same JSON and
// whose "files" parts are the description's attachments.
func (s *server) create(c *gin.Context, projectID string) {
	var in appboard.CreateInput
	mediaType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if strings.HasPrefix(mediaType, "multipart/") {
		form, files, ok := readMultipart(c)
		if !ok {
			return
		}
		raw := form.Value["ticket"]
		if len(raw) == 0 {
			transport.WriteProblem(c, 400, "invalid_argument", "multipart create needs a ticket field")
			return
		}
		if err := json.Unmarshal([]byte(raw[0]), &in); err != nil {
			transport.WriteProblem(c, 400, "invalid_argument", "ticket field must be a JSON ticket")
			return
		}
		in.Files = files
	} else if !transport.DecodeJSON(c, &in) {
		return
	}
	out, err := s.board.Create(c.Request.Context(), projectID, valueobject.OwnerActor(), in)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(201, out)
}

// actorStatus revalidates the removed flag of actors a client already
// holds: the request names conversation ids (deduplicated, at most 100),
// the answer maps each determined id to whether its room still exists.
// A lookup that failed is absent from the map, never guessed.
func (s *server) actorStatus(c *gin.Context, projectID string) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	seen := make(map[string]bool, len(body.IDs))
	ids := make([]string, 0, len(body.IDs))
	for _, id := range body.IDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > 100 {
		transport.WriteProblem(c, 400, "invalid_argument", "ids must name at most 100 conversation ids")
		return
	}
	removed, err := s.board.ActorStatus(c.Request.Context(), projectID, ids)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"removed": removed})
}

func (s *server) get(c *gin.Context, projectID string) {
	s.writeDetail(c, projectID, c.Query("seen") == "1" || c.Query("seen") == "true")
}

func (s *server) writeDetail(c *gin.Context, projectID string, seen bool) {
	var q appboard.DetailQuery
	var err error
	if q.CommentsAfter, err = int64Query(c, "commentsAfter"); err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "commentsAfter must be an integer")
		return
	}
	if q.CommentsBefore, err = int64Query(c, "commentsBefore"); err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "commentsBefore must be an integer")
		return
	}
	if q.ActivityBefore, err = int64Query(c, "activityBefore"); err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "activityBefore must be an integer")
		return
	}
	if q.Limit, err = atoiQuery(c, "limit", 0); err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "limit must be an integer")
		return
	}
	out, err := s.board.Get(c.Request.Context(), projectID, c.Param("ref"), seen, q)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if out.Watchers == nil {
		out.Watchers = []string{}
	}
	c.JSON(200, stripPaths(out))
}

func (s *server) watch(c *gin.Context, projectID string) {
	set := s.board.Unwatch
	field, threadID := "thread", c.Query("thread")
	if c.Request.Method == http.MethodPost {
		var body struct {
			ThreadID string `json:"threadId"`
		}
		if !transport.DecodeJSON(c, &body) {
			return
		}
		set = s.board.Watch
		field, threadID = "threadId", body.ThreadID
	}
	if strings.TrimSpace(threadID) == "" || valueobject.ValidID(threadID) != nil {
		transport.WriteProblem(c, 400, "invalid_argument", field+" must be a non-empty thread id")
		return
	}
	if err := set(c.Request.Context(), projectID, threadID, c.Param("ref")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.writeDetail(c, projectID, false)
}

func (s *server) update(c *gin.Context, projectID string) {
	var in appboard.UpdateInput
	if !transport.DecodeJSON(c, &in) {
		return
	}
	out, err := s.board.Update(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), in)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) comment(c *gin.Context, projectID string) {
	var in appboard.CommentInput
	mediaType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if mediaType == "application/json" {
		var body struct {
			Body string `json:"body"`
		}
		if !transport.DecodeJSON(c, &body) {
			return
		}
		in.Body = body.Body
	} else if strings.HasPrefix(mediaType, "multipart/") {
		form, files, ok := readMultipart(c)
		if !ok {
			return
		}
		if values := form.Value["body"]; len(values) > 0 {
			in.Body = values[0]
		}
		in.Files = files
	} else {
		transport.WriteProblem(c, 400, "invalid_argument", "Content-Type must be application/json or multipart/form-data")
		return
	}
	out, err := s.board.Comment(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), in)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	for i := range out.Files {
		out.Files[i].Path = ""
	}
	c.JSON(201, out)
}

// getComment answers one stored comment — the read a client makes when a
// resource.changed commentChange names a loaded row. It is a plain read: no
// owner restriction, archived tickets still answer.
func (s *server) getComment(c *gin.Context, projectID string) {
	out, err := s.board.GetComment(c.Request.Context(), projectID, c.Param("ref"), c.Param("commentId"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	for i := range out.Files {
		out.Files[i].Path = ""
	}
	c.JSON(200, out)
}

// editComment rewrites an owner comment's body; the body field is required
// so an empty patch cannot pass for an attachment-only edit.
func (s *server) editComment(c *gin.Context, projectID string) {
	var body struct {
		Body *string `json:"body"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.Body == nil {
		transport.WriteProblem(c, 400, "invalid_argument", "body is required")
		return
	}
	out, err := s.board.EditComment(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), c.Param("commentId"), *body.Body)
	if err != nil {
		respondCommentError(c, err)
		return
	}
	for i := range out.Files {
		out.Files[i].Path = ""
	}
	c.JSON(200, out)
}

func (s *server) deleteComment(c *gin.Context, projectID string) {
	if err := s.board.DeleteComment(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), c.Param("commentId")); err != nil {
		respondCommentError(c, err)
		return
	}
	c.Status(204)
}

// respondCommentError renders a comment mutation failure. The ownership
// refusal is a deliberate 403 — RespondError would fold it into an upstream
// 502, so it is written directly like the channel picture route does.
func respondCommentError(c *gin.Context, err error) {
	if ae := apperror.As(err); ae.StatusCode() == http.StatusForbidden {
		transport.WriteProblem(c, http.StatusForbidden, "forbidden", ae.Error())
		return
	}
	transport.RespondError(c, err)
}

func (s *server) attach(c *gin.Context, projectID string) {
	_, files, ok := readMultipart(c)
	if !ok {
		return
	}
	out, err := s.board.Attach(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), files)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) detach(c *gin.Context, projectID string) {
	out, err := s.board.Detach(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"), c.Param("fid"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) archive(c *gin.Context, projectID string) {
	out, err := s.board.Archive(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) restore(c *gin.Context, projectID string) {
	out, err := s.board.Restore(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) delete(c *gin.Context, projectID string) {
	if err := s.board.Delete(c.Request.Context(), projectID, valueobject.OwnerActor(), c.Param("ref")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

func (s *server) file(c *gin.Context, projectID string) {
	data, mediaType, name, err := s.board.File(c.Request.Context(), projectID, c.Param("ref"), c.Param("fid"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	transport.ServeFileHeaders(c.Writer.Header(), name, mediaType, head, c.Query("download") == "1")
	c.Data(200, mediaType, data)
}

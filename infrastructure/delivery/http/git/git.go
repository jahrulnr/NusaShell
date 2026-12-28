// Package git is the WebUI boundary for a thread's source control: the
// repositories its folders hold, and the operations the side pane's Git tab
// sends. The use case decides what the owner may touch; this package parses
// the request and renders the answer.
package git

import (
	"context"
	"mime"
	"net/http"
	"path"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appgit "github.com/jahrulnr/nusashell/application/git"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Deps wires the source-control use case; a nil App registers nothing.
type Deps struct {
	App *appgit.App
}

// Register mounts the source-control routes under /api. Every route names its
// place with the conversationId, projectId, or workspace query parameters.
func Register(api *gin.RouterGroup, d Deps) {
	if d.App == nil {
		return
	}
	s := &server{app: d.App}
	api.GET("/git", s.repos)
	api.GET("/git/install", s.installOffer)
	api.POST("/git/install", s.install)
	api.GET("/git/status", s.status)
	api.GET("/git/diff", s.diff)
	api.GET("/git/diff/media", s.diffMedia)
	api.POST("/git/stage", s.stage)
	api.POST("/git/unstage", s.unstage)
	api.POST("/git/discard", s.discard)
	api.POST("/git/commit", s.commit)
	api.POST("/git/pull", s.pull)
	api.POST("/git/push", s.push)
	api.POST("/git/message", s.message)
}

type server struct{ app *appgit.App }

func (s *server) installOffer(c *gin.Context) {
	offer, err := s.app.InstallOffer(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, offer)
}

func (s *server) install(c *gin.Context) {
	offer, err := s.app.Install(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, offer)
}

// pathsBody names a folder and the batch of paths a mutation acts on. All
// is the whole-index alternative to Paths: the two are exclusive.
type pathsBody struct {
	Root  string   `json:"root"`
	Paths []string `json:"paths"`
	All   bool     `json:"all"`
}

type discardBody struct {
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Untracked bool     `json:"untracked"`
}

type commitBody struct {
	Root    string `json:"root"`
	Message string `json:"message"`
}

type repoBody struct {
	Root string `json:"root"`
}

func (s *server) repos(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	repos, err := s.app.Repos(c.Request.Context(), p)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if repos == nil {
		repos = []appgit.RepoView{}
	}
	c.JSON(http.StatusOK, gin.H{"roots": repos})
}

func (s *server) status(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	view, err := s.app.Status(c.Request.Context(), p, c.Query("root"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) diff(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	staged, ok := boolQuery(c, "staged")
	if !ok {
		return
	}
	view, err := s.app.Diff(c.Request.Context(), p, c.Query("root"), c.Query("path"), staged)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) diffMedia(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	staged, ok := boolQuery(c, "staged")
	if !ok {
		return
	}
	data, mediaType, err := s.app.DiffMedia(c.Request.Context(), p, c.Query("root"), c.Query("path"), staged, c.Query("side"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": path.Base(c.Query("path"))}))
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	if mediaType != "application/pdf" {
		c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox")
	}
	c.Data(http.StatusOK, mediaType, data)
}

func (s *server) stage(c *gin.Context) { indexChange(c, s.app.StageAll, s.app.Stage) }

func (s *server) unstage(c *gin.Context) { indexChange(c, s.app.UnstageAll, s.app.Unstage) }

// indexChange is the one request path of stage and unstage: a body names
// either the whole index or a batch of paths, and the answer is the fresh
// status. The two routes differ only in the use cases they run.
func indexChange(c *gin.Context,
	all func(context.Context, appconversation.Place, string) (appgit.StatusView, error),
	some func(context.Context, appconversation.Place, string, []string) (appgit.StatusView, error),
) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body pathsBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.All && len(body.Paths) > 0 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "all and paths are alternatives — send one or the other")
		return
	}
	var view appgit.StatusView
	var err error
	if body.All {
		view, err = all(c.Request.Context(), p, body.Root)
	} else {
		view, err = some(c.Request.Context(), p, body.Root, body.Paths)
	}
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) discard(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body discardBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	view, err := s.app.Discard(c.Request.Context(), p, body.Root, body.Paths, body.Untracked)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) commit(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body commitBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	view, err := s.app.Commit(c.Request.Context(), p, body.Root, body.Message)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) pull(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body repoBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	view, err := s.app.Pull(c.Request.Context(), p, body.Root)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) push(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body repoBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	view, err := s.app.Push(c.Request.Context(), p, body.Root)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) message(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	var body repoBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	message, err := s.app.Message(c.Request.Context(), p, body.Root)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": message})
}

// boolQuery reads a 1/0 (or true/false) flag. An absent flag is false; any
// other word is a malformed request, not a false answer.
func boolQuery(c *gin.Context, name string) (value, ok bool) {
	switch c.Query(name) {
	case "", "0", "false":
		return false, true
	case "1", "true":
		return true, true
	}
	transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", name+" must be 1 or 0")
	return false, false
}

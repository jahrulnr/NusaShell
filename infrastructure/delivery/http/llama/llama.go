// Package llama serves the local-models surface: the llama.cpp engine, the
// models on this computer, and the Hugging Face catalog. Progress rides the
// WebSocket as llama.update frames.
package llama

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	appllama "github.com/jahrulnr/nusashell/application/llama"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Service is the local-models surface. *appllama.App satisfies it.
type Service interface {
	Status(ctx context.Context) (appllama.Status, error)
	CheckLatest(ctx context.Context, force bool) (dservice.LlamaRelease, error)
	Toolchain(ctx context.Context) dservice.LlamaToolchain
	Neighbours(ctx context.Context) []appllama.Neighbour
	InstallRuntime(ctx context.Context, build, tag string) (appllama.Job, error)
	BuildRuntime(ctx context.Context, ref, build string) (appllama.Job, error)
	UseRuntime(ctx context.Context, id string) error
	RemoveRuntime(ctx context.Context, id string) error
	RestartServer(ctx context.Context) error
	Log() string
	Search(ctx context.Context, kind, query, cursor string) (appllama.SearchResult, error)
	Repo(ctx context.Context, id, kind string) (appllama.RepoDetail, error)
	InstallModel(ctx context.Context, req appllama.InstallRequest) (appllama.Job, error)
	AddFile(ctx context.Context, path, projector string, use bool) (appllama.Job, error)
	ResumeModel(ctx context.Context, id string, use bool) (appllama.Job, error)
	RemoveModel(ctx context.Context, id string, force bool) error
	UnloadModel(ctx context.Context, id string) error
	SetContext(ctx context.Context, id string, tokens int) error
	StopJob(id string) error
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/llama", s.status)
	api.GET("/llama/latest", s.latest)
	api.GET("/llama/toolchain", s.toolchain)
	api.GET("/llama/neighbours", s.neighbours)
	api.GET("/llama/log", s.log)
	api.POST("/llama/runtime/install", s.installRuntime)
	api.POST("/llama/runtime/build", s.buildRuntime)
	api.POST("/llama/runtime/restart", s.restart)
	api.POST("/llama/runtime/versions/:id/use", s.useRuntime)
	api.DELETE("/llama/runtime/versions/:id", s.removeRuntime)
	api.GET("/llama/catalog", s.search)
	api.GET("/llama/catalog/repo", s.repo)
	api.POST("/llama/models", s.installModel)
	api.PATCH("/llama/models/:id", s.patchModel)
	api.DELETE("/llama/models/:id", s.removeModel)
	api.POST("/llama/models/:id/resume", s.resumeModel)
	api.POST("/llama/models/:id/unload", s.unloadModel)
	api.DELETE("/llama/jobs/:id", s.stopJob)
}

type server struct{ svc Service }

func (s *server) status(c *gin.Context) {
	out, err := s.svc.Status(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// latest asks which llama.cpp is current; ?refresh=true asks GitHub again.
func (s *server) latest(c *gin.Context) {
	rel, err := s.svc.CheckLatest(c.Request.Context(), c.Query("refresh") == "true")
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"version": rel.Version, "tag": rel.Tag})
}

func (s *server) toolchain(c *gin.Context) {
	t := s.svc.Toolchain(c.Request.Context())
	missing := make([]gin.H, 0, len(t.Missing))
	for _, m := range t.Missing {
		missing = append(missing, gin.H{"name": m.Name, "hint": m.Hint})
	}
	found := t.Found
	if found == nil {
		found = []string{}
	}
	c.JSON(http.StatusOK, gin.H{"ready": t.Ready, "found": found, "missing": missing})
}

func (s *server) neighbours(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"items": s.svc.Neighbours(c.Request.Context())})
}

func (s *server) log(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"log": s.svc.Log()}) }

// job answers 202 with the work that now runs in the background.
func job(c *gin.Context, j appllama.Job, err error) {
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, j)
}

func done(c *gin.Context, err error) {
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) installRuntime(c *gin.Context) {
	var body struct {
		Build string `json:"build"`
		Tag   string `json:"tag"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	j, err := s.svc.InstallRuntime(c.Request.Context(), body.Build, body.Tag)
	job(c, j, err)
}

func (s *server) buildRuntime(c *gin.Context) {
	var body struct {
		Ref   string `json:"ref"`
		Build string `json:"build"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	j, err := s.svc.BuildRuntime(c.Request.Context(), body.Ref, body.Build)
	job(c, j, err)
}

// patient detaches a change that restarts the server from the request: a
// page that is closed halfway must not leave it stopped.
func patient(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Minute)
}

func (s *server) restart(c *gin.Context) {
	ctx, cancel := patient(c)
	defer cancel()
	done(c, s.svc.RestartServer(ctx))
}

func (s *server) useRuntime(c *gin.Context) {
	ctx, cancel := patient(c)
	defer cancel()
	done(c, s.svc.UseRuntime(ctx, c.Param("id")))
}

func (s *server) removeRuntime(c *gin.Context) {
	ctx, cancel := patient(c)
	defer cancel()
	done(c, s.svc.RemoveRuntime(ctx, c.Param("id")))
}

func (s *server) search(c *gin.Context) {
	out, err := s.svc.Search(c.Request.Context(), c.Query("kind"), c.Query("q"), c.Query("cursor"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) repo(c *gin.Context) {
	out, err := s.svc.Repo(c.Request.Context(), c.Query("id"), c.Query("kind"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// installModel takes a Hugging Face repository, or the path of a file that
// is already here.
func (s *server) installModel(c *gin.Context) {
	var body struct {
		Repo      string `json:"repo"`
		Quant     string `json:"quant"`
		Kind      string `json:"kind"`
		Path      string `json:"path"`
		Projector string `json:"projector"`
		Use       bool   `json:"use"`
		Force     bool   `json:"force"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.Path != "" {
		j, err := s.svc.AddFile(c.Request.Context(), body.Path, body.Projector, body.Use)
		job(c, j, err)
		return
	}
	j, err := s.svc.InstallModel(c.Request.Context(), appllama.InstallRequest{
		Repo: body.Repo, Quant: body.Quant, Kind: body.Kind, Use: body.Use, Force: body.Force,
	})
	job(c, j, err)
}

func (s *server) patchModel(c *gin.Context) {
	var body struct {
		Context int `json:"context"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	ctx, cancel := patient(c)
	defer cancel()
	done(c, s.svc.SetContext(ctx, c.Param("id"), body.Context))
}

// removeModel answers 409 model_in_use, naming the roles, unless
// ?force=true.
func (s *server) removeModel(c *gin.Context) {
	ctx, cancel := patient(c)
	defer cancel()
	done(c, s.svc.RemoveModel(ctx, c.Param("id"), c.Query("force") == "true"))
}

func (s *server) resumeModel(c *gin.Context) {
	j, err := s.svc.ResumeModel(c.Request.Context(), c.Param("id"), c.Query("use") == "true")
	job(c, j, err)
}

func (s *server) unloadModel(c *gin.Context) {
	done(c, s.svc.UnloadModel(c.Request.Context(), c.Param("id")))
}

func (s *server) stopJob(c *gin.Context) { done(c, s.svc.StopJob(c.Param("id"))) }

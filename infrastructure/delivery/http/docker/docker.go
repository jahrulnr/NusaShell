// Package docker is the WebUI boundary for the containers threads work in.
// Progress rides the WebSocket as docker.update frames.
package docker

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	appdocker "github.com/jahrulnr/nusashell/application/docker"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Service is the Docker machines use case. *appdocker.App satisfies it.
type Service interface {
	Status(ctx context.Context) (appdocker.Status, error)
	Choose(ctx context.Context, endpoint string) (appdocker.Status, error)
	Setup(ctx context.Context, in dservice.DockerSetupRun) (appdocker.Job, error)
	Cancel(id string) error
	Usage(ctx context.Context) (appdocker.Usage, error)

	Registries(ctx context.Context) ([]dservice.DockerRegistry, error)
	SignIn(ctx context.Context, in appdocker.SignInInput) ([]dservice.DockerRegistry, error)
	SignOut(ctx context.Context, host string) error

	Templates(ctx context.Context) ([]appdocker.TemplateView, error)
	CreateTemplate(ctx context.Context, in appdocker.TemplateInput) (appdocker.TemplateView, error)
	UpdateTemplate(ctx context.Context, id string, in appdocker.TemplateInput) (appdocker.TemplateView, error)
	DeleteTemplate(ctx context.Context, id string) error
	Build(ctx context.Context, id string) (appdocker.Job, error)
	Export(ctx context.Context, id string) (name, text string, err error)
	Import(filename, text string) (appdocker.TemplateInput, error)

	Containers(ctx context.Context) ([]appdocker.ContainerView, error)
	Container(ctx context.Context, id string) (appdocker.ContainerView, error)
	CreateContainer(ctx context.Context, templateID, name string) (appdocker.ContainerView, error)
	RenameContainer(ctx context.Context, id, name string) (appdocker.ContainerView, error)
	StopContainer(ctx context.Context, id string) (appdocker.ContainerView, error)
	DeleteContainer(ctx context.Context, id string, forget bool) error
	RunSetup(ctx context.Context, id string) (appdocker.ContainerView, error)
	Download(ctx context.Context, id string) (name string, tar io.ReadCloser, err error)
	Ports(ctx context.Context, id string) ([]appdocker.PortView, error)
	OpenPort(ctx context.Context, id string, number int) (appdocker.PortView, error)
	ClosePort(id string, number int) error
}

// answer writes a use case's result or its error.
func answer(c *gin.Context, status int, v any, err error) {
	switch {
	case err != nil:
		transport.RespondError(c, err)
	case status == http.StatusNoContent:
		c.Status(status)
	default:
		c.JSON(status, v)
	}
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	g := api.Group("/docker")
	g.GET("", func(c *gin.Context) {
		v, err := svc.Status(c.Request.Context())
		answer(c, http.StatusOK, v, err)
	})
	g.PUT("/endpoint", func(c *gin.Context) {
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if transport.DecodeJSON(c, &in) {
			v, err := svc.Choose(c.Request.Context(), in.Endpoint)
			answer(c, http.StatusOK, v, err)
		}
	})
	g.POST("/setup", func(c *gin.Context) {
		var in dservice.DockerSetupRun
		if transport.DecodeJSON(c, &in) {
			v, err := svc.Setup(c.Request.Context(), in)
			answer(c, http.StatusAccepted, v, err)
		}
	})
	g.DELETE("/jobs/:id", func(c *gin.Context) {
		answer(c, http.StatusNoContent, nil, svc.Cancel(c.Param("id")))
	})
	g.GET("/usage", func(c *gin.Context) {
		v, err := svc.Usage(c.Request.Context())
		answer(c, http.StatusOK, v, err)
	})
	registries(g, svc)
	templates(g, svc)
	containers(g, svc)
}

func registries(g *gin.RouterGroup, svc Service) {
	g.GET("/registries", func(c *gin.Context) {
		v, err := svc.Registries(c.Request.Context())
		answer(c, http.StatusOK, gin.H{"items": v}, err)
	})
	g.POST("/registries", func(c *gin.Context) {
		var in appdocker.SignInInput
		if transport.DecodeJSON(c, &in) {
			v, err := svc.SignIn(c.Request.Context(), in)
			answer(c, http.StatusOK, gin.H{"items": v}, err)
		}
	})
	// The address holds slashes and a port, so it rides the query.
	g.DELETE("/registries", func(c *gin.Context) {
		answer(c, http.StatusNoContent, nil, svc.SignOut(c.Request.Context(), c.Query("host")))
	})
}

func templates(g *gin.RouterGroup, svc Service) {
	g.GET("/templates", func(c *gin.Context) {
		v, err := svc.Templates(c.Request.Context())
		answer(c, http.StatusOK, gin.H{"items": v, "starters": appdocker.Starters()}, err)
	})
	g.POST("/templates", func(c *gin.Context) {
		var in appdocker.TemplateInput
		if transport.DecodeJSON(c, &in) {
			v, err := svc.CreateTemplate(c.Request.Context(), in)
			answer(c, http.StatusCreated, v, err)
		}
	})
	g.POST("/templates/import", func(c *gin.Context) {
		var in struct {
			Name string `json:"name"`
			Text string `json:"text"`
		}
		if transport.DecodeJSON(c, &in) {
			v, err := svc.Import(in.Name, in.Text)
			answer(c, http.StatusOK, v, err)
		}
	})
	g.PUT("/templates/:id", func(c *gin.Context) {
		var in appdocker.TemplateInput
		if transport.DecodeJSON(c, &in) {
			v, err := svc.UpdateTemplate(c.Request.Context(), c.Param("id"), in)
			answer(c, http.StatusOK, v, err)
		}
	})
	g.DELETE("/templates/:id", func(c *gin.Context) {
		answer(c, http.StatusNoContent, nil, svc.DeleteTemplate(c.Request.Context(), c.Param("id")))
	})
	g.POST("/templates/:id/build", func(c *gin.Context) {
		v, err := svc.Build(c.Request.Context(), c.Param("id"))
		answer(c, http.StatusAccepted, v, err)
	})
	g.GET("/templates/:id/export", func(c *gin.Context) {
		name, text, err := svc.Export(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		attach(c, name)
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(text))
	})
}

// attach makes the browser save an answer as a file.
func attach(c *gin.Context, name string) {
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Header("Cache-Control", "no-store")
}

func containers(g *gin.RouterGroup, svc Service) {
	g.GET("/containers", func(c *gin.Context) {
		v, err := svc.Containers(c.Request.Context())
		answer(c, http.StatusOK, gin.H{"items": v}, err)
	})
	g.POST("/containers", func(c *gin.Context) {
		var in struct {
			TemplateID string `json:"templateId"`
			Name       string `json:"name"`
		}
		if transport.DecodeJSON(c, &in) {
			v, err := svc.CreateContainer(c.Request.Context(), in.TemplateID, in.Name)
			answer(c, http.StatusCreated, v, err)
		}
	})
	g.GET("/containers/:id", func(c *gin.Context) {
		v, err := svc.Container(c.Request.Context(), c.Param("id"))
		answer(c, http.StatusOK, v, err)
	})
	g.PATCH("/containers/:id", func(c *gin.Context) {
		var in struct {
			Name string `json:"name"`
		}
		if transport.DecodeJSON(c, &in) {
			v, err := svc.RenameContainer(c.Request.Context(), c.Param("id"), in.Name)
			answer(c, http.StatusOK, v, err)
		}
	})
	g.DELETE("/containers/:id", func(c *gin.Context) {
		answer(c, http.StatusNoContent, nil, svc.DeleteContainer(c.Request.Context(), c.Param("id"), c.Query("forget") == "true"))
	})
	g.POST("/containers/:id/stop", func(c *gin.Context) {
		v, err := svc.StopContainer(c.Request.Context(), c.Param("id"))
		answer(c, http.StatusOK, v, err)
	})
	g.POST("/containers/:id/setup", func(c *gin.Context) {
		v, err := svc.RunSetup(c.Request.Context(), c.Param("id"))
		answer(c, http.StatusAccepted, v, err)
	})
	g.GET("/containers/:id/files", func(c *gin.Context) {
		name, tar, err := svc.Download(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		defer tar.Close()
		attach(c, name)
		c.DataFromReader(http.StatusOK, -1, "application/x-tar", tar, nil)
	})
	g.GET("/containers/:id/ports", func(c *gin.Context) {
		v, err := svc.Ports(c.Request.Context(), c.Param("id"))
		answer(c, http.StatusOK, gin.H{"items": v}, err)
	})
	port := func(c *gin.Context) int {
		n, _ := strconv.Atoi(c.Param("port")) // 0 is refused by the use case
		return n
	}
	g.PUT("/containers/:id/ports/:port", func(c *gin.Context) {
		v, err := svc.OpenPort(c.Request.Context(), c.Param("id"), port(c))
		answer(c, http.StatusOK, v, err)
	})
	g.DELETE("/containers/:id/ports/:port", func(c *gin.Context) {
		answer(c, http.StatusNoContent, nil, svc.ClosePort(c.Param("id"), port(c)))
	})
}

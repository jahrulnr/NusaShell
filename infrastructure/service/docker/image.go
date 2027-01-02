package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Build builds a Dockerfile. It arrives on stdin, so there is no folder a
// COPY could take a file from.
func (e *Engine) Build(ctx context.Context, endpoint, template, dockerfile string, log io.Writer) (dservice.DockerImage, error) {
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return dservice.DockerImage{}, err
	}
	if _, err := c.version(ctx); err != nil {
		return dservice.DockerImage{}, err
	}
	// --pull picks up the base image's security updates.
	err = c.run(ctx, strings.NewReader(dockerfile), log, "build", "--pull",
		"--label", labelManaged+"=true", "--label", labelTemplate+"="+template, "-t", imageTag(template)+":next", "-")
	if err != nil {
		if missing.MatchString(err.Error()) && copies.MatchString(dockerfile) {
			err = &dservice.DockerCallError{Code: dservice.DockerCodeBuildContext, Err: wrapped{
				"COPY and ADD have no folder to take files from here: a build sees the Dockerfile only. Fetch the files with RUN curl or RUN git clone, or put them in the container afterwards", err}}
		}
		return dservice.DockerImage{}, err
	}
	return c.adopt(ctx, template, log)
}

var (
	missing = regexp.MustCompile(`(?i)failed to compute cache key|: not found|no such file or directory|file not found in build context|forbidden path outside the build context|no source files were specified`)
	copies  = regexp.MustCompile(`(?im)^\s*(COPY|ADD)\s`)
)

// Pull fetches an image. One that exists only here, built by the owner, is
// used as it is.
func (e *Engine) Pull(ctx context.Context, endpoint, template, image string, log io.Writer) (dservice.DockerImage, error) {
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return dservice.DockerImage{}, err
	}
	had, err := c.hasImage(ctx, image)
	if err != nil {
		return dservice.DockerImage{}, err
	}
	if err := c.run(ctx, nil, log, "pull", "--", image); err != nil {
		if !had || ctx.Err() != nil {
			return dservice.DockerImage{}, err
		}
		_, _ = fmt.Fprintf(log, "%s\nUsing the copy of %s that this Docker already has.\n", lastLine(err.Error()), image)
	}
	if err := c.tag(ctx, image, template, "next"); err != nil {
		return dservice.DockerImage{}, explain(err)
	}
	if !had {
		// The owner did not have it, so it goes when the template does.
		_ = c.call(ctx, http.MethodDelete, "/images/"+url.PathEscape(image), url.Values{"noprune": {"1"}}, nil, nil)
	}
	return c.adopt(ctx, template, log)
}

func (c *client) tag(ctx context.Context, image, template, tag string) error {
	return c.call(ctx, http.MethodPost, "/images/"+url.PathEscape(image)+"/tag", url.Values{"repo": {imageTag(template)}, "tag": {tag}}, nil, nil)
}

// run runs the docker command with its output in log; the error is what it
// said last.
func (c *client) run(ctx context.Context, stdin io.Reader, log io.Writer, args ...string) error {
	e := c.endpoint
	if e.MachineID != "" {
		r, err := c.relay()
		if err != nil {
			return err
		}
		defer r.close()
		e = r.endpoint
	}
	cmd, err := command(ctx, e, args...)
	if err != nil {
		return err
	}
	said := &tail{}
	out := io.MultiWriter(log, said)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok && said.String() != "" {
			err = errors.New(said.String())
		}
		return explain(err)
	}
	return nil
}

// adopt checks that commands can run in the new image and makes it the
// template's.
func (c *client) adopt(ctx context.Context, template string, log io.Writer) (dservice.DockerImage, error) {
	next := imageTag(template) + ":next"
	drop := func() {
		_ = c.call(context.WithoutCancel(ctx), http.MethodDelete, "/images/"+url.PathEscape(next), nil, nil, nil)
	}
	var in struct {
		Id           string
		Architecture string
		Size         int64
		Config       struct{ User string }
	}
	if err := c.call(ctx, http.MethodGet, "/images/"+url.PathEscape(next)+"/json", nil, nil, &in); err != nil {
		return dservice.DockerImage{}, explain(err)
	}
	probe := &tail{}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	err := c.run(checkCtx, nil, probe, "run", "--rm", "--network", "none", "--label", labelManaged+"=true",
		"--entrypoint", "/bin/sh", in.Id, "-c", "command -v git >/dev/null 2>&1 && echo has-git; exit 0")
	if err != nil {
		drop()
		if ctx.Err() != nil {
			return dservice.DockerImage{}, ctx.Err()
		}
		if strings.Contains(err.Error(), "/bin/sh") && dservice.DockerCode(err) == "" {
			err = &dservice.DockerCallError{Code: dservice.DockerCodeNoShell, Err: wrapped{"the image has no /bin/sh, which every command needs. Start from one with a shell, like alpine or debian", err}}
		}
		return dservice.DockerImage{}, err
	}
	out := dservice.DockerImage{ID: in.Id, Arch: in.Architecture, User: in.Config.User, Size: in.Size, Shell: true,
		Git: strings.Contains(probe.String(), "has-git")}
	if err := c.tag(ctx, in.Id, template, "latest"); err != nil {
		return dservice.DockerImage{}, explain(err)
	}
	drop() // only the name: the image is :latest now
	if !out.Git {
		_, _ = io.WriteString(log, "This image has no git. Threads work in it, without the Git tab.\n")
	}
	return out, nil
}

func (e *Engine) HasImage(ctx context.Context, endpoint, image string) (bool, error) {
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return false, err
	}
	return c.hasImage(ctx, image)
}

func (c *client) hasImage(ctx context.Context, image string) (bool, error) {
	err := c.call(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil, nil, nil)
	if statusOf(err) == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// RemoveImage drops an image unless a container still uses it.
func (e *Engine) RemoveImage(ctx context.Context, endpoint, image string) error {
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return err
	}
	err = c.call(ctx, http.MethodDelete, "/images/"+url.PathEscape(image), nil, nil, nil)
	if s := statusOf(err); s == http.StatusNotFound || s == http.StatusConflict {
		return nil
	}
	return err
}

// RemoveTemplateImage drops the name a template's image goes by.
func (e *Engine) RemoveTemplateImage(ctx context.Context, endpoint, template string) error {
	return e.RemoveImage(ctx, endpoint, imageTag(template)+":latest")
}

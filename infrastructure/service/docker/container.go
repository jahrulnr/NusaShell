package docker

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
)

const (
	labelManaged   = "com.nusashell.managed"
	labelContainer = "com.nusashell.container"
	labelTemplate  = "com.nusashell.template"
	networkName    = "nusashell"
	// pidsLimit stops a fork bomb before it takes the computer with it.
	pidsLimit = 4096
	// startTimeout bounds making and starting one container.
	startTimeout = 2 * time.Minute
)

func containerName(id string) string { return "nusashell-" + id }
func volumeName(id string) string    { return "nusashell-" + id }

// imageTag names a template's image. Docker wants it in lower case, and the
// id is base32, so nothing is lost.
func imageTag(templateID string) string {
	return "nusashell/" + strings.ToLower(strings.ReplaceAll(templateID, "_", "-"))
}

type inspected struct {
	State struct {
		Running   bool
		OOMKilled bool
		StartedAt time.Time
	}
	Mounts []struct{ Name string }
}

// Presence looks at what Docker holds of a container.
func (e *Engine) Presence(ctx context.Context, rec aggregate.DockerContainer) (dservice.DockerPresence, error) {
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return dservice.DockerPresence{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var out dservice.DockerPresence
	var in inspected
	switch err := c.call(ctx, http.MethodGet, "/containers/"+containerName(rec.ID())+"/json", nil, nil, &in); {
	case err == nil:
		out = dservice.DockerPresence{Container: true, Running: in.State.Running, OOM: in.State.OOMKilled, StartedAt: in.State.StartedAt}
	case statusOf(err) != http.StatusNotFound:
		return out, err
	}
	switch err := c.call(ctx, http.MethodGet, "/volumes/"+volumeName(rec.ID()), nil, nil, nil); {
	case err == nil:
		out.Volume = true
	case statusOf(err) != http.StatusNotFound:
		return out, err
	}
	return out, nil
}

// Ensure makes what is missing of a container and starts it.
func (e *Engine) Ensure(ctx context.Context, rec aggregate.DockerContainer) (dservice.DockerFresh, error) {
	var fresh dservice.DockerFresh
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return fresh, err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	name := containerName(rec.ID())
	var in inspected
	err = c.call(ctx, http.MethodGet, "/containers/"+name+"/json", nil, nil, &in)
	if err == nil && in.State.Running {
		return fresh, nil
	}
	if err != nil {
		if statusOf(err) != http.StatusNotFound {
			return fresh, err
		}
		if fresh.Volume, err = c.create(ctx, rec); err != nil {
			return fresh, err
		}
		fresh.Container = true
	}
	e.forget(rec.ID())
	if err := c.call(ctx, http.MethodPost, "/containers/"+name+"/start", nil, nil, nil); err != nil {
		if fresh.Container {
			// One that never ran is of no use to anyone.
			_ = c.call(context.WithoutCancel(ctx), http.MethodDelete, "/containers/"+name, url.Values{"force": {"1"}}, nil, nil)
		}
		if strings.Contains(err.Error(), `"/bin/sh"`) {
			err = &dservice.DockerCallError{Code: dservice.DockerCodeNoShell, Err: wrapped{"the image has no /bin/sh, which every command needs", err}}
		}
		return fresh, explain(err)
	}
	fresh.Started = true
	if fresh.Volume {
		// The folder is Docker's own until it is handed to the user the
		// image runs as.
		box, err := e.Box(ctx, rec, nil)
		if err != nil {
			return fresh, explain(err)
		}
		if box.home.owner != "0:0" {
			if _, err := box.outputAs(ctx, "0", "chown "+box.home.owner+" "+quote(rec.Settings().Folder), nil); err != nil {
				return fresh, err
			}
		}
	}
	return fresh, nil
}

// forget drops what was learned inside a container: it may change while it
// is not running.
func (e *Engine) forget(id string) {
	e.mu.Lock()
	delete(e.homes, id)
	e.mu.Unlock()
}

// create makes the container, its volume, and the shared network. newVolume
// says the files start from nothing.
func (c *client) create(ctx context.Context, rec aggregate.DockerContainer) (newVolume bool, err error) {
	s := rec.Settings()
	volume := volumeName(rec.ID())
	labels := map[string]string{labelManaged: "true", labelContainer: rec.ID()}
	switch err := c.call(ctx, http.MethodGet, "/volumes/"+volume, nil, nil, nil); {
	case statusOf(err) == http.StatusNotFound:
		if err := c.call(ctx, http.MethodPost, "/volumes/create", nil, map[string]any{"Name": volume, "Labels": labels}, nil); err != nil {
			return false, explain(err)
		}
		newVolume = true
	case err != nil:
		return false, err
	}
	network := "none"
	if s.Internet {
		if network, err = c.network(ctx); err != nil {
			return newVolume, err
		}
	}
	limits, err := c.limits(ctx)
	if err != nil {
		return newVolume, err
	}
	host := map[string]any{
		"Init":        true,
		"NetworkMode": network,
		"Mounts":      []map[string]any{{"Type": "volume", "Source": volume, "Target": s.Folder}},
		"LogConfig":   map[string]any{"Type": "none"},
	}
	if limits.Pids {
		host["PidsLimit"] = pidsLimit
	}
	// Docker refuses a processor limit it cannot enforce, and the screen
	// says which ones those are.
	if limits.Memory && s.MemoryMB > 0 {
		host["Memory"] = int64(s.MemoryMB) << 20
		host["MemorySwap"] = int64(s.MemoryMB) << 20
	}
	if limits.CPU && s.CPUs > 0 {
		host["NanoCpus"] = int64(s.CPUs * 1e9)
	}
	env := make([]string, 0, len(s.Env))
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		env = append(env, k+"="+s.Env[k])
	}
	err = c.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {containerName(rec.ID())}}, map[string]any{
		"Image":      rec.Image(),
		"Hostname":   hostname(rec.Name()),
		"Labels":     labels,
		"Env":        env,
		"WorkingDir": s.Folder,
		// The image's own program does not run: the container waits for
		// commands.
		"Entrypoint":  []string{"/bin/sh", "-c", "exec tail -f /dev/null"},
		"Cmd":         []string{},
		"StopSignal":  "SIGTERM",
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"HostConfig":  host,
	}, nil)
	if statusOf(err) == http.StatusNotFound {
		err = &dservice.DockerCallError{Code: dservice.DockerCodeNoImage, Err: wrapped{"the image this container was made from is gone; build its template again and make a new container", err}}
	}
	if err != nil && newVolume {
		_ = c.call(context.WithoutCancel(ctx), http.MethodDelete, "/volumes/"+volume, nil, nil, nil)
	}
	return newVolume, explain(err)
}

// hostname makes a container's name one a prompt can show.
func hostname(name string) string {
	h := strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, name), "-")
	if h == "" {
		return "container"
	}
	return h[:min(len(h), 60)]
}

// network answers the shared network, made on first use. Containers on it
// reach the internet and not each other.
func (c *client) network(ctx context.Context) (string, error) {
	err := c.call(ctx, http.MethodGet, "/networks/"+networkName, nil, nil, nil)
	if statusOf(err) != http.StatusNotFound {
		return networkName, err
	}
	err = c.call(ctx, http.MethodPost, "/networks/create", nil, map[string]any{
		"Name": networkName, "Driver": "bridge", "Labels": map[string]string{labelManaged: "true"},
		"Options": map[string]string{"com.docker.network.bridge.enable_icc": "false"},
	}, nil)
	if statusOf(err) == http.StatusConflict {
		err = nil // another container made it meanwhile
	}
	return networkName, explain(err)
}

func (e *Engine) Stop(ctx context.Context, rec aggregate.DockerContainer) error {
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	e.forget(rec.ID())
	err = c.call(ctx, http.MethodPost, "/containers/"+containerName(rec.ID())+"/stop", url.Values{"t": {"5"}}, nil, nil)
	if statusOf(err) == http.StatusNotFound {
		return nil
	}
	return err
}

func (e *Engine) Remove(ctx context.Context, rec aggregate.DockerContainer) error {
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	e.forget(rec.ID())
	err = c.call(ctx, http.MethodDelete, "/containers/"+containerName(rec.ID()), url.Values{"force": {"1"}, "v": {"1"}}, nil, nil)
	if err != nil && statusOf(err) != http.StatusNotFound {
		return err
	}
	err = c.call(ctx, http.MethodDelete, "/volumes/"+volumeName(rec.ID()), nil, nil, nil)
	if err != nil && statusOf(err) != http.StatusNotFound {
		return err
	}
	return nil
}

// Archive streams a folder as a tar.
func (e *Engine) Archive(ctx context.Context, rec aggregate.DockerContainer, folder string) (io.ReadCloser, error) {
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return nil, err
	}
	res, err := c.open(ctx, http.MethodGet, "/containers/"+containerName(rec.ID())+"/archive", url.Values{"path": {folder}}, nil, nil)
	if err != nil {
		if statusOf(err) == http.StatusNotFound {
			err = errors.New("the container or its folder is gone")
		}
		return nil, err
	}
	return res.Body, nil
}

// Run runs a script in the container's folder and answers its exit code.
func (e *Engine) Run(ctx context.Context, rec aggregate.DockerContainer, script string, env map[string]string, log io.Writer) (int, error) {
	box, err := e.Box(ctx, rec, env)
	if err != nil {
		return 0, err
	}
	p, err := box.Start(ctx, remote.Command{Script: script, Dir: rec.Settings().Folder})
	if err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, p.Kill)
	defer stop()
	exit := p.Drain(log)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return exit.Code, exit.Err
}

// Usage adds up the disk our own things take. Docker measures it on every
// call, which can take a while.
func (e *Engine) Usage(ctx context.Context, endpoint string, templates []string) (dservice.DockerUsage, error) {
	out := dservice.DockerUsage{Images: map[string]int64{}, Containers: map[string]int64{}}
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	var df struct {
		Images []struct {
			RepoTags []string
			Size     int64
		}
		Containers []struct {
			Labels map[string]string
			SizeRw int64
		}
		Volumes []struct {
			Labels    map[string]string
			UsageData *struct{ Size int64 }
		}
		BuildCache []struct {
			Size   int64
			Shared bool
		}
	}
	if err := c.call(ctx, http.MethodGet, "/system/df", nil, nil, &df); err != nil {
		return out, err
	}
	for _, i := range df.Images {
		for _, id := range templates {
			if slices.Contains(i.RepoTags, imageTag(id)+":latest") {
				out.Images[id] = i.Size
			}
		}
	}
	for _, x := range df.Containers {
		if id := x.Labels[labelContainer]; id != "" {
			out.Containers[id] += x.SizeRw
		}
	}
	for _, v := range df.Volumes {
		if id := v.Labels[labelContainer]; id != "" && v.UsageData != nil {
			out.Containers[id] += max(v.UsageData.Size, 0)
		}
	}
	for _, b := range df.BuildCache {
		if !b.Shared {
			out.Cache += b.Size
		}
	}
	return out, nil
}

// Listening reads the container's own table of sockets, so it needs no
// program inside.
func (e *Engine) Listening(ctx context.Context, rec aggregate.DockerContainer) ([]int, error) {
	box, err := e.Box(ctx, rec, nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	out, err := box.Output(ctx, "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null; exit 0", nil)
	if err != nil {
		return nil, err
	}
	var ports []int
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" { // LISTEN
			continue
		}
		addr, hex, _ := strings.Cut(f[1], ":")
		port, err := strconv.ParseInt(hex, 16, 32)
		// 127.0.0.11 is Docker's own name server.
		if err != nil || port == 0 || addr == "0B00007F" {
			continue
		}
		ports = append(ports, int(port))
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// The docker command does what lives in it and not in the API: BuildKit,
// credential helpers, and contexts.

// programPlaces are where Docker Desktop keeps the command when it is not on
// PATH, which is so for an install without administrator rights.
func programPlaces() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, ".docker/bin/docker"), "/Applications/Docker.app/Contents/Resources/bin/docker",
			filepath.Join(home, "Applications/Docker.app/Contents/Resources/bin/docker")}
	case "windows":
		return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), `Programs\DockerDesktop\resources\bin\docker.exe`),
			filepath.Join(os.Getenv("ProgramFiles"), `Docker\Docker\resources\bin\docker.exe`)}
	}
	return []string{filepath.Join(home, "bin/docker")}
}

var errNoProgram = &dservice.DockerCallError{Code: dservice.DockerCodeUnavailable, Err: errors.New("Docker is not installed on this computer")}

// program answers the docker command and the environment it runs in.
func program() (bin string, env []string, err error) {
	env = system.LoginEnviron(os.Environ())
	if bin, err = system.LookPathInEnv("docker", env); err == nil {
		return bin, env, nil
	}
	for _, place := range programPlaces() {
		if info, statErr := os.Stat(place); statErr == nil && !info.IsDir() {
			// Its credential helpers sit beside it.
			path := filepath.Dir(place) + string(os.PathListSeparator) + system.PathInEnv(env)
			return place, system.MergeEnv(env, map[string]string{"PATH": path}), nil
		}
	}
	return "", nil, errNoProgram
}

// command is one call of the docker command on an endpoint.
func command(ctx context.Context, e dservice.DockerEndpoint, args ...string) (*exec.Cmd, error) {
	bin, env, err := program()
	if err != nil {
		return nil, err
	}
	flags, err := endpointArgs(e)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, slices.Concat(flags, args)...)
	cmd.Env = append(env, "BUILDKIT_PROGRESS=plain", "DOCKER_CLI_HINTS=false", "NO_COLOR=1")
	// The owner's DOCKER_HOST and its like would compete with the endpoint
	// asked for.
	if e.ID != "" {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool {
			name, _, _ := strings.Cut(v, "=")
			return slices.Contains([]string{"DOCKER_CONTEXT", "DOCKER_HOST", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"}, name)
		})
	}
	cmd.WaitDelay = 3 * time.Second
	quiet(cmd)
	return cmd, nil
}

// output runs the docker command and answers its stdout; an error carries
// what it printed on stderr.
func output(ctx context.Context, e dservice.DockerEndpoint, args ...string) ([]byte, error) {
	cmd, err := command(ctx, e, args...)
	if err != nil {
		return nil, err
	}
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if msg := strings.TrimSpace(errs.String()); msg != "" {
			err = errors.New(msg)
		}
		return nil, explain(err)
	}
	return out.Bytes(), nil
}

const contextID = "context/"

// endpointArgs names an endpoint to the docker command.
func endpointArgs(e dservice.DockerEndpoint) ([]string, error) {
	if name, ok := strings.CutPrefix(e.ID, contextID); ok {
		return []string{"--context", name}, nil
	}
	if e.ID == "" {
		return nil, nil
	}
	flags := []string{"-H", e.Host}
	if e.Certs == "" {
		return flags, nil
	}
	certs, err := certFlags(e.Certs)
	return append(flags, certs...), err
}

// endpointOf names an address or a context. A local socket goes by its path,
// so the same Docker has one id whatever context it was found through.
func endpointOf(contextName, host string) dservice.DockerEndpoint {
	e := dservice.DockerEndpoint{ID: host, Name: contextName, Host: host}
	if !strings.HasPrefix(host, "unix://") && contextName != "" {
		e.ID = contextID + contextName
	}
	if e.Name == "" || e.Name == "default" {
		e.Name = "Docker"
	}
	if strings.HasPrefix(host, "unix:///run/user/") {
		e.Name = "Rootless Docker"
	}
	return e
}

// resolve finds the endpoint an id names; "" is the one the docker command
// itself would use.
func (e *Engine) resolve(ctx context.Context, id string) (dservice.DockerEndpoint, error) {
	if isHost(id) {
		if e.hosts == nil {
			return dservice.DockerEndpoint{}, errNoHosts
		}
		return e.hosts.Endpoint(ctx, id)
	}
	return resolve(ctx, id)
}

func resolve(ctx context.Context, id string) (dservice.DockerEndpoint, error) {
	if name, ok := strings.CutPrefix(id, contextID); ok {
		return inspectContext(ctx, name)
	}
	if id != "" {
		return endpointOf("", id), nil
	}
	if os.Getenv("DOCKER_CONTEXT") == "" {
		if host := os.Getenv("DOCKER_HOST"); host != "" {
			return dservice.DockerEndpoint{ID: host, Name: "Docker", Host: host}, nil
		}
	}
	e, err := inspectContext(ctx, "")
	if err != nil {
		return e, err
	}
	// Rootless Docker that is running while the regular one is not
	// reachable is the one that was set up for this user.
	if e.Host == defaultSocket && !reachable(e.Host) {
		if own := rootlessSocket(); own != "" && reachable(own) {
			return endpointOf("", own), nil
		}
	}
	return e, nil
}

func inspectContext(ctx context.Context, name string) (dservice.DockerEndpoint, error) {
	args := []string{"context", "inspect", "--format", "{{json .}}"}
	if name != "" {
		args = append(args, "--", name)
	}
	out, err := output(ctx, dservice.DockerEndpoint{}, args...)
	if err != nil {
		return dservice.DockerEndpoint{}, err
	}
	var c struct {
		Name      string
		Endpoints map[string]struct{ Host string }
	}
	if err := json.Unmarshal(out, &c); err != nil {
		return dservice.DockerEndpoint{}, err
	}
	return endpointOf(c.Name, c.Endpoints["docker"].Host), nil
}

const defaultSocket = "unix:///var/run/docker.sock"

// rootlessSocket is where rootless Docker listens for this user.
func rootlessSocket() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = filepath.Join("/run/user", uid())
	}
	return "unix://" + filepath.Join(dir, "docker.sock")
}

// Endpoints lists every Docker this computer knows: the contexts of the
// docker command, and the sockets that exist without one.
func (*Engine) Endpoints(ctx context.Context) []dservice.DockerEndpoint {
	var list []dservice.DockerEndpoint
	add := func(e dservice.DockerEndpoint) {
		if e.Host != "" && !slices.ContainsFunc(list, func(x dservice.DockerEndpoint) bool { return x.ID == e.ID }) {
			list = append(list, e)
		}
	}
	if out, err := output(ctx, dservice.DockerEndpoint{}, "context", "ls", "--format", "{{json .}}"); err == nil {
		for line := range strings.Lines(string(out)) {
			var c struct{ Name, DockerEndpoint string }
			if json.Unmarshal([]byte(line), &c) == nil {
				add(endpointOf(c.Name, c.DockerEndpoint))
			}
		}
	}
	if runtime.GOOS != "windows" {
		for _, host := range []string{defaultSocket, rootlessSocket()} {
			if socketExists(host) {
				add(endpointOf("", host))
			}
		}
	}
	return list
}

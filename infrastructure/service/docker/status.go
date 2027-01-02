package docker

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// execCommand is a helper program without a window of its own.
func execCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	quiet(cmd)
	return cmd
}

func uid() string { return strconv.Itoa(os.Getuid()) }

func socketExists(host string) bool {
	path, ok := strings.CutPrefix(host, "unix://")
	if !ok {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode()&fs.ModeSocket != 0
}

// reachable reports a socket this process may open and something answers on.
func reachable(host string) bool {
	return socketExists(host) && probe(host) == nil
}

type dockerInfo struct {
	OperatingSystem string
	OSType          string
	MemoryLimit     bool
	CpuCfsQuota     bool
	PidsLimit       bool
	NCPU            int
	MemTotal        int64
	SecurityOptions []string
}

// limits asks what this Docker enforces. Rootless Docker may enforce less
// until the next sign-in, so it is asked each time.
func (c *client) limits(ctx context.Context) (dservice.DockerLimits, error) {
	var in dockerInfo
	if err := c.call(ctx, http.MethodGet, "/info", nil, nil, &in); err != nil {
		return dservice.DockerLimits{}, err
	}
	return dservice.DockerLimits{Memory: in.MemoryLimit, CPU: in.CpuCfsQuota, Pids: in.PidsLimit}, nil
}

// statusTimeout bounds one look at a Docker.
const statusTimeout = 15 * time.Second

// Status looks at a Docker and says what stands between it and a thread.
func (e *Engine) Status(ctx context.Context, id string) dservice.DockerStatus {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out := dservice.DockerStatus{State: dservice.DockerError, Product: "Docker"}
	if _, _, err := program(); err != nil {
		out.State, out.Message = dservice.DockerMissing, err.Error()
		return out
	}
	c, err := e.client(ctx, id)
	if err != nil {
		out.Message = err.Error()
		return out
	}
	out.Endpoint = c.endpoint
	c.again()
	out.Remote = !onThisComputer(c.endpoint.Host)
	var v struct {
		Version  string
		Os       string
		Arch     string
		Platform struct{ Name string }
		// Components names the engine when it is not Docker's.
		Components []struct{ Name string }
	}
	if err := c.call(ctx, http.MethodGet, "/version", nil, nil, &v); err != nil {
		out.State, out.Message = dservice.DockerStopped, err.Error()
		if errors.Is(err, os.ErrPermission) {
			if out.State = dservice.DockerNoAccess; c.endpoint.MachineID == "" {
				out.State = access()
			}
		}
		if statusOf(err) != 0 {
			out.State = dservice.DockerError
			if strings.Contains(err.Error(), "HTTPS server") {
				out.Message = "this address wants an encrypted connection: name the folder with its certificates"
			}
		}
		return out
	}
	out.Version, out.Arch = v.Version, v.Arch
	if len(v.Components) > 0 && strings.Contains(v.Components[0].Name, "Podman") {
		out.Product = "Podman"
	}
	if v.Os == "windows" {
		out.State, out.Message = dservice.DockerWindowsContainers, "Docker runs Windows containers"
		return out
	}
	var in dockerInfo
	if err := c.call(ctx, http.MethodGet, "/info", nil, nil, &in); err != nil {
		out.Message = err.Error()
		return out
	}
	if strings.Contains(in.OperatingSystem, "Docker Desktop") {
		out.Product = "Docker Desktop"
	}
	out.Rootless = slices.ContainsFunc(in.SecurityOptions, func(s string) bool { return strings.HasPrefix(s, "name=rootless") })
	out.Limits = dservice.DockerLimits{Memory: in.MemoryLimit, CPU: in.CpuCfsQuota, Pids: in.PidsLimit}
	out.CPUs, out.Memory = in.NCPU, in.MemTotal
	// Every Docker in a virtual machine on this computer forwards
	// host.docker.internal to its loopback.
	out.HostLoopback = !out.Remote && (runtime.GOOS != "linux" || out.Product == "Docker Desktop")
	out.Group = runtime.GOOS == "linux" && !out.Rootless && !out.Remote && out.Product == "Docker" && os.Getuid() != 0
	out.State = dservice.DockerReady
	return out
}

const dockerGroup = "docker"

// access tells a user who was never let in from one this process does not
// know about yet: a process keeps the groups it started with.
func access() dservice.DockerState {
	g, err := user.LookupGroup(dockerGroup)
	if err != nil {
		return dservice.DockerNoAccess
	}
	me, err := user.Current()
	if err != nil {
		return dservice.DockerNoAccess
	}
	ids, err := me.GroupIds()
	if err != nil || !slices.Contains(ids, g.Gid) {
		return dservice.DockerNoAccess
	}
	gid, _ := strconv.Atoi(g.Gid)
	if mine, err := syscall.Getgroups(); err == nil && slices.Contains(mine, gid) {
		return dservice.DockerNoAccess // it has the group and is refused all the same
	}
	return dservice.DockerRelogin
}

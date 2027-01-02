package ssh

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// findDocker prints "ok <socket>" for the first Docker this account may use,
// or "denied <socket>" for one it may not. $1 is the only place to look when
// the owner named one.
const findDocker = `no=
for s in %s; do
  [ -S "$s" ] || continue
  if [ -r "$s" ] && [ -w "$s" ]; then printf 'ok %%s' "$s"; exit 0; fi
  no=$s
done
[ -n "$no" ] && printf 'denied %%s' "$no"
exit 0`

// dockerPlaces are where Docker listens: as the system's, as this account's
// own, and where Docker Desktop, Colima, and OrbStack put it on a Mac.
const dockerPlaces = `"${DOCKER_HOST#unix://}" /var/run/docker.sock "${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/docker.sock" "$HOME/.docker/run/docker.sock" "$HOME/.docker/desktop/docker.sock" "$HOME/.colima/default/docker.sock" "$HOME/.orbstack/run/docker.sock"`

// DialDocker opens a connection to the Docker that runs on the target.
// socket is its path there, "" for the one that is found.
func (p *Pool) DialDocker(ctx context.Context, target aggregate.SSHTarget, socket string) (net.Conn, error) {
	conn, err := p.Conn(ctx, target)
	if err != nil {
		return nil, err
	}
	if conn.windows {
		return nil, errors.New("Docker on a Windows machine is not reachable over SSH; add its address instead")
	}
	conn.mu.Lock()
	found := conn.docker[socket]
	conn.mu.Unlock()
	if found == "" {
		if found, err = conn.dockerSocket(ctx, socket); err != nil {
			return nil, err
		}
	}
	c, err := conn.client.DialContext(ctx, "unix", found)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if err != nil {
		delete(conn.docker, socket) // it may listen elsewhere next time
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("the connection to %s was refused: Docker may have stopped, or the SSH server forbids forwarding (AllowStreamLocalForwarding): %w", found, err)
	}
	if conn.docker == nil {
		conn.docker = map[string]string{}
	}
	conn.docker[socket] = found
	return c, nil
}

func (c *Conn) dockerSocket(ctx context.Context, socket string) (string, error) {
	places := dockerPlaces
	if socket != "" {
		places = quote(socket)
	}
	out, err := c.Output(ctx, fmt.Sprintf(findDocker, places), nil)
	if err != nil {
		return "", err
	}
	state, found, _ := strings.Cut(string(out), " ")
	switch {
	case state == "ok":
		return found, nil
	case state == "denied":
		return "", fmt.Errorf("%s may not use Docker there (%s): add the account to the docker group on that machine, or set up rootless Docker for it: %w",
			c.target.Spec().Username, found, fs.ErrPermission)
	case socket != "":
		return "", fmt.Errorf("there is no Docker at %s on that machine", socket)
	}
	return "", errors.New("no Docker runs on that machine, or its socket is in an unusual place")
}

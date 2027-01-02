package aggregate

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DockerHostPrefix starts the endpoint id of a saved host.
const DockerHostPrefix = "host/"

// DockerHostSpec says how a Docker elsewhere is reached: through a saved SSH
// machine, or at an address of its own.
type DockerHostSpec struct {
	Name string
	// MachineID is the SSH machine it runs on. Address is then the path of
	// Docker's socket there, empty for the one that is found.
	MachineID string
	// Address is "tcp://host:2376", "ssh://user@host", or a local socket.
	Address string
	// Certs is the folder on this computer with ca.pem, cert.pem, and
	// key.pem. A tcp address without it is not encrypted.
	Certs string
}

// DockerHost is one saved Docker that is not the docker command's own.
type DockerHost struct {
	id        string
	spec      DockerHostSpec
	createdAt time.Time
	updatedAt time.Time
}

// NewDockerHost builds a host. An empty id mints dhost_<random>.
func NewDockerHost(id string, spec DockerHostSpec, createdAt, updatedAt time.Time) (DockerHost, error) {
	vo, err := valueobject.NewID("dhost", id)
	if err != nil {
		return DockerHost{}, err
	}
	if spec, err = spec.normalized(); err != nil {
		return DockerHost{}, err
	}
	return DockerHost{id: vo.String(), spec: spec, createdAt: createdAt.UTC(), updatedAt: updatedAt.UTC()}, nil
}

func (h DockerHost) ID() string           { return h.id }
func (h DockerHost) Spec() DockerHostSpec { return h.spec }
func (h DockerHost) CreatedAt() time.Time { return h.createdAt }
func (h DockerHost) UpdatedAt() time.Time { return h.updatedAt }

// Endpoint is what templates, images, and containers there keep.
func (h DockerHost) Endpoint() string { return DockerHostPrefix + h.id }

// Open says that anyone who reaches the address can use this Docker, which
// is as good as root there.
func (h DockerHost) Open() bool {
	return h.spec.MachineID == "" && h.spec.Certs == "" && strings.HasPrefix(h.spec.Address, "tcp://")
}

// Configure applies an edit.
func (h *DockerHost) Configure(spec DockerHostSpec, now time.Time) error {
	next, err := spec.normalized()
	if err == nil {
		h.spec, h.updatedAt = next, now.UTC()
	}
	return err
}

func (s DockerHostSpec) normalized() (DockerHostSpec, error) {
	var err error
	if s.Name, err = dockerName(s.Name); err != nil {
		return s, err
	}
	s.MachineID, s.Address, s.Certs = strings.TrimSpace(s.MachineID), strings.TrimSpace(s.Address), strings.TrimSpace(s.Certs)
	if strings.ContainsFunc(s.Address+s.Certs, unicode.IsControl) {
		return s, errors.New("the address or the folder has a line break or control character")
	}
	if s.MachineID != "" {
		s.Certs = ""
		if s.Address = strings.TrimPrefix(s.Address, "unix://"); s.Address != "" && !path.IsAbs(s.Address) {
			return s, errors.New("write the socket as a path on that machine, like /var/run/docker.sock")
		}
		return s, nil
	}
	if s.Address, err = dockerAddress(s.Address, s.Certs != ""); err != nil {
		return s, err
	}
	if !strings.HasPrefix(s.Address, "tcp://") {
		s.Certs = ""
	}
	if s.Certs != "" && !filepath.IsAbs(s.Certs) {
		return s, errors.New("write the whole path of the folder with the certificates")
	}
	return s, nil
}

// dockerAddress reads an address as people write it: "server:2375", a path,
// or one with its scheme.
func dockerAddress(address string, tls bool) (string, error) {
	if address == "" {
		return "", errors.New("write Docker's address, like server.example.com:2376")
	}
	scheme, rest, found := strings.Cut(address, "://")
	switch {
	case !found && path.IsAbs(address):
		scheme, rest = "unix", address
	case !found:
		scheme, rest = "tcp", address
	}
	switch scheme = strings.ToLower(scheme); scheme {
	case "unix", "npipe":
		if !strings.HasPrefix(rest, "/") {
			return "", fmt.Errorf("%q is not the whole path of a socket", address)
		}
		return scheme + "://" + rest, nil
	case "tcp", "ssh":
	default:
		return "", fmt.Errorf("Docker is not reached over %s://; use tcp://, ssh://, or unix://", scheme)
	}
	u, err := url.Parse(scheme + "://" + strings.TrimSuffix(rest, "/"))
	host := ""
	if err == nil {
		host = u.Hostname()
	}
	// A name that starts with a dash would be read as a flag by ssh.
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsFunc(host, unicode.IsSpace) || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q is not an address like server.example.com:2376", address)
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("the port %s is out of range", port)
		}
	}
	if scheme == "ssh" {
		if _, secret := u.User.Password(); secret {
			return "", errors.New("leave the password out of the address; add an SSH machine to sign in with one")
		}
		return u.String(), nil
	}
	if u.User != nil || u.Path != "" {
		return "", fmt.Errorf("%q has more than a host and a port", address)
	}
	port := u.Port()
	if port == "" {
		port = "2375"
		if tls {
			port = "2376"
		}
	}
	return "tcp://" + net.JoinHostPort(host, port), nil
}

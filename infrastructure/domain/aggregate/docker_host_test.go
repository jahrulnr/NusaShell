package aggregate

import (
	"strings"
	"testing"
	"time"
)

func TestDockerHostAddresses(t *testing.T) {
	certs := t.TempDir()
	for _, tc := range []struct {
		address, certs, want string
		open                 bool
	}{
		{"server:2375", "", "tcp://server:2375", true},
		{"server", "", "tcp://server:2375", true},
		{"server", certs, "tcp://server:2376", false},
		{"10.0.0.4:4243", certs, "tcp://10.0.0.4:4243", false},
		{"[fd00::1]:2375", "", "tcp://[fd00::1]:2375", true},
		{"TCP://server:2375/", "", "tcp://server:2375", true},
		{"/run/user/1000/docker.sock", "", "unix:///run/user/1000/docker.sock", false},
		{"unix:///var/run/docker.sock", certs, "unix:///var/run/docker.sock", false},
		{"npipe:////./pipe/docker_engine", "", "npipe:////./pipe/docker_engine", false},
		{"ssh://me@server:2222", "", "ssh://me@server:2222", false},
	} {
		h, err := NewDockerHost("", DockerHostSpec{Name: "x", Address: tc.address, Certs: tc.certs}, time.Now(), time.Now())
		if err != nil {
			t.Errorf("%s: %v", tc.address, err)
			continue
		}
		if got := h.Spec().Address; got != tc.want || h.Open() != tc.open {
			t.Errorf("%s: got %s open=%v", tc.address, got, h.Open())
		}
		if !strings.HasPrefix(tc.want, "tcp://") && h.Spec().Certs != "" {
			t.Errorf("%s keeps certificates it has no use for", tc.address)
		}
	}
	for _, bad := range []string{"", "http://server:2375", "ssh://me:secret@server", "ssh://-oProxyCommand=x", "server:99999", "server:2375/v1", "tcp://", "a b:1", "unix://docker.sock", "-H:1"} {
		if h, err := NewDockerHost("", DockerHostSpec{Name: "x", Address: bad}, time.Now(), time.Now()); err == nil {
			t.Errorf("%q was taken as %s", bad, h.Spec().Address)
		}
	}
	h, err := NewDockerHost("", DockerHostSpec{Name: "x", MachineID: "ssh_1", Address: "unix:///var/run/docker.sock", Certs: certs}, time.Now(), time.Now())
	if err != nil || h.Spec().Address != "/var/run/docker.sock" || h.Spec().Certs != "" || h.Open() {
		t.Errorf("an SSH machine: %+v, %v", h.Spec(), err)
	}
	if _, err := NewDockerHost("", DockerHostSpec{Name: "x", MachineID: "ssh_1", Address: "docker.sock"}, time.Now(), time.Now()); err == nil {
		t.Error("a relative socket path was taken")
	}
}

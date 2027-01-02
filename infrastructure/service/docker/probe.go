package docker

import (
	"net"
	"strings"
	"time"
)

// probe opens a socket and lets it go.
func probe(host string) error {
	conn, err := net.DialTimeout("unix", strings.TrimPrefix(host, "unix://"), 2*time.Second)
	if err != nil {
		return err
	}
	return conn.Close()
}

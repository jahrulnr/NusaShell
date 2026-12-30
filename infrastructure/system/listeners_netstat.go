//go:build darwin || windows

package system

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// netstatListeners lists listening TCP ports from `netstat -an` — the
// portable answer on hosts without /proc. Holders stays empty: nothing
// cheap names the process, so every port answers "unreadable" and the
// domain rule opens only ports the turn printed.
func netstatListeners(ctx context.Context) ([]dservice.ListeningPort, error) {
	cmd := exec.CommandContext(ctx, "netstat", "-an") //nolint:gosec // fixed binary, no shell
	hideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	localField, listenWord := 3, "LISTEN" // macOS column layout
	if runtime.GOOS == "windows" {
		localField, listenWord = 1, "LISTENING"
	}
	var ports []dservice.ListeningPort
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) <= localField || !strings.HasPrefix(strings.ToLower(fields[0]), "tcp") {
			continue
		}
		if !strings.EqualFold(fields[len(fields)-1], listenWord) {
			continue
		}
		addr, port, ok := parseNetstatLocal(fields[localField])
		if !ok {
			continue
		}
		ports = append(ports, dservice.ListeningPort{Port: port, Addr: addr})
	}
	return ports, nil
}

// parseNetstatLocal reads the local-address column: "127.0.0.1:8080",
// "[::1]:8080", "*.8080" (macOS dot form), "::1.8080", "0.0.0.0:135".
func parseNetstatLocal(local string) (string, int, bool) {
	local = strings.TrimSpace(local)
	if local == "" || local == "*.*" {
		return "", 0, false
	}
	var host, portRaw string
	switch {
	case strings.HasPrefix(local, "["):
		end := strings.Index(local, "]:")
		if end < 0 {
			return "", 0, false
		}
		host, portRaw = local[1:end], local[end+2:]
	case strings.Count(local, ":") == 1:
		host, portRaw = local[:strings.LastIndexByte(local, ':')], local[strings.LastIndexByte(local, ':')+1:]
	case strings.Count(local, ":") > 1:
		// Bare IPv6 with a dot-separated port, macOS style: ::1.8080.
		if i := strings.LastIndexByte(local, '.'); i >= 0 {
			host, portRaw = local[:i], local[i+1:]
		} else {
			return "", 0, false
		}
	default:
		// IPv4 with a dot-separated port, macOS style: 127.0.0.1.8080.
		if i := strings.LastIndexByte(local, '.'); i >= 0 {
			host, portRaw = local[:i], local[i+1:]
		} else {
			return "", 0, false
		}
	}
	port, err := strconv.Atoi(portRaw)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, false
	}
	switch host {
	case "*", "", "::", "0.0.0.0":
		// The wildcard binds every interface; which family the socket
		// table meant matters only for the address it reports, and the
		// domain rule accepts either unspecified form.
		if strings.Contains(local, ":") {
			return "::", port, true
		}
		return "0.0.0.0", port, true
	}
	return host, port, true
}

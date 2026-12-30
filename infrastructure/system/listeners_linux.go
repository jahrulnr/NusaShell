//go:build linux

package system

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// portListeners answers the host's listening-port table from /proc on
// Linux: the socket table is two small files, and a holder is found by
// walking /proc/*/fd only for ports that are new — the scan the page
// watcher pays once a tool call has happened.
type portListeners struct{}

// NewPortListeners returns the host port table for this OS.
func NewPortListeners() dservice.PortListeners { return portListeners{} }

// procNetTCP is the procfs socket-table file for one address family.
var procNetTCP = []string{"/proc/net/tcp", "/proc/net/tcp6"}

// Listen lists the TCP ports accepting connections now.
func (portListeners) Listen(ctx context.Context) ([]dservice.ListeningPort, error) {
	var out []dservice.ListeningPort
	for _, path := range procNetTCP {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ports, err := listenProcNet(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, ports...)
	}
	return out, nil
}

// listenProcNet parses one /proc/net/tcp{,6} file: column 2 is the local
// "HEXIP:HEXPORT", column 4 the state — 0A is LISTEN.
func listenProcNet(path string) ([]dservice.ListeningPort, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []dservice.ListeningPort
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		local := fields[1]
		sep := strings.LastIndexByte(local, ':')
		if sep < 0 {
			continue
		}
		addr, err := parseProcIP(local[:sep], path)
		if err != nil {
			continue
		}
		port, err := strconv.ParseUint(local[sep+1:], 16, 16)
		if err != nil || port == 0 {
			continue
		}
		out = append(out, dservice.ListeningPort{Port: int(port), Addr: addr.String()})
	}
	return out, sc.Err()
}

// parseProcIP decodes the little-endian hex address /proc/net prints.
func parseProcIP(hexAddr, path string) (netip.Addr, error) {
	if strings.HasSuffix(path, "tcp6") {
		if len(hexAddr) != 32 {
			return netip.Addr{}, fmt.Errorf("bad tcp6 address %q", hexAddr)
		}
		var b [16]byte
		for i := 0; i < 4; i++ {
			word, err := strconv.ParseUint(hexAddr[i*8:i*8+8], 16, 32)
			if err != nil {
				return netip.Addr{}, err
			}
			// Each 32-bit word prints little-endian: its low byte is the
			// address's first byte of the group.
			b[i*4] = byte(word)
			b[i*4+1] = byte(word >> 8)
			b[i*4+2] = byte(word >> 16)
			b[i*4+3] = byte(word >> 24)
		}
		return netip.AddrFrom16(b), nil
	}
	if len(hexAddr) != 8 {
		return netip.Addr{}, fmt.Errorf("bad tcp address %q", hexAddr)
	}
	word, err := strconv.ParseUint(hexAddr, 16, 32)
	if err != nil {
		return netip.Addr{}, err
	}
	return netip.AddrFrom4([4]byte{byte(word), byte(word >> 8), byte(word >> 16), byte(word >> 24)}), nil
}

// socketInodeRe matches the "socket:[inode]" target of a /proc fd link.
const socketInodePrefix = "socket:["

// Holders answers the holder of each given port by walking /proc/*/fd
// once: inode → port comes from the socket table, pid → inode from the
// descriptor links. Only pids whose environment carries the marker or
// can be read at all are resolved; a port nobody readable holds stays
// absent from the map.
func (portListeners) Holders(ctx context.Context, ports []int) (map[int]dservice.PortHolder, error) {
	out := map[int]dservice.PortHolder{}
	if len(ports) == 0 {
		return out, nil
	}
	want := map[int]bool{}
	for _, p := range ports {
		want[p] = true
	}
	// inode → port, from both socket tables.
	inodePort := map[uint64]int{}
	for _, path := range procNetTCP {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := socketInodes(path, want, inodePort); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if len(inodePort) == 0 {
		return out, nil
	}
	// pid → inodes it holds, one pass over /proc.
	holders := map[int][]uint64{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", e.Name(), "fd"))
		if err != nil {
			continue // another user's process or already gone
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join("/proc", e.Name(), "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(target, socketInodePrefix) {
				continue
			}
			inode, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(target, socketInodePrefix), "]"), 10, 64)
			if err != nil {
				continue
			}
			if _, ok := inodePort[inode]; ok {
				holders[pid] = append(holders[pid], inode)
			}
		}
	}
	// pid → marker, read once per holder pid.
	markerOf := map[int]dservice.PortHolder{}
	for pid := range holders {
		markerOf[pid] = readPortHolder(pid)
	}
	for pid, inodes := range holders {
		h := markerOf[pid]
		for _, inode := range inodes {
			port := inodePort[inode]
			cur, seen := out[port]
			if !seen {
				out[port] = dservice.PortHolder{PID: pid, Marker: h.Marker, Readable: h.Readable}
				continue
			}
			// Several holders (SO_REUSEPORT): a readable marker beats an
			// unreadable one; the first readable wins otherwise.
			if h.Readable && !cur.Readable {
				out[port] = dservice.PortHolder{PID: pid, Marker: h.Marker, Readable: true}
			}
		}
	}
	return out, nil
}

// socketInodes records inode → port for every wanted port in one socket
// table. A port can own several inodes (SO_REUSEPORT).
func socketInodes(path string, want map[int]bool, inodePort map[uint64]int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		local := fields[1]
		sep := strings.LastIndexByte(local, ':')
		if sep < 0 {
			continue
		}
		port, err := strconv.ParseUint(local[sep+1:], 16, 16)
		if err != nil || !want[int(port)] {
			continue
		}
		inode, err := strconv.ParseUint(fields[9], 10, 64)
		if err != nil || inode == 0 {
			continue
		}
		inodePort[inode] = int(port)
	}
	return sc.Err()
}

// readPortHolder reads one process's NUSASHELL_WORK marker. The
// environment of another user's process is unreadable — that is the
// docker-proxy case the domain rule answers with "printed only".
func readPortHolder(pid int) dservice.PortHolder {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return dservice.PortHolder{PID: pid}
	}
	for _, kv := range strings.Split(string(raw), "\x00") {
		if v, ok := strings.CutPrefix(kv, dservice.AgentPageWorkEnv+"="); ok {
			return dservice.PortHolder{PID: pid, Marker: v, Readable: true}
		}
	}
	return dservice.PortHolder{PID: pid, Readable: true}
}

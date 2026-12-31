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
	"slices"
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

// procRoot is the procfs root the holder walk reads; a variable so
// tests can point it at a synthetic tree.
var procRoot = "/proc"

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
		var socketID uint64
		if inode, err := strconv.ParseUint(fields[9], 10, 64); err == nil {
			socketID = inode
		}
		out = append(out, dservice.ListeningPort{Port: int(port), Addr: addr.String(), SocketID: socketID})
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
		for i := range 4 {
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

// Holders answers the holder of each requested socket inode, keyed by
// the ListeningPort.SocketID the Listen snapshot assigned: every
// distinct PID holding that inode, in ascending PID order. An inode is
// first revalidated against the live socket tables — a socket replaced
// or re-bound since the snapshot is omitted rather than attributed
// stale. Listeners with SocketID zero are never keys.
func (portListeners) Holders(ctx context.Context, listeners []dservice.ListeningPort) (map[uint64][]dservice.PortHolder, error) {
	out := map[uint64][]dservice.PortHolder{}
	want := map[uint64]dservice.ListeningPort{}
	for _, l := range listeners {
		if l.SocketID != 0 {
			want[l.SocketID] = l
		}
	}
	if len(want) == 0 {
		return out, nil
	}
	// Re-read the socket tables: the inode must still listen on the
	// address and port its snapshot row reported.
	valid := map[uint64]bool{}
	for _, path := range procNetTCP {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := socketInodeStillValid(path, want, valid); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	for id := range want {
		if !valid[id] {
			delete(want, id)
		}
	}
	if len(want) == 0 {
		return out, nil
	}
	// inode → pids holding it, one pass over /proc.
	holders := map[uint64]map[int]bool{}
	entries, err := os.ReadDir(procRoot)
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
		fds, err := os.ReadDir(filepath.Join(procRoot, e.Name(), "fd"))
		if err != nil {
			continue // another user's process or already gone
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(procRoot, e.Name(), "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(target, socketInodePrefix) {
				continue
			}
			inode, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(target, socketInodePrefix), "]"), 10, 64)
			if err != nil {
				continue
			}
			if _, ok := want[inode]; ok {
				set := holders[inode]
				if set == nil {
					set = map[int]bool{}
					holders[inode] = set
				}
				set[pid] = true
			}
		}
	}
	// pid → marker, read once per holder pid.
	pidSet := map[int]bool{}
	for _, set := range holders {
		for pid := range set {
			pidSet[pid] = true
		}
	}
	markerOf := map[int]dservice.PortHolder{}
	for pid := range pidSet {
		markerOf[pid] = readPortHolder(pid)
	}
	for inode, pids := range holders {
		sorted := make([]int, 0, len(pids))
		for pid := range pids {
			sorted = append(sorted, pid)
		}
		slices.Sort(sorted)
		hs := make([]dservice.PortHolder, 0, len(sorted))
		for _, pid := range sorted {
			hs = append(hs, markerOf[pid])
		}
		out[inode] = hs
	}
	return out, nil
}

// socketInodeStillValid marks each wanted inode whose live socket-table
// row still listens on the address and port the snapshot reported.
func socketInodeStillValid(path string, want map[uint64]dservice.ListeningPort, valid map[uint64]bool) error {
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
		inode, err := strconv.ParseUint(fields[9], 10, 64)
		if err != nil || inode == 0 {
			continue
		}
		l, ok := want[inode]
		if !ok {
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
		if err != nil {
			continue
		}
		if addr.String() == l.Addr && int(port) == l.Port {
			valid[inode] = true
		}
	}
	return sc.Err()
}

// readPortHolder reads one process's NUSASHELL_WORK marker. The
// environment of another user's process is unreadable — that is the
// docker-proxy case the domain rule answers with "printed only".
func readPortHolder(pid int) dservice.PortHolder {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return dservice.PortHolder{PID: pid}
	}
	for kv := range strings.SplitSeq(string(raw), "\x00") {
		if v, ok := strings.CutPrefix(kv, dservice.AgentPageWorkEnv+"="); ok {
			return dservice.PortHolder{PID: pid, Marker: v, Readable: true}
		}
	}
	return dservice.PortHolder{PID: pid, Readable: true}
}

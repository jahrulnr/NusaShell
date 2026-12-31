package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// procNetTCPSample mirrors /proc/net/tcp's column layout: sl, local
// address, rem address, state, queues, inode among them. 0A is LISTEN.
const procNetTCPSample = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0
   1: 00000000:0482 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 23456 1 0000000000000000 100 0 0 10 0
   2: 0100007F:1F91 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 34567 1 0000000000000000 20 4 30 10 -1
`

func TestListenProcNetListsOnlyListeners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tcp")
	if err := os.WriteFile(path, []byte(procNetTCPSample), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listenProcNet(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("listeners = %v, want 2", got)
	}
	// 0x1F90 = 8080 on 127.0.0.1; 0x0482 = 1154 on 0.0.0.0. The 01-state
	// row (connected socket on 8081) must not appear.
	if got[0].Port != 8080 || got[0].Addr != "127.0.0.1" || got[0].SocketID != 12345 {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Port != 1154 || got[1].Addr != "0.0.0.0" || got[1].SocketID != 23456 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestListenProcNetSamePortDistinctAddrsDistinctSocketIDs(t *testing.T) {
	// Two LISTEN rows on port 8080 (0x1F90) at 127.0.0.1 and 127.0.0.2 —
	// the same-port/different-address case the watcher must tell apart.
	path := filepath.Join(t.TempDir(), "tcp")
	body := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0200007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 23456 1 0000000000000000 100 0 0 10 0
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listenProcNet(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("listeners = %v, want 2", got)
	}
	if got[0].Addr != "127.0.0.1" || got[0].SocketID != 12345 {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Addr != "127.0.0.2" || got[1].SocketID != 23456 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestListenProcNetTCP6DistinctSocketIDs(t *testing.T) {
	// ::1 and the IPv4-mapped ::ffff:127.0.0.1 on the same port keep
	// their distinct addresses and inodes.
	path := filepath.Join(t.TempDir(), "tcp6")
	body := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1 0000000000000000 100 0 0 10 0
   1: 0000000000000000FFFF00000100007F:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 222 1 0000000000000000 100 0 0 10 0
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listenProcNet(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("listeners = %v, want 2", got)
	}
	if got[0].Addr != "::1" || got[0].Port != 9000 || got[0].SocketID != 111 {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Addr != "::ffff:127.0.0.1" || got[1].Port != 9000 || got[1].SocketID != 222 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestListenProcNetBadInodeKeepsListener(t *testing.T) {
	// A zero or malformed inode column yields SocketID 0 but must not
	// drop a listener the parser previously accepted.
	path := filepath.Join(t.TempDir(), "tcp")
	body := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 0 1 0000000000000000 100 0 0 10 0
   1: 00000000:0482 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 bogus 1 0000000000000000 100 0 0 10 0
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listenProcNet(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("listeners = %v, want 2", got)
	}
	if got[0].SocketID != 0 || got[1].SocketID != 0 {
		t.Fatalf("socket IDs = %+v, want zero", got)
	}
}

func TestListenProcNetTCP6(t *testing.T) {
	// ::1 port 9000 in tcp6's little-endian-per-word hex.
	path := filepath.Join(t.TempDir(), "tcp6")
	line := "   0: 00000000000000000000000001000000:2328 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1 0000000000000000 100 0 0 10 0\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listenProcNet(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Port != 9000 || got[0].Addr != "::1" {
		t.Fatalf("tcp6 = %+v", got)
	}
}

// withProcFS points the holder walk at a synthetic proc tree for the
// test's duration: procNetTCP at the given socket-table files (empty
// skips that family) and procRoot at a fresh temp dir.
func withProcFS(t *testing.T, tcp, tcp6 string) string {
	t.Helper()
	root := t.TempDir()
	oldRoot, oldNet := procRoot, procNetTCP
	procRoot = root
	var paths []string
	if tcp != "" {
		paths = append(paths, tcp)
	}
	if tcp6 != "" {
		paths = append(paths, tcp6)
	}
	procNetTCP = paths
	t.Cleanup(func() { procRoot, procNetTCP = oldRoot, oldNet })
	return root
}

func writeProcNet(t *testing.T, rows ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tcp")
	body := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" + rows[0]
	for _, r := range rows[1:] {
		body += r
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// procListenRow renders one LISTEN row of /proc/net/tcp: hexaddr is the
// little-endian address, hexport the port, inode the socket inode.
func procListenRow(hexaddr, hexport string, inode uint64) string {
	return fmt.Sprintf("   0: %s:%s 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 %d 1 0000000000000000 100 0 0 10 0\n", hexaddr, hexport, inode)
}

// procPID creates a fake /proc/<pid> holding the given socket inodes
// and carrying the given NUSASHELL_WORK marker ("" leaves environ
// absent, like an unreadable process).
func procPID(t *testing.T, root string, pid int, marker string, inodes ...uint64) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, ino := range inodes {
		if err := os.Symlink(fmt.Sprintf("socket:[%d]", ino), filepath.Join(dir, "fd", strconv.Itoa(i+3))); err != nil {
			t.Fatal(err)
		}
	}
	if marker != "" {
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(marker+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHoldersSeparatesSamePortAddrsBySocketID(t *testing.T) {
	// Port 8080 listens on both 127.0.0.1 (inode 100) and 127.0.0.2
	// (inode 200); inode 100 has two holder pids. Each socket reports
	// only its own pids, in ascending pid order.
	tcp := writeProcNet(t,
		procListenRow("0100007F", "1F90", 100),
		procListenRow("0200007F", "1F90", 200),
	)
	root := withProcFS(t, tcp, "")
	procPID(t, root, 3000, "NUSASHELL_WORK=conv:a", 100)
	procPID(t, root, 1000, "NUSASHELL_WORK=conv:a2", 100)
	procPID(t, root, 2000, "NUSASHELL_WORK=conv:b", 200)

	got, err := portListeners{}.Holders(context.Background(), []dservice.ListeningPort{
		{Port: 8080, Addr: "127.0.0.1", SocketID: 100},
		{Port: 8080, Addr: "127.0.0.2", SocketID: 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs100 := got[100]
	if len(hs100) != 2 || hs100[0].PID != 1000 || hs100[1].PID != 3000 {
		t.Fatalf("inode 100 holders = %+v, want pids 1000,3000 in order", hs100)
	}
	if hs100[0].Marker != "conv:a2" || hs100[1].Marker != "conv:a" {
		t.Fatalf("inode 100 markers = %+v", hs100)
	}
	hs200 := got[200]
	if len(hs200) != 1 || hs200[0].PID != 2000 || hs200[0].Marker != "conv:b" {
		t.Fatalf("inode 200 holders = %+v, want only pid 2000 conv:b — no marker borrowed", hs200)
	}
}

func TestHoldersOmitsReplacedOrMissingSocket(t *testing.T) {
	// The snapshot saw inode 100 on 127.0.0.1:8080, but the live table
	// now has that inode on 127.0.0.2 — and inode 300 is gone entirely.
	tcp := writeProcNet(t,
		procListenRow("0200007F", "1F90", 100),
	)
	root := withProcFS(t, tcp, "")
	procPID(t, root, 1000, "NUSASHELL_WORK=conv:a", 100, 300)

	got, err := portListeners{}.Holders(context.Background(), []dservice.ListeningPort{
		{Port: 8080, Addr: "127.0.0.1", SocketID: 100},
		{Port: 8080, Addr: "127.0.0.1", SocketID: 300},
		{Port: 8080, Addr: "127.0.0.1", SocketID: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("holders = %+v, want every stale/zero socket omitted", got)
	}
}

func TestHoldersHonorsContextCancel(t *testing.T) {
	tcp := writeProcNet(t, procListenRow("0100007F", "1F90", 100))
	withProcFS(t, tcp, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := portListeners{}.Holders(ctx, []dservice.ListeningPort{
		{Port: 8080, Addr: "127.0.0.1", SocketID: 100},
	})
	if err == nil {
		t.Fatal("canceled context must abort Holders")
	}
}

package system

import (
	"os"
	"path/filepath"
	"testing"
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
	if got[0].Port != 8080 || got[0].Addr != "127.0.0.1" {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Port != 1154 || got[1].Addr != "0.0.0.0" {
		t.Fatalf("second = %+v", got[1])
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

func TestSocketInodesMapsOnlyWantedPorts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tcp")
	if err := os.WriteFile(path, []byte(procNetTCPSample), 0o600); err != nil {
		t.Fatal(err)
	}
	inodePort := map[uint64]int{}
	want := map[int]bool{8080: true}
	if err := socketInodes(path, want, inodePort); err != nil {
		t.Fatal(err)
	}
	if len(inodePort) != 1 || inodePort[12345] != 8080 {
		t.Fatalf("inodePort = %v", inodePort)
	}
}

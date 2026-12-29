//go:build linux

package system

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// A fake journalctl prints the records a real journal holds for a coredump,
// a kernel OOM kill (with its paired segfault-free lines), an oomd kill, and
// a segfault the coredump handler also recorded.
func TestJournalCrashLogReadsRecords(t *testing.T) {
	if containerized() != "" {
		t.Skip("the reader reports a container as unavailable")
	}
	dir := t.TempDir()
	records := `{"__CURSOR":"c1","__REALTIME_TIMESTAMP":"1796000000000001","MESSAGE_ID":"fc2e22bc6ee647b6b90729ab34a250b1","COREDUMP_COMM":"python3","COREDUMP_EXE":"/usr/bin/python3.13","COREDUMP_PID":"77","COREDUMP_SIGNAL_NAME":"SIGSEGV","MESSAGE":"Process 77 (python3) dumped core."}
{"__CURSOR":"c2","__REALTIME_TIMESTAMP":"1796000000000002","_TRANSPORT":"kernel","MESSAGE":"python3[77]: segfault at 0 ip 0 sp 0 error 4"}
{"__CURSOR":"c3","__REALTIME_TIMESTAMP":"1796000000000003","_TRANSPORT":"kernel","MESSAGE":"Out of memory: Killed process 4242 (node) total-vm:1kB, anon-rss:1kB, UID:1000 pgtables:1kB oom_score_adj:0"}
{"__CURSOR":"c4","__REALTIME_TIMESTAMP":"1796000000000004","_TRANSPORT":"kernel","MESSAGE":"usb 1-1: new device"}
{"__CURSOR":"c5","__REALTIME_TIMESTAMP":"1796000000000005","SYSLOG_IDENTIFIER":"systemd-oomd","MESSAGE":"Killed /user.slice/user-1000.slice/user@1000.service/app.slice/app-chrome.scope due to memory pressure for /user.slice being 80% > 50% for > 20s with reclaim activity"}
{"__CURSOR":"c0","__REALTIME_TIMESTAMP":"1795999999000000","_TRANSPORT":"kernel","MESSAGE":"Out of memory: Killed process 1 (old) total-vm:1kB"}
`
	if err := os.WriteFile(filepath.Join(dir, "records"), []byte(records), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n/bin/cat " + filepath.Join(dir, "records") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "journalctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	got, limit, err := NewHostCrashLog().Since(context.Background(), time.UnixMicro(1796000000000000))
	if err != nil {
		t.Fatal(err)
	}
	if (limit == "") != readsSystemJournal() {
		t.Fatalf("limit %q does not match the reader's groups", limit)
	}
	want := []struct {
		kind    dservice.HostCrashKind
		process string
		pid     int
	}{{dservice.CrashApp, "python3", 77}, {dservice.CrashOOM, "node", 4242}, {dservice.CrashOOM, "app-chrome.scope", 0}}
	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Process != w.process || got[i].PID != w.pid {
			t.Fatalf("record %d = %+v, want %+v", i, got[i], w)
		}
	}
	if got[0].Detail != "killed by SIGSEGV (/usr/bin/python3.13)" {
		t.Fatalf("coredump detail = %q", got[0].Detail)
	}
}

func TestJournalCrashLogWithoutJournal(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, _, err := NewHostCrashLog().Since(context.Background(), time.Now()); err == nil {
		t.Fatal("no journalctl must be unavailable")
	}
}

func TestBootTime(t *testing.T) {
	at, err := BootTime()
	if err != nil || at.IsZero() || at.After(time.Now()) {
		t.Fatalf("boot time = %v, %v", at, err)
	}
}

// InContainer reads the `container` environment variable systemd-nspawn
// and lxc set, beside the marker files and the cgroup names.
func TestInContainerReadsTheContainerEnv(t *testing.T) {
	if InContainer() {
		t.Skip("this host already reports itself a container (markers or cgroup name)")
	}
	t.Setenv("container", "")
	if InContainer() {
		t.Fatal("an empty container variable is not a container")
	}
	t.Setenv("container", "lxc")
	if !InContainer() {
		t.Fatal("container=lxc must count as a container")
	}
}

//go:build linux

package system

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// journalCrashLog reads crash records from the systemd journal: coredumps
// (systemd-coredump), memory-pressure kills (systemd-oomd), and the kernel's
// own OOM-killer and segfault lines.
type journalCrashLog struct{}

// NewHostCrashLog is this platform's crash log reader.
func NewHostCrashLog() dservice.HostCrashLog { return journalCrashLog{} }

func (journalCrashLog) Name() string { return "systemd journal" }

// coredumpMessageID is systemd-coredump's catalog id for "process dumped core".
const coredumpMessageID = "fc2e22bc6ee647b6b90729ab34a250b1"

var (
	kernelOOM      = regexp.MustCompile(`Killed process (\d+) \(([^)]+)\)`)
	kernelSegfault = regexp.MustCompile(`^(\S+?)\[(\d+)\]: segfault at`)
)

// journalReadLimit bounds one read, so a first read after a long downtime
// cannot flood the event.
const journalReadLimit = "2000"

func (journalCrashLog) Since(ctx context.Context, t time.Time) ([]dservice.HostCrash, string, error) {
	if reason := containerized(); reason != "" {
		return nil, "", errors.New(reason)
	}
	bin, err := exec.LookPath("journalctl")
	if err != nil {
		return nil, "", errors.New("journalctl is not installed; this host keeps no systemd journal")
	}
	args := []string{"-o", "json", "--no-pager", "-n", journalReadLimit, "--since", "@" + strconv.FormatInt(t.Unix(), 10),
		"MESSAGE_ID=" + coredumpMessageID, "+", "SYSLOG_IDENTIFIER=systemd-oomd", "+", "_TRANSPORT=kernel"}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...) //nolint:gosec // fixed binary and arguments
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, "", fmt.Errorf("journalctl failed: %s", strings.TrimSpace(firstNonEmpty(stderr.String(), err.Error())))
	}
	// journalctl only hints at a partial view when nothing matched, so the
	// reader's groups decide it.
	limit := ""
	if !readsSystemJournal() {
		limit = "Only this user's part of the journal is readable — kernel OOM kills and system services are not visible. Add the NusaShell user to the systemd-journal group to see them."
	}
	var crashes []dservice.HostCrash
	coredumped := map[int]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var e map[string]any
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		str := func(k string) string { s, _ := e[k].(string); return s }
		usec, _ := strconv.ParseInt(str("__REALTIME_TIMESTAMP"), 10, 64)
		at := time.UnixMicro(usec)
		if !at.After(t) {
			continue
		}
		c := dservice.HostCrash{ID: str("__CURSOR"), At: at}
		msg := str("MESSAGE")
		switch {
		case str("MESSAGE_ID") == coredumpMessageID:
			c.Kind = dservice.CrashApp
			c.Process = firstNonEmpty(str("COREDUMP_COMM"), str("COREDUMP_EXE"))
			c.PID, _ = strconv.Atoi(str("COREDUMP_PID"))
			c.Detail = "dumped core"
			if sig := str("COREDUMP_SIGNAL_NAME"); sig != "" {
				c.Detail = "killed by " + sig
			}
			if exe := str("COREDUMP_EXE"); exe != "" {
				c.Detail += " (" + exe + ")"
			}
			coredumped[c.PID] = true
		case str("SYSLOG_IDENTIFIER") == "systemd-oomd":
			if !strings.HasPrefix(msg, "Killed ") {
				continue
			}
			c.Kind = dservice.CrashOOM
			unit, _, _ := strings.Cut(strings.TrimPrefix(msg, "Killed "), " ")
			c.Process = unit[strings.LastIndex(unit, "/")+1:]
			c.Detail = msg
		default:
			if m := kernelOOM.FindStringSubmatch(msg); m != nil {
				c.Kind = dservice.CrashOOM
				c.PID, _ = strconv.Atoi(m[1])
				c.Process = m[2]
				c.Detail, _, _ = strings.Cut(msg, ", UID")
			} else if m := kernelSegfault.FindStringSubmatch(msg); m != nil {
				c.Kind = dservice.CrashApp
				c.Process = m[1]
				c.PID, _ = strconv.Atoi(m[2])
				c.Detail = "segfault"
			} else {
				continue
			}
		}
		crashes = append(crashes, c)
	}
	// A segfault the coredump handler also recorded is one crash.
	kept := crashes[:0]
	for _, c := range crashes {
		if c.Detail == "segfault" && coredumped[c.PID] {
			continue
		}
		kept = append(kept, c)
	}
	return kept, limit, nil
}

// readsSystemJournal reports whether this process may read the system part of
// the journal: root, or a member of a group journald grants it to.
func readsSystemJournal() bool {
	if os.Geteuid() == 0 {
		return true
	}
	gids, err := os.Getgroups()
	if err != nil {
		return false
	}
	for _, name := range []string{"systemd-journal", "adm", "wheel"} {
		g, err := user.LookupGroup(name)
		if err != nil {
			continue
		}
		for _, gid := range gids {
			if strconv.Itoa(gid) == g.Gid {
				return true
			}
		}
	}
	return false
}

// containerized says why the host log is out of sight when NusaShell runs in
// a container, "" otherwise.
func containerized() string {
	if InContainer() {
		return "NusaShell runs in a container, where the host's crash log is not visible. A container restart still shows as an unclean exit."
	}
	return ""
}

// InContainer recognizes common Linux container markers and cgroups: the
// marker files, the `container` environment variable systemd-nspawn and
// lxc set, and a container name in this process's own cgroup.
func InContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	if strings.TrimSpace(os.Getenv("container")) != "" {
		return true
	}
	if raw, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		s := string(raw)
		for _, k := range []string{"docker", "kubepods", "containerd", "lxc"} {
			if strings.Contains(s, k) {
				return true
			}
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// BootTime is when the host last booted.
func BootTime() (time.Time, error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			sec, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(sec, 0), nil
		}
	}
	return time.Time{}, errors.New("no boot time in /proc/stat")
}

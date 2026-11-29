//go:build darwin

package system

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// diagnosticCrashLog reads the crash reports macOS writes to
// DiagnosticReports: app crashes (.ips, .crash), kernel panics (.panic and
// panic .ips), and Jetsam memory-pressure kills.
type diagnosticCrashLog struct{}

// NewHostCrashLog is this platform's crash log reader.
func NewHostCrashLog() dservice.HostCrashLog { return diagnosticCrashLog{} }

func (diagnosticCrashLog) Name() string { return "macOS DiagnosticReports" }

// reportStamp ends a report's file name: Safari-2026-11-29-101500.ips.
var reportStamp = regexp.MustCompile(`[-_]\d{4}-\d{2}-\d{2}-\d{6}.*$`)

func (diagnosticCrashLog) Since(_ context.Context, t time.Time) ([]dservice.HostCrash, string, error) {
	home, _ := os.UserHomeDir()
	dirs := []string{"/Library/Logs/DiagnosticReports"}
	if home != "" {
		dirs = append([]string{filepath.Join(home, "Library", "Logs", "DiagnosticReports")}, dirs...)
	}
	var crashes []dservice.HostCrash
	read, denied := 0, 0
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				denied++
			}
			continue
		}
		read++
		for _, ent := range entries {
			info, err := ent.Info()
			if err != nil || ent.IsDir() || !info.ModTime().After(t) {
				continue
			}
			name := ent.Name()
			path := filepath.Join(dir, name)
			c := dservice.HostCrash{ID: path, At: info.ModTime(), Process: reportStamp.ReplaceAllString(strings.TrimSuffix(name, filepath.Ext(name)), "")}
			switch ext := filepath.Ext(name); {
			case strings.HasPrefix(name, "JetsamEvent"):
				c.Kind, c.Process, c.Detail = dservice.CrashOOM, "", "Jetsam killed processes under memory pressure"
			case ext == ".panic" || strings.HasPrefix(name, "Kernel") || strings.HasPrefix(name, "panic"):
				c.Kind, c.Process, c.Detail = dservice.CrashKernel, "kernel", "kernel panic"
			case ext == ".crash":
				c.Kind, c.Detail = dservice.CrashApp, "crashed"
			case ext == ".ips":
				head := ipsHeader(path)
				switch head.BugType {
				case "109", "309":
					c.Kind, c.Detail = dservice.CrashApp, "crashed"
				case "210":
					c.Kind, c.Process, c.Detail = dservice.CrashKernel, "kernel", "kernel panic"
				case "298":
					c.Kind, c.Process, c.Detail = dservice.CrashOOM, "", "Jetsam killed processes under memory pressure"
				default:
					continue
				}
				if head.AppName != "" && c.Kind == dservice.CrashApp {
					c.Process = head.AppName
				}
			default:
				continue
			}
			crashes = append(crashes, c)
		}
	}
	if read == 0 {
		return nil, "", errors.New("no DiagnosticReports folder is readable")
	}
	sort.Slice(crashes, func(i, j int) bool { return crashes[i].At.Before(crashes[j].At) })
	limit := ""
	if denied > 0 {
		limit = "The system DiagnosticReports folder is not readable by this user; only this user's crash reports are visible."
	}
	return crashes, limit, nil
}

type ipsHead struct {
	BugType string `json:"bug_type"`
	AppName string `json:"app_name"`
}

// ipsHeader reads the one-line JSON header an .ips report starts with.
func ipsHeader(path string) ipsHead {
	var h ipsHead
	f, err := os.Open(path)
	if err != nil {
		return h
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	if sc.Scan() {
		_ = json.Unmarshal(sc.Bytes(), &h)
	}
	return h
}

// BootTime is when the host last booted.
func BootTime() (time.Time, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(tv.Sec, int64(tv.Usec)*1000), nil
}

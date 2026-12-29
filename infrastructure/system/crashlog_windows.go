//go:build windows

package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// eventLogCrashLog reads crash records from the Windows Event Log through
// wevtutil: Application Error and Application Hang (Application log), and
// Kernel-Power 41, unexpected shutdown 6008, bug check 1001, and low virtual
// memory 2004 (System log).
type eventLogCrashLog struct{}

// NewHostCrashLog is this platform's crash log reader.
func NewHostCrashLog() dservice.HostCrashLog { return eventLogCrashLog{} }

func (eventLogCrashLog) Name() string { return "Windows Event Log" }

func (eventLogCrashLog) Since(ctx context.Context, t time.Time) ([]dservice.HostCrash, string, error) {
	since := t.UTC().Format("2006-01-02T15:04:05.000Z")
	queries := []struct{ log, ids string }{
		{"Application", "EventID=1000 or EventID=1002"},
		{"System", "EventID=41 or EventID=6008 or EventID=1001 or EventID=2004"},
	}
	var crashes []dservice.HostCrash
	var failures []string
	for _, q := range queries {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		cmd := exec.CommandContext(cctx, "wevtutil", "qe", q.log, "/f:xml", "/c:500",
			fmt.Sprintf("/q:*[System[(%s) and TimeCreated[@SystemTime>'%s']]]", q.ids, since))
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		cancel()
		if err != nil {
			failures = append(failures, q.log+": "+strings.TrimSpace(firstNonEmpty(stderr.String(), err.Error())))
			continue
		}
		all, err := decodeEventLog(out)
		if err != nil {
			failures = append(failures, q.log+": "+err.Error())
			continue
		}
		for _, e := range all {
			at, err := time.Parse(time.RFC3339Nano, e.System.TimeCreated.SystemTime)
			if err != nil || !at.After(t) {
				continue
			}
			c := dservice.HostCrash{ID: q.log + ":" + e.System.RecordID, At: at}
			provider := e.System.Provider.Name
			switch e.System.EventID {
			case 1000:
				c.Kind, c.Process = dservice.CrashApp, e.data("AppName", 0)
				c.Detail = "crashed in " + firstNonEmpty(e.data("ModuleName", 3), "an unknown module")
				if code := e.data("ExceptionCode", 6); code != "" {
					c.Detail += " (exception " + code + ")"
				}
			case 1002:
				c.Kind, c.Process, c.Detail = dservice.CrashApp, e.data("AppName", 0), "stopped responding and was closed"
			case 41:
				c.Kind, c.Process, c.Detail = dservice.CrashShutdown, "", "the system rebooted without cleanly shutting down first"
			case 6008:
				c.Kind, c.Process, c.Detail = dservice.CrashShutdown, "", "the previous system shutdown was unexpected"
			case 1001:
				if !strings.Contains(provider, "WER-SystemErrorReporting") && provider != "BugCheck" {
					continue
				}
				c.Kind, c.Process, c.Detail = dservice.CrashKernel, "kernel", "the computer rebooted from a bug check (blue screen)"
			case 2004:
				c.Kind, c.Process, c.Detail = dservice.CrashOOM, "", "Windows detected low virtual memory"
			default:
				continue
			}
			crashes = append(crashes, c)
		}
	}
	if len(failures) == len(queries) {
		return nil, "", errors.New("the Event Log could not be read: " + strings.Join(failures, "; "))
	}
	sort.Slice(crashes, func(i, j int) bool { return crashes[i].At.Before(crashes[j].At) })
	limit := ""
	if len(failures) > 0 {
		limit = "Part of the Event Log could not be read: " + strings.Join(failures, "; ")
	}
	return crashes, limit, nil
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
	return time.Now().Add(-windows.DurationSinceBoot()), nil
}

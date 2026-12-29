//go:build windows

package system

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// eventLogShutdownLog reads how the previous Windows shutdown ended from the
// System log: 6006 and 1074 are stops the OS or a process initiated, 41 and
// 6008 are the records a crash or power loss leaves.
type eventLogShutdownLog struct{}

// NewHostShutdownLog is this platform's shutdown-ending reader.
func NewHostShutdownLog() dservice.HostShutdownLog { return eventLogShutdownLog{} }

func (eventLogShutdownLog) Name() string { return "Windows Event Log" }

func (l eventLogShutdownLog) Ending(ctx context.Context, since, until time.Time) (dservice.ShutdownEnding, error) {
	if until.Before(since) {
		until = since
	}
	sinceText := since.UTC().Format("2006-01-02T15:04:05.000Z")
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "wevtutil", "qe", "System", "/f:xml", "/c:500",
		fmt.Sprintf("/q:*[System[(EventID=6006 or EventID=1074 or EventID=41 or EventID=6008) and TimeCreated[@SystemTime>'%s']]]", sinceText))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return dservice.ShutdownUnknown, fmt.Errorf("wevtutil: %s", strings.TrimSpace(firstNonEmpty(stderr.String(), err.Error())))
	}
	events, err := decodeEventLog(out)
	if err != nil {
		return dservice.ShutdownUnknown, err
	}
	return shutdownEnding(events, since, until), nil
}

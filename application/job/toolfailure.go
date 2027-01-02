package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ToolFailureText is the owner- and model-readable shape of a tool failure.
// The raw error stays in diagnostics; this text says what the failure means
// without Go type or package noise. The first matching class wins.
func ToolFailureText(err error) string {
	if timeout, ok := errors.AsType[*dservice.ToolTimeout](err); ok {
		return fmt.Sprintf("timed out: waited %s for %s to answer. The target or this host may be busy; try again, or give it more time first.", timeout.Wait, timeout.What)
	}
	if errors.Is(err, context.Canceled) {
		return "canceled before it finished"
	}
	// Which machine could not be reached matters more than how: the model
	// must not take it for a failure of the target it was talking to.
	if machine, ok := errors.AsType[*dservice.SSHConnectError](err); ok {
		return "error: cannot use the SSH machine " + strconv.Quote(machine.Machine) + ": " + strings.TrimPrefix(ToolFailureText(machine.Err), "error: ")
	}
	// Docker's own errors are written for people already.
	if box, ok := errors.AsType[*dservice.DockerUseError](err); ok {
		return "error: " + box.Error()
	}
	if call, ok := errors.AsType[*dservice.DockerCallError](err); ok {
		return "error: " + call.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out: the tool's own time limit ran out before it finished. The target or this host may be busy; try again."
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.Name != "" {
		return "could not resolve " + dns.Name
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		var op *net.OpError
		if errors.As(err, &op) && op.Addr != nil {
			return "connection refused (" + op.Addr.String() + ")"
		}
		return "connection refused"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "the network timed out"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return "the connection closed before the answer finished"
	}
	if appErr, ok := errors.AsType[apperror.IAppError](err); ok && appErr.Error() != "" {
		return "error: " + appErr.Error()
	}
	return "error: " + err.Error()
}

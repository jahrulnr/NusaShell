package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestToolFailureText(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9}, Err: syscall.ECONNREFUSED}
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"tool timeout", &dservice.ToolTimeout{What: "the browser", Wait: 15 * time.Second, Err: context.DeadlineExceeded}, "timed out: waited 15s for the browser to answer. The target or this host may be busy; try again, or give it more time first."},
		{"wrapped tool timeout", fmt.Errorf("browser call: %w", &dservice.ToolTimeout{What: "the browser", Wait: 15 * time.Second, Err: context.DeadlineExceeded}), "timed out: waited 15s for the browser to answer. The target or this host may be busy; try again, or give it more time first."},
		{"deadline", context.DeadlineExceeded, "timed out: the tool's own time limit ran out before it finished. The target or this host may be busy; try again."},
		{"canceled", context.Canceled, "canceled before it finished"},
		{"dns", &net.DNSError{Name: "example.test"}, "could not resolve example.test"},
		{"connection refused address", refused, "connection refused (127.0.0.1:9)"},
		{"connection refused", syscall.ECONNREFUSED, "connection refused"},
		{"network timeout", &net.DNSError{IsTimeout: true}, "the network timed out"},
		{"unexpected eof", io.ErrUnexpectedEOF, "the connection closed before the answer finished"},
		{"eof", io.EOF, "the connection closed before the answer finished"},
		{"application error", apperror.New(503, "the browser is unavailable", errors.New("raw cause")), "error: the browser is unavailable"},
		{"machine refused", fmt.Errorf("exec: %w", &dservice.SSHConnectError{Machine: "box", Err: refused}), `error: cannot use the SSH machine "box": connection refused (127.0.0.1:9)`},
		{"machine with its own reason", &dservice.SSHConnectError{Machine: "box", Err: errors.New("no SSH key is available")}, `error: cannot use the SSH machine "box": no SSH key is available`},
		{"canceled while connecting", &dservice.SSHConnectError{Machine: "box", Err: context.Canceled}, "canceled before it finished"},
		{"plain error", errors.New("context deadline exceeded"), "error: context deadline exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ToolFailureText(tt.err); got != tt.want {
				t.Fatalf("ToolFailureText() = %q, want %q", got, tt.want)
			}
		})
	}
}

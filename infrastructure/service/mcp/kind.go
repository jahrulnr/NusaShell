package mcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
)

// Error kinds a client words differently: the server could not be reached,
// it refused the credentials, or the attempt failed some other way.
const (
	KindUnreachable  = "unreachable"
	KindUnauthorized = "unauthorized"
	KindFailed       = "failed"
)

// ErrorKind classifies a connect failure. Transport errors keep their type
// through Dial/Spawn and — for remote servers — through remote.LastError,
// so nothing here matches on message text.
func ErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if se, ok := errors.AsType[*StatusError](err); ok {
		if se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden {
			return KindUnauthorized
		}
		return KindFailed
	}
	var ne net.Error
	if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return KindUnreachable
	}
	return KindFailed
}

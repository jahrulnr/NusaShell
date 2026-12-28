package service

import (
	"context"
	"io"
)

// ManagedRuntime answers the path of a program NusaShell looks after, such as an
// interpreter, and provisions it when there is none. Provisioning progress goes
// to diagnostics, never the program's stdout.
type ManagedRuntime interface {
	Ensure(ctx context.Context, diagnostics io.Writer) (string, error)
}

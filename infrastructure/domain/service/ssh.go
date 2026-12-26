package service

import (
	"context"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// SSHState is what one connection attempt to a target established.
type SSHState string

const (
	SSHReady       SSHState = "ready"
	SSHUnknownHost SSHState = "unknown_host" // no known_hosts entry: the owner decides on the fingerprint
	SSHChangedHost SSHState = "changed_host" // the host answers with another key than the known one
	SSHAuthFailed  SSHState = "auth_failed"
	SSHUnreachable SSHState = "unreachable"
	// SSHUnsupported is a machine that let us in but lacks what a thread
	// needs there: a POSIX shell and the SFTP subsystem.
	SSHUnsupported SSHState = "unsupported"
)

// SSHHostKey identifies the key a host answered with.
type SSHHostKey struct {
	Type        string
	Fingerprint string // SHA256:…, the form ssh prints
}

// SSHCheck is the outcome of one connection attempt. HostKey is set
// whenever the host got far enough to present one.
type SSHCheck struct {
	State   SSHState
	Message string
	HostKey SSHHostKey
	System  string // uname -sm, when State is ready
	Home    string
}

// SSHConnectError is a call that never reached its SSH machine.
type SSHConnectError struct {
	Machine string
	Err     error
}

func (e *SSHConnectError) Error() string {
	return "cannot use the SSH machine " + strconv.Quote(e.Machine) + ": " + e.Err.Error()
}
func (e *SSHConnectError) Unwrap() error { return e.Err }

// SSHConnector opens the connections SSH threads run over.
type SSHConnector interface {
	// Check dials the target now, never reusing an open connection.
	Check(ctx context.Context, target aggregate.SSHTarget) SSHCheck
	// Trust records the host's key when it still presents fingerprint.
	Trust(ctx context.Context, target aggregate.SSHTarget, fingerprint string) error
	// CheckPrivateKey says whether a pasted key and its passphrase can sign
	// in, before they are kept.
	CheckPrivateKey(privateKey, passphrase string) error
	// Forget closes the target's connection: its settings changed or it
	// was removed.
	Forget(targetID string)
}

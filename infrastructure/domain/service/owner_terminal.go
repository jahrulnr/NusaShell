package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
)

// Owner-terminal bounds: how many detachable owner shells one install and
// one place may hold, and how much scrollback each keeps for a reattach.
const (
	OwnerTerminalMaxPerPlace    = 8
	OwnerTerminalMaxTotal       = 32
	OwnerTerminalScrollbackSize = 256 << 10
)

// The cap refusals a registry reports; the use case maps them to the
// owner-facing text.
var (
	ErrOwnerTerminalPlaceCap   = errors.New("owner terminal place cap")
	ErrOwnerTerminalInstallCap = errors.New("owner terminal install cap")
)

// CheckOwnerTerminalCaps decides whether one more owner terminal fits:
// perPlace counts the sessions of one place, total every live session.
// Both count exited sessions too — they hold their scrollback until
// killed, so they still occupy a slot.
func CheckOwnerTerminalCaps(perPlace, total int) error {
	if perPlace >= OwnerTerminalMaxPerPlace {
		return ErrOwnerTerminalPlaceCap
	}
	if total >= OwnerTerminalMaxTotal {
		return ErrOwnerTerminalInstallCap
	}
	return nil
}

// TerminalHistoryKey names the command history an owner terminal uses: its
// project's, or, outside a project, its primary folder's, so every thread
// on one folder shares a history.
func TerminalHistoryKey(projectID, root string) string {
	if projectID != "" {
		return projectID
	}
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return "w_" + hex.EncodeToString(sum[:12])
}

// TerminalScrollback is the bounded replay buffer an owner terminal keeps
// for viewers that attach after output already flowed. Writes append
// chunks; once the total passes OwnerTerminalScrollbackSize the oldest
// bytes drop, so the ring never holds more than the cap.
type TerminalScrollback struct {
	chunks [][]byte
	size   int
}

func NewTerminalScrollback() *TerminalScrollback {
	return &TerminalScrollback{}
}

// Write appends p, which the ring copies — the caller may reuse its
// buffer. Bytes beyond the cap fall off the front.
func (r *TerminalScrollback) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	chunk := append([]byte(nil), p...)
	r.chunks = append(r.chunks, chunk)
	r.size += len(chunk)
	for r.size > OwnerTerminalScrollbackSize && len(r.chunks) > 0 {
		excess := r.size - OwnerTerminalScrollbackSize
		head := r.chunks[0]
		if len(head) <= excess {
			r.chunks = r.chunks[1:]
			r.size -= len(head)
			continue
		}
		r.chunks[0] = head[excess:]
		r.size -= excess
	}
}

// Chunks returns the retained output oldest-first, for replay. The
// slices share the ring's internals — read them, do not mutate.
func (r *TerminalScrollback) Chunks() [][]byte {
	return r.chunks
}

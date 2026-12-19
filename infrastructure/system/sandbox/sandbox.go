// Package sandbox confines one child command to an explicit allow-list with
// the operating system's own unprivileged primitive (ADR-0019). It never
// confines the calling process.
package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Policy is what a confined command may touch. Every path is absolute.
type Policy struct {
	ReadOnly     []string `json:"readOnly"`     // paths the command may read and execute
	ReadWrite    []string `json:"readWrite"`    // directories it may read, create, write, and delete in; the first one holds HOME and TMPDIR
	Env          []string `json:"env"`          // KEY=VALUE pairs added to the minimal environment
	ConnectPorts []int    `json:"connectPorts"` // TCP ports it may connect to where the network can be confined; nil means 80 and 443
}

// Capabilities is what this host's backend can enforce.
type Capabilities struct {
	Available       bool   // a command can be confined here
	Reason          string // why not, when Available is false
	Backend         string // "landlock" on Linux; "" when unavailable
	ABI             int    // the Landlock ABI on Linux, 0 elsewhere
	NetworkConfined bool   // TCP connect and bind are confined (Landlock ABI 4+)
}

// PolicyEnv is the variable that carries the JSON policy to the child.
const PolicyEnv = "NUSASHELL_SANDBOX_POLICY"

var (
	ErrUnavailable = errors.New("sandbox: this host cannot confine a command")
	ErrPolicy      = errors.New("sandbox: invalid policy")
)

// validatePolicy refuses what no backend can honor: a relative path or a
// policy with no ReadWrite directory — the confined command needs at least
// one place it may write, and HOME and TMPDIR live under the first.
func validatePolicy(p Policy) error {
	for _, path := range p.ReadOnly {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%w: read-only path %q is not absolute", ErrPolicy, path)
		}
	}
	if len(p.ReadWrite) == 0 {
		return fmt.Errorf("%w: the policy names no read-write directory", ErrPolicy)
	}
	for _, path := range p.ReadWrite {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%w: read-write path %q is not absolute", ErrPolicy, path)
		}
	}
	for _, port := range p.ConnectPorts {
		if port < 0 || port > 65535 {
			return fmt.Errorf("%w: connect port %d is out of range", ErrPolicy, port)
		}
	}
	return nil
}

// childEnv builds the environment the confined command gets (ADR-0019 §4):
// built from nothing so the server's secrets never reach it. PATH, LANG,
// LC_ALL, TERM, and TZ are copied from this process when set; HOME and
// TMPDIR point inside the first ReadWrite directory, which Command has
// already created; then the policy's own pairs and the JSON policy itself.
func childEnv(p Policy) ([]string, error) {
	var env []string
	for _, key := range []string{"PATH", "LANG", "LC_ALL", "TERM", "TZ"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	home := filepath.Join(p.ReadWrite[0], "home")
	tmp := filepath.Join(p.ReadWrite[0], "tmp")
	for _, dir := range []string{home, tmp} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	env = append(env, "HOME="+home, "TMPDIR="+tmp)
	env = append(env, p.Env...)
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return append(env, PolicyEnv+"="+string(raw)), nil
}

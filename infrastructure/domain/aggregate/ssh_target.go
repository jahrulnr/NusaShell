package aggregate

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// SSHTargetSpec is everything a stored SSH execution target needs: where
// to connect, how to sign in, and where to work. IdentityFile and
// KnownHostsFile are references to files on the NusaShell host — never file
// contents. A pasted key or a password is never part of the spec: Auth says
// which one the vault holds for this target.
type SSHTargetSpec struct {
	Name           string
	Host           string
	Port           int
	Username       string
	Auth           enum.SSHAuth
	IdentityFile   string
	KnownHostsFile string
	Workspace      string
}

// SSHTarget is one saved SSH execution target a conversation's environment
// binding points at. The endpoint — host, port, username — is immutable:
// a changed endpoint is a different memory node and must be a new target,
// so Configure refuses it rather than silently repointing rooms that
// reference this id.
type SSHTarget struct {
	id        string
	spec      SSHTargetSpec
	createdAt time.Time
	updatedAt time.Time
}

// normalizeSSHTargetSpec is the one rule both construction and
// reconfiguration pass through: trim the free-text fields, default the
// port, and refuse anything that is not a plain host, a sane port, a
// usable account name, or an absolute POSIX remote directory.
func normalizeSSHTargetSpec(spec SSHTargetSpec) (SSHTargetSpec, error) {
	out := SSHTargetSpec{
		Name:           strings.TrimSpace(spec.Name),
		Host:           strings.TrimSpace(spec.Host),
		Port:           spec.Port,
		Username:       strings.TrimSpace(spec.Username),
		Auth:           spec.Auth,
		IdentityFile:   strings.TrimSpace(spec.IdentityFile),
		KnownHostsFile: strings.TrimSpace(spec.KnownHostsFile),
		Workspace:      strings.TrimSpace(spec.Workspace),
	}
	auth, ok := enum.ParseSSHAuth(out.Auth.String())
	if !ok {
		return out, fmt.Errorf("ssh target sign-in %q is not one of local, private_key, password", out.Auth)
	}
	// A key file belongs to this computer's keys only.
	if out.Auth = auth; auth != enum.SSHAuthLocal {
		out.IdentityFile = ""
	}
	if out.Port == 0 {
		out.Port = 22
	}
	if out.Name == "" {
		return out, errors.New("ssh target name is required")
	}
	if out.Host == "" {
		return out, errors.New("ssh target host is required")
	}
	if strings.ContainsAny(out.Host, "/\\@[]") {
		return out, fmt.Errorf("ssh target host %q must be a plain hostname or IP, not a URI or bracketed address", out.Host)
	}
	if strings.IndexFunc(out.Host, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return out, fmt.Errorf("ssh target host %q contains whitespace or control characters", out.Host)
	}
	if out.Username == "" {
		return out, errors.New("ssh target username is required")
	}
	// A space is legal: Windows accounts carry one ("Test User") and the
	// SSH protocol passes the name through untouched. Tabs and newlines
	// stay refused.
	if strings.IndexFunc(out.Username, func(r rune) bool {
		return unicode.IsControl(r) || (unicode.IsSpace(r) && r != ' ')
	}) >= 0 {
		return out, fmt.Errorf("ssh target username %q contains whitespace or control characters", out.Username)
	}
	if out.Port < 1 || out.Port > 65535 {
		return out, fmt.Errorf("ssh target port %d is out of range", out.Port)
	}
	// The remote workspace is a path on the target host — a POSIX path, a
	// Windows drive path, or a "~\..." spelling of the account's home.
	// filepath would judge it by this install's separators, and expansion
	// or credential material has no place in a stored reference. The
	// value stays as typed (trimmed): the repository's CheckRoot owns the
	// canonical spelling once the dialect is known.
	if out.Workspace != "" {
		if strings.ContainsRune(out.Workspace, 0) {
			return out, errors.New("ssh target workspace contains a NUL byte")
		}
		switch {
		case strings.HasPrefix(out.Workspace, "~\\"), valueobject.IsWindowsPath(out.Workspace):
		case path.IsAbs(out.Workspace):
			out.Workspace = path.Clean(out.Workspace)
		default:
			return out, fmt.Errorf("ssh target workspace %q is not an absolute path", out.Workspace)
		}
	}
	return out, nil
}

// NewSSHTarget builds a stored target. An empty id mints ssh_<random>;
// a supplied one must satisfy the shared identity rule.
func NewSSHTarget(id string, spec SSHTargetSpec, createdAt, updatedAt time.Time) (SSHTarget, error) {
	vo, err := valueobject.NewID("ssh", id)
	if err != nil {
		return SSHTarget{}, err
	}
	normalized, err := normalizeSSHTargetSpec(spec)
	if err != nil {
		return SSHTarget{}, err
	}
	return SSHTarget{id: vo.String(), spec: normalized, createdAt: createdAt.UTC(), updatedAt: updatedAt.UTC()}, nil
}

func (t SSHTarget) ID() string           { return t.id }
func (t SSHTarget) Spec() SSHTargetSpec  { return t.spec }
func (t SSHTarget) CreatedAt() time.Time { return t.createdAt }
func (t SSHTarget) UpdatedAt() time.Time { return t.updatedAt }

// Configure applies a new spec under the immutability rule: the
// normalized host, port, and username must match the stored endpoint —
// name, sign-in, key files, and workspace may change. A changed endpoint is a
// different node and belongs to a new target id.
func (t *SSHTarget) Configure(spec SSHTargetSpec, now time.Time) error {
	next, err := normalizeSSHTargetSpec(spec)
	if err != nil {
		return err
	}
	if next.Host != t.spec.Host || next.Port != t.spec.Port || next.Username != t.spec.Username {
		return errors.New("ssh target endpoint (host, port, username) is immutable; create a new target instead")
	}
	t.spec = next
	t.updatedAt = now.UTC()
	return nil
}

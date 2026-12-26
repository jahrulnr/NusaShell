// Package reposshkeys reads the key material SSH connections use from this
// machine — private key files and known_hosts files — and keeps the host
// keys the owner accepted in NusaShell in a known_hosts file of its own.
// The owner's ~/.ssh is only ever read.
package reposshkeys

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/jahrulnr/nusashell/infrastructure/system/patharg"
)

// defaultIdentities are the files ssh tries when a target names none.
var defaultIdentities = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// Store is the SSH key material of this machine.
type Store struct {
	sshDir   string // the owner's ~/.ssh; "" when there is no home
	accepted string // NusaShell's own known_hosts file
	mu       sync.Mutex
}

// New builds a store that writes accepted host keys to acceptedFile.
func New(acceptedFile string) *Store {
	s := &Store{accepted: acceptedFile}
	if home, err := os.UserHomeDir(); err == nil {
		s.sshDir = filepath.Join(home, ".ssh")
	}
	return s
}

// Signers reads the private keys a target may use: the file it names, or
// the default files that exist. A named file that cannot be used is an
// error; a default one is skipped.
func (s *Store) Signers(identityFile string) ([]ssh.Signer, error) {
	if identityFile != "" {
		path, err := patharg.Expand(identityFile)
		if err != nil {
			return nil, err
		}
		signer, err := readSigner(path)
		if err != nil {
			return nil, err
		}
		return []ssh.Signer{signer}, nil
	}
	var out []ssh.Signer
	for _, name := range defaultIdentities {
		if s.sshDir == "" {
			break
		}
		if signer, err := readSigner(filepath.Join(s.sshDir, name)); err == nil {
			out = append(out, signer)
		}
	}
	return out, nil
}

func readSigner(path string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the key file cannot be read: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if _, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		return nil, fmt.Errorf("the key file %s is protected by a passphrase: add it to ssh-agent (ssh-add) and leave the key file empty", path)
	}
	if err != nil {
		return nil, fmt.Errorf("the key file %s is not a usable private key: %w", path, err)
	}
	return signer, nil
}

// HostKeys builds the host key check from the target's own known_hosts
// file — ~/.ssh/known_hosts when it names none — and the keys accepted in
// NusaShell. A named file that is missing is an error.
func (s *Store) HostKeys(knownHostsFile string) (ssh.HostKeyCallback, error) {
	var files []string
	if knownHostsFile != "" {
		path, err := patharg.Expand(knownHostsFile)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("the known hosts file cannot be read: %w", err)
		}
		files = append(files, path)
	} else if s.sshDir != "" {
		files = append(files, filepath.Join(s.sshDir, "known_hosts"))
	}
	files = append(files, s.accepted)
	files = slices.DeleteFunc(files, func(path string) bool {
		_, err := os.Stat(path)
		return errors.Is(err, fs.ErrNotExist)
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	return knownhosts.New(files...)
}

// Accept appends a host's key to NusaShell's known_hosts file.
func (s *Store) Accept(address string, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.accepted), 0o700); err != nil {
		return err
	}
	held, err := os.ReadFile(s.accepted)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(address)}, key)
	if slices.Contains(strings.Split(string(held), "\n"), line) {
		return nil
	}
	if len(held) > 0 && !bytes.HasSuffix(held, []byte("\n")) {
		held = append(held, '\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.accepted), ".known_hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(held, line+"\n"...)); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.accepted)
}

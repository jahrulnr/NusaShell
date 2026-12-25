// Package desktopkey manages the desktop browser bridge credential: the
// file the desktop shell reads to authenticate its bridge registration
// with Core. The key is a secret — it is never logged, never returned
// to a client, and never placed in an error message.
package desktopkey

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// keyPattern is the credential's wire shape: 32 random bytes rendered
// as 64 lowercase hex characters.
var keyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// fileName is the credential's name inside the nusashell data dir.
const fileName = "desktop-bridge.key"

// Load reads and validates the credential at path. The file holds the
// 64 hex characters, optionally followed by one trailing newline.
func Load(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSuffix(string(raw), "\n")
	if !keyPattern.MatchString(key) {
		return "", errors.New("desktop browser bridge credential is malformed")
	}
	return key, nil
}

// Ensure returns the credential at path, creating the file when it is
// absent or malformed and repairing only its mode when a valid file's
// permissions drifted. The parent directory is created 0700 and the
// file written 0600 through a same-directory temp file, fsync, and
// rename.
func Ensure(path string) (string, error) {
	if key, err := Load(path); err == nil {
		fi, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if fi.Mode().Perm() != 0o600 {
			if err := os.Chmod(path, 0o600); err != nil {
				return "", err
			}
		}
		return key, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw[:])
	tmp, err := os.CreateTemp(dir, "."+fileName+".*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(key); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", err
	}
	return key, nil
}

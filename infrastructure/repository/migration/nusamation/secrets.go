package nusamation

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type secretNamed struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	HasValue bool   `json:"hasValue,omitempty"`
}

func loadSourceKey(root string) ([]byte, string, error) {
	path := filepath.Join(root, "secret.key")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, keyedSourceHMAC(nil), nil
	}
	if err != nil {
		return nil, "", fail("SOURCE_SECRET_UNREADABLE", "source secret key cannot be inspected. No target data was changed.")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, "", fail("SOURCE_PATH_ESCAPE", "source secret key must be a regular confined file. No target data was changed.")
	}
	if info.Size() > 4096 {
		return nil, "", fail("SOURCE_SECRET_UNREADABLE", "source secret key is invalid. No target data was changed.")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", fail("SOURCE_SECRET_UNREADABLE", "source secret key cannot be opened read-only. No target data was changed.")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	file.Close()
	if err != nil || len(raw) > 4096 {
		return nil, "", fail("SOURCE_SECRET_UNREADABLE", "source secret key is invalid. No target data was changed.")
	}
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		clearBytes(raw)
		return nil, "", fail("SOURCE_SECRET_UNREADABLE", "source secret key must decode to exactly 32 bytes. No target data was changed.")
	}
	clearBytes(raw)
	return key, keyedSourceHMAC(key), nil
}

func openSecretList(encoded string, key []byte) (count int, unknownFields bool, err error) {
	if encoded == "" {
		return 0, false, nil
	}
	plaintext := []byte(encoded)
	if key != nil {
		if opened, ok := openGCM(encoded, key); ok {
			clearBytes(plaintext)
			plaintext = opened
		}
	}
	defer clearBytes(plaintext)
	dec := json.NewDecoder(bytes.NewReader(plaintext))
	dec.DisallowUnknownFields()
	var entries []secretNamed
	if decodeErr := dec.Decode(&entries); decodeErr != nil {
		if json.Valid(plaintext) {
			return 0, true, nil
		}
		return 0, false, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be decoded. No target data was changed.")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return 0, false, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data has trailing content. No target data was changed.")
	}
	for i := range entries {
		entries[i].Name = ""
		entries[i].Value = ""
	}
	return len(entries), false, nil
}

func validateBrowserPassword(encoded string, key []byte) error {
	if encoded == "" {
		return nil
	}
	if key == nil {
		return fail("SOURCE_SECRET_UNREADABLE", "browser login password is encrypted but no valid source key is available. No target data was changed.")
	}
	plaintext, ok := openGCM(encoded, key)
	if !ok {
		return fail("SOURCE_SECRET_UNREADABLE", "browser login password cannot be opened with the supplied source key. No target data was changed.")
	}
	clearBytes(plaintext)
	return nil
}

func validateStandaloneSecret(encoded string, key []byte) error {
	if encoded == "" {
		return nil
	}
	prefixed := strings.HasPrefix(encoded, "sealed:")
	if key != nil {
		ciphertext := encoded
		if prefixed {
			ciphertext = strings.TrimPrefix(encoded, "sealed:")
		}
		if plaintext, ok := openGCM(ciphertext, key); ok {
			clearBytes(plaintext)
			return nil
		}
		if prefixed {
			return fail("SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be opened with the supplied key. No target data was changed.")
		}
	}
	if prefixed {
		return fail("SOURCE_SECRET_UNREADABLE", "selected source secret data is sealed but no valid source key is available. No target data was changed.")
	}
	// Legacy plaintext values are accepted only in memory and are never
	// returned, logged, persisted, or included in a control artifact.
	return nil
}

func openGCM(encoded string, key []byte) ([]byte, bool) {
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, false
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, false
	}
	if len(raw) < aead.NonceSize() {
		return nil, false
	}
	plaintext, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return nil, false
	}
	return plaintext, true
}

// decodeSecretList opens one env/headers payload with the source key and
// returns the named values for migration. Legacy plaintext JSON is accepted
// in memory only; values are never logged or written to control files.
func decodeSecretList(encoded string, key []byte) (entries []secretNamed, unknownFields bool, err error) {
	if encoded == "" {
		return nil, false, nil
	}
	plaintext := []byte(encoded)
	if key != nil {
		if opened, ok := openGCM(encoded, key); ok {
			clearBytes(plaintext)
			plaintext = opened
		}
	}
	dec := json.NewDecoder(bytes.NewReader(plaintext))
	dec.DisallowUnknownFields()
	if decodeErr := dec.Decode(&entries); decodeErr != nil {
		clearBytes(plaintext)
		if json.Valid(plaintext) {
			return nil, true, nil
		}
		return nil, false, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be decoded. No target data was changed.")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		clearBytes(plaintext)
		for i := range entries {
			entries[i].Value = ""
		}
		return nil, false, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data has trailing content. No target data was changed.")
	}
	clearBytes(plaintext)
	return entries, false, nil
}

func clearSecretEntries(entries []secretNamed) {
	for i := range entries {
		entries[i].Value = ""
	}
}

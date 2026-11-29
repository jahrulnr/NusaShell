package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"unicode/utf8"
)

var (
	digestPattern      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	migrationIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	codePattern        = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,79}$`)
	revisionPattern    = regexp.MustCompile(`^migrations/nusamation/revisions/[1-9][0-9]*\.receipt\.json$`)
)

type Identity struct {
	Path   string `json:"path"`
	Volume string `json:"volume"`
	File   string `json:"file"`
}

type SourceFingerprint struct {
	DBSHA256         string `json:"dbSHA256"`
	ManifestSHA256   string `json:"manifestSHA256"`
	SecretKeyHMAC    string `json:"secretKeyHMAC"`
	SecretKeyPresent bool   `json:"secretKeyPresent"`
	SchemaVersion    int    `json:"schemaVersion"`
}

type SourceRef struct {
	Kind    string   `json:"kind"`
	IDParts []string `json:"idParts"`
}

type TargetRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func decodeStrict(raw []byte, dst any) error {
	if err := requireJSONFields(raw, dst); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

func validDigest(value string) bool      { return digestPattern.MatchString(value) }
func validMigrationID(value string) bool { return migrationIDPattern.MatchString(value) }
func validCode(value string) bool        { return codePattern.MatchString(value) }

func validText(value string, min, max int) bool {
	length := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && length >= min && length <= max
}

func validSourceRef(ref SourceRef) error {
	if !utf8.ValidString(ref.Kind) || !validText(ref.Kind, 1, 80) {
		return fmt.Errorf("source.kind must contain 1..80 UTF-8 characters")
	}
	if len(ref.IDParts) == 0 {
		return fmt.Errorf("source.idParts must not be empty")
	}
	for i, part := range ref.IDParts {
		if !utf8.ValidString(part) || !validText(part, 0, 2048) {
			return fmt.Errorf("source.idParts[%d] must contain at most 2048 UTF-8 characters", i)
		}
	}
	return nil
}

func validTargetRef(ref TargetRef) error {
	switch ref.Kind {
	case "agent", "mcp", "project", "workspace", "conversation", "message",
		"upload", "automation", "automation-run", "approval-rule", "channel-link",
		"channel-message", "browser-history", "browser-login", "browser-recording",
		"whatsapp-device", "setting", "secret":
	default:
		return fmt.Errorf("target.kind %q is not in the BL-34 catalog", ref.Kind)
	}
	if !utf8.ValidString(ref.ID) || !validText(ref.ID, 1, 2048) {
		return fmt.Errorf("target.id must contain 1..2048 UTF-8 characters")
	}
	return nil
}

func (f SourceFingerprint) Validate() error {
	if !validDigest(f.DBSHA256) {
		return fmt.Errorf("dbSHA256 must be 64 lowercase hexadecimal characters")
	}
	if !validDigest(f.ManifestSHA256) {
		return fmt.Errorf("manifestSHA256 must be 64 lowercase hexadecimal characters")
	}
	if !validDigest(f.SecretKeyHMAC) {
		return fmt.Errorf("secretKeyHMAC must be 64 lowercase hexadecimal characters")
	}
	if f.SchemaVersion < 1 || f.SchemaVersion > 14 {
		return fmt.Errorf("schemaVersion must be in 1..14")
	}
	if !f.SecretKeyPresent {
		empty := sha256.Sum256(nil)
		if f.SecretKeyHMAC != hex.EncodeToString(empty[:]) {
			return fmt.Errorf("absent secret key must use the empty-input SHA-256 digest")
		}
	}
	return nil
}

func (i Identity) Validate() error {
	if !utf8.ValidString(i.Path) || i.Path == "" {
		return fmt.Errorf("identity.path must not be empty")
	}
	if !utf8.ValidString(i.Volume) || i.Volume == "" {
		return fmt.Errorf("identity.volume must not be empty")
	}
	if !utf8.ValidString(i.File) || i.File == "" {
		return fmt.Errorf("identity.file must not be empty")
	}
	return nil
}

// Canonical returns the length-prefixed UTF-8 source identity. The part count
// and every byte length are encoded, so delimiters inside IDs cannot collide.
func (r SourceRef) Canonical() ([]byte, error) {
	if err := validSourceRef(r); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	writeLengthPrefixed(&out, []byte(r.Kind))
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(r.IDParts)))
	out.Write(count[:])
	for _, part := range r.IDParts {
		writeLengthPrefixed(&out, []byte(part))
	}
	return out.Bytes(), nil
}

// Key is a fixed-length lookup key derived from Canonical.
func (r SourceRef) Key() (string, error) {
	canonical, err := r.Canonical()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func writeLengthPrefixed(out *bytes.Buffer, value []byte) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(value)))
	out.Write(size[:])
	out.Write(value)
}

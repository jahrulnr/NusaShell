package valueobject

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FileName is the one-segment name rule every file action shares: a name
// is a single path element, never a path. The Windows rule set is a pure
// function of the name so it can be checked on any host.
type FileName struct{ v string }

// fileNameMax is the byte cap both rule sets share — the common NAME_MAX.
const fileNameMax = 255

// windowsReserved are the device names Windows refuses with any extension,
// matched case-insensitively on the part before the first dot.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// ValidFileName reports whether raw is a legal file name on goos —
// "windows" applies the Windows rule set, anything else the portable one.
// Exported for boundary guards, like ValidID.
func ValidFileName(raw, goos string) error {
	if raw == "" || raw == "." || raw == ".." {
		return errors.New("name must be a single path segment")
	}
	if len(raw) > fileNameMax {
		return errors.New("name is longer than 255 bytes")
	}
	if !utf8.ValidString(raw) {
		return errors.New("name is not valid UTF-8")
	}
	if strings.ContainsAny(raw, "/\\") || strings.ContainsFunc(raw, unicode.IsControl) {
		return errors.New("name must not contain separators or control characters")
	}
	if goos == "windows" && !validWindowsFileName(raw) {
		return errors.New("name is reserved on Windows")
	}
	return nil
}

// validWindowsFileName is the Windows-only half of the rule: the
// characters and trailing marks NTFS refuses, and the device names that
// stay reserved behind any extension.
func validWindowsFileName(name string) bool {
	if strings.ContainsAny(name, `<>:"|?*`) {
		return false
	}
	if name[len(name)-1] == '.' || name[len(name)-1] == ' ' {
		return false
	}
	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	return !windowsReserved[strings.ToUpper(stem)]
}

// NewFileName validates raw under goos's rule set and wraps it.
func NewFileName(raw, goos string) (FileName, error) {
	if err := ValidFileName(raw, goos); err != nil {
		return FileName{}, err
	}
	return FileName{v: raw}, nil
}

func (f FileName) String() string { return f.v }

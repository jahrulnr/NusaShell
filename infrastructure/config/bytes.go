package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Bytes is a byte size whose JSON form is the human string — "2GiB",
// "512MiB" — with a bare number accepted as raw bytes. time.Duration's
// counterpart for memory budgets: nobody wants to write 2147483648 in a
// config file, and "2GiB" says what it means.
type Bytes int64

// Int64 returns the size in bytes.
func (b Bytes) Int64() int64 { return int64(b) }

// MarshalJSON emits the human string — the symmetric form of
// UnmarshalJSON, so a generated config stays editable.
func (b Bytes) MarshalJSON() ([]byte, error) {
	return json.Marshal(formatBytes(int64(b)))
}

func (b *Bytes) UnmarshalJSON(raw []byte) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	switch x := v.(type) {
	case string:
		n, err := ParseBytes(x)
		if err != nil {
			return err
		}
		*b = Bytes(n)
	case float64:
		*b = Bytes(int64(x))
	default:
		return fmt.Errorf("byte size must be a string or a number, got %T", v)
	}
	return nil
}

// ParseBytes reads a byte size: a bare number is bytes, otherwise a
// decimal number with a binary suffix — B, KiB, MiB, GiB, TiB, or the
// short K, M, G, T — "512MiB", "2GiB", "42K".
func ParseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty byte size")
	}
	i := 0
	for i < len(s) && (s[i] == '+' || s[i] == '-' || (s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	num, suffix := s[:i], s[i:]
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, fmt.Errorf("byte size %q: %w", s, err)
	}
	mult := int64(1)
	switch strings.ToLower(suffix) {
	case "", "b":
	case "k", "kib":
		mult = 1 << 10
	case "m", "mib":
		mult = 1 << 20
	case "g", "gib":
		mult = 1 << 30
	case "t", "tib":
		mult = 1 << 40
	default:
		return 0, fmt.Errorf("byte size %q: unknown suffix %q", s, suffix)
	}
	return int64(f * float64(mult)), nil
}

// formatBytes renders the largest whole binary unit, falling back to
// bytes — the inverse of ParseBytes.
func formatBytes(n int64) string {
	for _, u := range []struct {
		name string
		size int64
	}{{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.name
		}
	}
	return strconv.FormatInt(n, 10) + "B"
}

package valueobject

import "strings"

// ParseAgentModelID splits the composite wire form some agents expose —
// base[reasoning_effort=max,context=256k,fast=true] — into the base model
// the runtime's model option accepts plus the session-option picks the
// brackets encode. A bare token is the reasoning effort shorthand, except
// bare "fast", which means fast=true. Plain ids return no picks; malformed
// bracket forms also return no picks so they remain refused as unknown ids.
func ParseAgentModelID(raw string) (string, ConfigSelections) {
	raw = strings.TrimSpace(raw)
	open := strings.IndexByte(raw, '[')
	if open < 0 || !strings.HasSuffix(raw, "]") {
		return raw, nil
	}
	base := strings.TrimSpace(raw[:open])
	inside := strings.TrimSpace(raw[open+1 : len(raw)-1])
	if base == "" || inside == "" || strings.ContainsAny(base, "[]") {
		return raw, nil
	}
	picks := ConfigSelections{}
	seen := map[string]bool{}
	for _, part := range strings.Split(inside, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return raw, nil
		}
		id, value, ok := strings.Cut(part, "=")
		if !ok {
			value = part
			if part == "fast" {
				id, value = "fast", "true"
			} else {
				id = "reasoning_effort"
			}
		}
		id = strings.TrimSpace(id)
		value = strings.TrimSpace(value)
		if id == "" || value == "" || seen[id] {
			return raw, nil
		}
		seen[id] = true
		picks = append(picks, ConfigSelection{ID: id, Value: value})
	}
	return base, picks
}

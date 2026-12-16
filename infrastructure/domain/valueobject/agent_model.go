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
	for part := range strings.SplitSeq(inside, ",") {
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

// SplitAgentModelID parses one advertised agent model id against the option
// ids the agent declares (declared: option id → true; never contains "model").
// All bracket keys declared → split: base and the picks, as ParseAgentModelID does
// today; member is false. Any bracket key not declared, or an unparseable bracket
// → the whole id is a member of the group named by its base: picks is nil and
// member is true when the bracket is parseable, false when the id has no usable
// bracket (base is then the raw id, which stays its own group).
func SplitAgentModelID(raw string, declared map[string]bool) (base string, picks ConfigSelections, member bool) {
	base, picks = ParseAgentModelID(raw)
	if picks == nil {
		return base, nil, false
	}
	for _, p := range picks {
		if !declared[p.ID] {
			return base, nil, true
		}
	}
	return base, picks, false
}

// DefaultAgentMember resolves a bare group key to one advertised member. It
// returns current when current is a member of base (its group key equals base);
// otherwise the first member in members whose group key equals base; otherwise
// ("", false). It does not build an id string.
func DefaultAgentMember(base, current string, members []string) (string, bool) {
	if current != "" {
		if gk, _, _ := SplitAgentModelID(current, nil); gk == base {
			return current, true
		}
	}
	for _, m := range members {
		if m == "" {
			continue
		}
		if gk, _, _ := SplitAgentModelID(m, nil); gk == base {
			return m, true
		}
	}
	return "", false
}

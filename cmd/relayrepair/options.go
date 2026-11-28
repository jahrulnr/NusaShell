package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// optionsClass is what one meta.json holds for agentOptions.
type optionsClass int

const (
	optionsNone optionsClass = iota
	optionsArray
	optionsLegacy
	optionsUnreadable
)

// rewriteAgentOptions returns the meta document with a legacy {id: value}
// object replaced by an ordered list. An array, a missing field, and an
// unreadable value are not rewritten: next is nil and the caller leaves the
// file alone. The object carried no order, so this data tool uses id order;
// that historical conversion lives here and nowhere else.
func rewriteAgentOptions(raw []byte) (next []byte, class optionsClass, err error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, optionsNone, err
	}
	field, ok := doc["agentOptions"]
	if !ok || len(bytes.TrimSpace(field)) == 0 || bytes.Equal(bytes.TrimSpace(field), []byte("null")) {
		return nil, optionsNone, nil
	}
	trimmed := bytes.TrimSpace(field)
	switch trimmed[0] {
	case '[':
		return nil, optionsArray, nil
	case '{':
		var legacy map[string]string
		if err := json.Unmarshal(trimmed, &legacy); err != nil {
			return nil, optionsUnreadable, nil
		}
		sel := make(valueobject.ConfigSelections, 0, len(legacy))
		for _, id := range slices.Sorted(maps.Keys(legacy)) {
			sel = append(sel, valueobject.ConfigSelection{ID: id, Value: legacy[id]})
		}
		encoded, err := json.Marshal(sel)
		if err != nil {
			return nil, optionsNone, err
		}
		doc["agentOptions"] = encoded
		out, err := json.Marshal(doc)
		if err != nil {
			return nil, optionsNone, err
		}
		if bytes.HasSuffix(raw, []byte("\n")) {
			out = append(out, '\n')
		}
		return out, optionsLegacy, nil
	default:
		return nil, optionsUnreadable, nil
	}
}

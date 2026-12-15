package valueobject

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
)

// ValidateArguments checks a model call's arguments object against this
// schema's parameters. A nil error means the arguments are valid JSON and
// satisfy the declared keywords. The error names the failing path,
// e.g. "arguments.path: required property missing".
func (s ToolSchema) ValidateArguments(args json.RawMessage) error {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	var schema any
	if err := json.Unmarshal(s.parameters, &schema); err != nil {
		return nil
	}
	var doc any
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return fmt.Errorf("arguments are not valid JSON: %v", err)
	}
	return validateSchemaNode(schema, doc, "arguments")
}

// validateSchemaNode checks value against one schema node — the keywords
// tool declarations actually use: type (including integer and type
// lists), required, properties, items, additionalProperties, enum, and
// const, recursing through nested objects and arrays. Every other
// keyword is ignored: bounds like minimum and minLength stay the
// executor's check. An unparsable node validates nothing rather than
// blocking the call.
//
// null reads as absent: a non-required property — declared or admitted
// through an additionalProperties schema — set to null is skipped, a
// required one counts as missing, and only a declared "null" type
// accepts it as a real value — models pad optional arguments with null,
// and today's executors tolerate it.
func validateSchemaNode(schema, value any, path string) error {
	m, ok := schema.(map[string]any)
	if !ok {
		return nil
	}
	if typ, ok := m["type"]; ok {
		if !schemaTypeMatches(typ, value) {
			return fmt.Errorf("%s: expected %s, got %s", path, describeType(typ), jsonKind(value))
		}
	}
	switch v := value.(type) {
	case map[string]any:
		props, _ := m["properties"].(map[string]any)
		if required, ok := m["required"].([]any); ok {
			for _, r := range required {
				name, _ := r.(string)
				val, present := v[name]
				if !present || (val == nil && !schemaAcceptsNull(props[name])) {
					return fmt.Errorf("%s.%s: required property missing", path, name)
				}
			}
		}
		additional := m["additionalProperties"]
		for key, val := range v {
			if sub, ok := props[key]; ok {
				if val == nil && !schemaAcceptsNull(sub) {
					continue
				}
				if err := validateSchemaNode(sub, val, path+"."+key); err != nil {
					return err
				}
				continue
			}
			switch a := additional.(type) {
			case bool:
				if !a {
					return fmt.Errorf("%s.%s: additional property not allowed", path, key)
				}
			case map[string]any:
				if val == nil && !schemaAcceptsNull(a) {
					continue
				}
				if err := validateSchemaNode(a, val, path+"."+key); err != nil {
					return err
				}
			}
		}
	case []any:
		if items, ok := m["items"]; ok {
			if tuple, isTuple := items.([]any); isTuple {
				for i, val := range v {
					if i < len(tuple) {
						if err := validateSchemaNode(tuple[i], val, fmt.Sprintf("%s[%d]", path, i)); err != nil {
							return err
						}
					}
				}
			} else {
				for i, val := range v {
					if err := validateSchemaNode(items, val, fmt.Sprintf("%s[%d]", path, i)); err != nil {
						return err
					}
				}
			}
		}
	}
	if enum, ok := m["enum"].([]any); ok {
		for _, option := range enum {
			if reflect.DeepEqual(option, value) {
				return nil
			}
		}
		return fmt.Errorf("%s: value not in enum", path)
	}
	if cnst, present := m["const"]; present && !reflect.DeepEqual(cnst, value) {
		return fmt.Errorf("%s: value does not match const", path)
	}
	return nil
}

// schemaAcceptsNull reports whether a property schema declares "null"
// among its types — the one shape where a JSON null is a real value
// rather than an absent optional. An absent or unknown type declaration
// does not count: null still reads as absent there.
func schemaAcceptsNull(schema any) bool {
	m, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	switch typ := m["type"].(type) {
	case string:
		return typ == "null"
	case []any:
		for _, t := range typ {
			if t == "null" {
				return true
			}
		}
	}
	return false
}

func schemaTypeMatches(typ, value any) bool {
	if list, ok := typ.([]any); ok {
		for _, t := range list {
			if schemaTypeMatches(t, value) {
				return true
			}
		}
		return false
	}
	name, _ := typ.(string)
	switch name {
	case "integer":
		f, ok := value.(float64)
		return ok && math.Trunc(f) == f
	case "number":
		_, ok := value.(float64)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "null":
		return value == nil
	default:
		return true // unknown type keyword — don't block
	}
}

func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

func describeType(typ any) string {
	if list, ok := typ.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, t := range list {
			parts = append(parts, fmt.Sprintf("%v", t))
		}
		return strings.Join(parts, "|")
	}
	return fmt.Sprintf("%v", typ)
}

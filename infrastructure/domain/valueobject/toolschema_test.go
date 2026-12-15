package valueobject

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNewToolSchema(t *testing.T) {
	if _, err := NewToolSchema("", "d", nil, true, enum.ToolPermissionGeneral); err == nil {
		t.Fatal("expected error for empty name")
	}
	s, err := NewToolSchema("search", "d", nil, true, enum.ToolPermissionGeneral)
	if err != nil {
		t.Fatalf("NewToolSchema: %v", err)
	}
	if s.Name() != "search" || !s.Enabled() {
		t.Fatalf("unexpected schema: %+v", s)
	}
}

// Parameters must be an object schema: providers 400 on a bare string or
// array on the wire, while an absent schema normalizes to an empty object.
func TestNewToolSchemaParameters(t *testing.T) {
	for name, params := range map[string]json.RawMessage{
		"array":      json.RawMessage(`[]`),
		"string":     json.RawMessage(`"x"`),
		"bad json":   json.RawMessage(`{oops`),
		"wrong type": json.RawMessage(`{"type":"array","items":{}}`),
	} {
		if _, err := NewToolSchema("t", "d", params, true, enum.ToolPermissionGeneral); err == nil {
			t.Errorf("%s: parameters %s accepted", name, params)
		}
	}
	for name, tc := range map[string]struct {
		params json.RawMessage
		want   string
	}{
		"nil":    {nil, `{"type":"object","properties":{}}`},
		"null":   {json.RawMessage(`null`), `{"type":"object","properties":{}}`},
		"object": {json.RawMessage(` {"type":"object"} `), `{"type":"object"}`},
		"ref":    {json.RawMessage(`{"$ref":"#/defs/x"}`), `{"$ref":"#/defs/x"}`},
	} {
		s, err := NewToolSchema("t", "d", tc.params, true, enum.ToolPermissionGeneral)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := string(s.Parameters()); got != tc.want {
			t.Errorf("%s: parameters = %s, want %s", name, got, tc.want)
		}
	}
}

// CallableBy* must fail closed for disabled schemas and unknown permissions.
func TestToolSchemaCallable(t *testing.T) {
	cases := []struct {
		name       string
		enabled    bool
		permission enum.ToolPermission
		agent      bool
		system     bool
	}{
		{"disabled general", false, enum.ToolPermissionGeneral, false, false},
		{"system", true, enum.ToolPermissionSystem, false, true},
		{"agent", true, enum.ToolPermissionAgent, true, false},
		{"general", true, enum.ToolPermissionGeneral, true, true},
		{"unknown permission", true, enum.ToolPermission("bogus"), false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := NewToolSchema("t", "", nil, c.enabled, c.permission)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.CallableByAgent(); got != c.agent {
				t.Fatalf("CallableByAgent = %v, want %v", got, c.agent)
			}
			if got := s.CallableBySystem(); got != c.system {
				t.Fatalf("CallableBySystem = %v, want %v", got, c.system)
			}
		})
	}
}

func mustValidateSchema(t *testing.T, params string) ToolSchema {
	t.Helper()
	s, err := NewToolSchema("t", "", json.RawMessage(params), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ValidateArguments checks a call's arguments object against the declared
// keywords — type (integer included), required, properties, items,
// additionalProperties, enum, and const — and nothing else: bounds like
// minLength stay the executor's check, and null reads as absent except
// where a declared "null" type makes it a real value.
func TestToolSchemaValidateArguments(t *testing.T) {
	pathSchema := `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`
	nullableSchema := `{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"integer"}},"required":["path"]}`
	cases := []struct {
		name   string
		params string
		args   string
		want   string // error substring; "" means the call must pass
	}{
		{"required missing", pathSchema, `{}`, "arguments.path: required property missing"},
		{"wrong type", pathSchema, `{"path":5}`, "arguments.path"},
		{"integer accepts whole", `{"type":"object","properties":{"n":{"type":"integer"}}}`, `{"n":2}`, ""},
		{"integer rejects fraction", `{"type":"object","properties":{"n":{"type":"integer"}}}`, `{"n":1.5}`, "arguments.n"},
		{"number accepts fraction", `{"type":"object","properties":{"n":{"type":"number"}}}`, `{"n":1.5}`, ""},
		{"nested required missing", `{"type":"object","properties":{"opts":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}}`, `{"opts":{}}`, "arguments.opts.n"},
		{"nested wrong type", `{"type":"object","properties":{"opts":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}}}`, `{"opts":{"n":"x"}}`, "arguments.opts.n"},
		{"array item wrong type", `{"type":"object","properties":{"xs":{"type":"array","items":{"type":"integer"}}}}`, `{"xs":[1,"a"]}`, "arguments.xs[1]"},
		{"additional property refused", `{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`, `{"path":"a","pth":"b"}`, "arguments.pth: additional property not allowed"},
		{"declared property allowed", `{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`, `{"path":"a"}`, ""},
		{"null undeclared skipped", `{"type":"object","properties":{},"additionalProperties":{"type":"string"}}`, `{"x":null}`, ""},
		{"null undeclared wrong type still checked", `{"type":"object","properties":{},"additionalProperties":{"type":"string"}}`, `{"x":5}`, "arguments.x"},
		{"enum rejects", `{"type":"object","properties":{"mode":{"enum":["a","b"]}}}`, `{"mode":"c"}`, "arguments.mode: value not in enum"},
		{"enum accepts", `{"type":"object","properties":{"mode":{"enum":["a","b"]}}}`, `{"mode":"a"}`, ""},
		{"const rejects", `{"type":"object","properties":{"v":{"const":"x"}}}`, `{"v":"y"}`, "arguments.v: value does not match const"},
		{"const accepts", `{"type":"object","properties":{"v":{"const":"x"}}}`, `{"v":"x"}`, ""},
		{"null optional skipped", nullableSchema, `{"path":"a","limit":null}`, ""},
		{"null required is missing", nullableSchema, `{"path":null}`, "arguments.path: required property missing"},
		{"empty args no required", `{"type":"object","properties":{"path":{"type":"string"}}}`, ``, ""},
		{"whitespace args no required", `{"type":"object","properties":{"path":{"type":"string"}}}`, `   `, ""},
		{"empty args required", nullableSchema, ``, "arguments.path: required property missing"},
		{"whitespace args required", nullableSchema, `   `, "arguments.path: required property missing"},
		{"truncated json", nullableSchema, `{`, "arguments are not valid JSON"},
		{"null type accepts null", `{"type":"object","properties":{"v":{"type":"null"}}}`, `{"v":null}`, ""},
		{"ignored keyword", `{"type":"object","properties":{"s":{"type":"string","minLength":3}}}`, `{"s":"a"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := mustValidateSchema(t, tc.params)
			err := s.ValidateArguments(json.RawMessage(tc.args))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("ValidateArguments(%s) = %v, want nil", tc.args, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateArguments(%s) = %v, want an error containing %q", tc.args, err, tc.want)
			}
		})
	}
}

// An unparseable parameters schema fails open: the call validates
// nothing rather than blocking on a declaration bug.
func TestToolSchemaValidateArgumentsBadSchema(t *testing.T) {
	s := mustValidateSchema(t, `{}`)
	s.parameters = json.RawMessage(`{not json`)
	if err := s.ValidateArguments(json.RawMessage(`{"anything":1}`)); err != nil {
		t.Fatalf("unparseable schema must fail open, got %v", err)
	}
}

package deliverymcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// mediaRequiredSchema declares one required string parameter, so a malformed
// call is refused by the schema rather than by the tool.
func mediaRequiredSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	params := json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"]}`)
	s, err := valueobject.NewToolSchema(name, "the "+name+" tool", params, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// mediaValidateFixture is one generate_image tool that records whether it ran.
func mediaValidateFixture(t *testing.T) ([]dservice.Tool, *bool) {
	t.Helper()
	ran := new(bool)
	tools := []dservice.Tool{&fakeMediaTool{
		schema: mediaRequiredSchema(t, "generate_image"),
		fn: func(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
			*ran = true
			return dservice.ToolResult{Text: "image saved"}, nil
		},
	}}
	return tools, ran
}

func TestMediaCallMissingRequiredArgumentIsRefusedBeforeExecute(t *testing.T) {
	tools, ran := mediaValidateFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("a malformed call is a tool error, not a protocol error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("missing required argument must be an error result: %+v", res)
	}
	if !strings.HasPrefix(res.Text(), "error: invalid generate_image input: ") {
		t.Fatalf("error text = %q, want the #189 prefix", res.Text())
	}
	if *ran {
		t.Fatal("tool.Execute ran for a call the schema refused")
	}
}

func TestMediaCallWrongTypeArgumentIsRefusedBeforeExecute(t *testing.T) {
	tools, ran := mediaValidateFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", json.RawMessage(`{"prompt":1}`))
	if err != nil {
		t.Fatalf("a malformed call is a tool error, not a protocol error: %v", err)
	}
	if !res.IsError || !strings.HasPrefix(res.Text(), "error: invalid generate_image input: ") {
		t.Fatalf("wrong-typed argument must answer the invalid-input error: %+v", res)
	}
	if *ran {
		t.Fatal("tool.Execute ran for a call the schema refused")
	}
}

func TestMediaCallWellFormedArgumentStillExecutes(t *testing.T) {
	tools, ran := mediaValidateFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", json.RawMessage(`{"prompt":"a cat"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("a valid call must not be refused: %s", res.Text())
	}
	if !*ran {
		t.Fatal("tool.Execute did not run for a valid call")
	}
}

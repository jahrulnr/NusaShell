package deliverymcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

func TestCatalogServerAddsSchemaArgumentHint(t *testing.T) {
	cat := Catalog{
		Name:  "board",
		Tools: []mcp.Tool{{Name: "get", InputSchema: schema(map[string]any{"ref": str("ticket")}, "ref")}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{}, errors.New(`ticket ref is required: "#12", "12", or the ticket id`)
		},
	}
	server := cat.Server("c_1")
	_, err := server.Call(context.Background(), "get", json.RawMessage(`{"id":"tk_x"}`))
	if err == nil {
		t.Fatal("expected failed call")
	}
	want := `ticket ref is required: "#12", "12", or the ticket id (hint: unknown argument "id" for board_get; missing required argument "ref" for board_get — it takes: ref (required))`
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestCatalogCallWithHintUsesCatalogToolNameAndSortsUnknownKeys(t *testing.T) {
	cat := Catalog{
		Name:  "board",
		Tools: []mcp.Tool{{Name: "get", InputSchema: schema(map[string]any{"ref": str("ticket"), "limit": num("limit")}, "ref")}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{}, errors.New("backend refused")
		},
	}
	_, err := cat.CallWithHint(context.Background(), "c_1", "get", json.RawMessage(`{"ref":"#1","z":"z","id":"tk_x","foo":"f"}`))
	if err == nil {
		t.Fatal("expected failed call")
	}
	want := `backend refused (hint: unknown arguments "foo", "id", "z" for board_get — it takes: ref (required), limit)`
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestCatalogCallWithHintSkillWrongArgument(t *testing.T) {
	cat := Catalog{
		Name:  "skill",
		Tools: []mcp.Tool{{Name: "read", InputSchema: schema(map[string]any{"name": str("skill name")}, "name")}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{}, errors.New("skill name is required")
		},
	}
	_, err := cat.CallWithHint(context.Background(), "c_1", "read", json.RawMessage(`{"skill":"board"}`))
	if err == nil {
		t.Fatal("expected failed call")
	}
	for _, want := range []string{
		"skill name is required",
		`unknown argument "skill" for skill_read`,
		`missing required argument "name" for skill_read`,
		"name (required)",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	_, err = cat.CallWithHint(context.Background(), "c_1", "read", json.RawMessage(`{"name":""}`))
	if err == nil || !strings.Contains(err.Error(), `missing required argument "name"`) {
		t.Fatalf("empty required argument error = %v", err)
	}
}

func TestCatalogCallWithHintAnnotatesMCPErrorResult(t *testing.T) {
	cat := Catalog{
		Name:  "media",
		Tools: []mcp.Tool{{Name: "generate_image", InputSchema: schema(map[string]any{"prompt": str("prompt")}, "prompt")}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.ErrorResult("error: invalid generate_image input: prompt is required"), nil
		},
	}
	res, err := cat.CallWithHint(context.Background(), "c_1", "generate_image", json.RawMessage(`{"text":"a cat"}`))
	if err != nil || !res.IsError {
		t.Fatalf("call = %+v, %v; want MCP error result", res, err)
	}
	want := `error: invalid generate_image input: prompt is required (hint: unknown argument "text" for media_generate_image; missing required argument "prompt" for media_generate_image — it takes: prompt (required))`
	if res.Text() != want {
		t.Fatalf("error result = %q, want %q", res.Text(), want)
	}
}

func TestCatalogCallWithHintLeavesSchemaWithoutPropertiesUntouched(t *testing.T) {
	cat := Catalog{
		Name:  "plain",
		Tools: []mcp.Tool{{Name: "call", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{}, errors.New("original error")
		},
	}
	_, err := cat.CallWithHint(context.Background(), "c_1", "call", json.RawMessage(`{"extra":true}`))
	if err == nil || err.Error() != "original error" {
		t.Fatalf("error = %v, want original error without hint", err)
	}
}

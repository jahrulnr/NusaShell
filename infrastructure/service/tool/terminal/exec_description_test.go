//go:build linux

package toolexec

import (
	"encoding/json"
	"strings"
	"testing"
)

// The description an exec call may carry is metadata for the owner and a lead
// thread: execution ignores it, so the same command runs and answers the same
// output with or without one. It is advertised in the schema and never
// required.
func TestExecDescriptionIsAdvertisedAndIgnored(t *testing.T) {
	tool := newTool(t)
	schema := string(tool.Schema().Parameters())
	if !strings.Contains(schema, `"description"`) || !strings.Contains(schema, "Never executed") {
		t.Fatalf("exec schema does not advertise the description: %s", schema)
	}
	var params struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tool.Schema().Parameters(), &params); err != nil {
		t.Fatal(err)
	}
	if _, ok := params.Properties["description"]; !ok {
		t.Fatalf("description is not a schema property: %s", schema)
	}
	for _, r := range params.Required {
		if r == "description" {
			t.Fatal("description must stay optional")
		}
	}

	plain, err := tool.Execute(testContext(), mustCall(t, "desc-a", `{"command":"printf run"}`, 0), nil)
	if err != nil {
		t.Fatalf("Execute without a description: %v", err)
	}
	described, err := tool.Execute(testContext(), mustCall(t, "desc-b",
		`{"description":"Print the word run","command":"printf run"}`, 0), nil)
	if err != nil {
		t.Fatalf("Execute with a description: %v", err)
	}
	if strings.TrimSpace(described.Text) != strings.TrimSpace(plain.Text) {
		t.Fatalf("description changed the result: %q vs %q", described.Text, plain.Text)
	}
	if !strings.HasPrefix(described.Text, "run") || strings.Contains(described.Text, "Print the word") {
		t.Fatalf("the description leaked into the output: %q", described.Text)
	}
}

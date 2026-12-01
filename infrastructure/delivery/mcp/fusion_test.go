package deliverymcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// The sidekick tool takes wait as an optional boolean: only the brief is
// required, and wait false is described as the way to return early.
func TestSidekickToolTakesAnOptionalWait(t *testing.T) {
	for _, tool := range Fusion(nil).Tools {
		if tool.Name != "sidekick" {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Type        string `json:"type"`
				Description string `json:"description"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		wait, ok := s.Properties["wait"]
		if !ok || wait.Type != "boolean" || !strings.Contains(wait.Description, "Default true") {
			t.Fatalf("wait property = %+v", wait)
		}
		if len(s.Required) != 1 || s.Required[0] != "message" {
			t.Fatalf("required = %v, want only message", s.Required)
		}
		if !strings.Contains(tool.Description, "With wait false") {
			t.Fatalf("the description does not name wait false")
		}
		return
	}
	t.Fatal("no sidekick tool")
}

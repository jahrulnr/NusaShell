package deliverymcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appproject "github.com/jahrulnr/nusashell/application/project"
)

type createProjectStub struct {
	name    string
	folders []string
	pinned  bool
}

func (s *createProjectStub) Create(_ context.Context, name string, folders []string, pinned bool) (appproject.View, error) {
	s.name, s.folders, s.pinned = name, append([]string(nil), folders...), pinned
	at := time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC)
	return appproject.View{ID: "p_new", Name: name, Folders: folders, Pinned: pinned, CreatedAt: at, UpdatedAt: at}, nil
}

func conversationCatalogForCreateProject(creator *createProjectStub) Catalog {
	app := appcontrol.New(context.Background(), nil, nil, nil, nil, nil, nil, creator, nil, nil, nil, nil, nil)
	return Conversation(app)
}

// The MCP schema names the contract an agent can act on: existing folders are
// mandatory, name and pinned stay optional, and the description warns that the
// tool neither creates directories nor moves the caller.
func TestCreateProjectToolSchema(t *testing.T) {
	cat := conversationCatalogForCreateProject(&createProjectStub{})
	for _, tool := range cat.Tools {
		if tool.Name != "create_project" {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Type     string `json:"type"`
				MinItems int    `json:"minItems"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Required) != 1 || s.Required[0] != "folders" {
			t.Fatalf("required = %v, want only folders", s.Required)
		}
		if got := s.Properties["folders"]; got.Type != "array" || got.MinItems != 1 {
			t.Fatalf("folders schema = %+v", got)
		}
		if !strings.Contains(tool.Description, "already exists") || !strings.Contains(tool.Description, "does not move your thread") {
			t.Fatalf("description does not carry the existing-folder and no-move contract: %q", tool.Description)
		}
		return
	}
	t.Fatal("no create_project tool")
}

// The catalog boundary only decodes and renders: the same values reach the
// application, and the created project id comes back as JSON for spawn.
func TestCreateProjectCallDelegatesAndAnswersTheProject(t *testing.T) {
	creator := &createProjectStub{}
	cat := conversationCatalogForCreateProject(creator)
	res, err := cat.Call(t.Context(), "c_self", "create_project", json.RawMessage(`{"name":"Site","folders":["/tmp/site"],"pinned":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if creator.name != "Site" || len(creator.folders) != 1 || creator.folders[0] != "/tmp/site" || !creator.pinned {
		t.Fatalf("delegated input = %q %v pinned %v", creator.name, creator.folders, creator.pinned)
	}
	var out struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		Folders []string `json:"folders"`
		Pinned  bool     `json:"pinned"`
	}
	if err := json.Unmarshal([]byte(res.Text()), &out); err != nil {
		t.Fatalf("result is not project JSON: %v\n%s", err, res.Text())
	}
	if out.ID != "p_new" || out.Name != "Site" || len(out.Folders) != 1 || out.Folders[0] != "/tmp/site" || !out.Pinned {
		t.Fatalf("project = %+v", out)
	}
}

package job

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestFusionToolsAreOfferedToALeadOnly(t *testing.T) {
	tools := map[string]dservice.Tool{}
	for _, name := range append([]string{"read_file"}, FusionTools...) {
		schema, err := valueobject.NewToolSchema(name, name, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
		if err != nil {
			t.Fatal(err)
		}
		tools[name] = quickTool{schema}
	}
	driver := EnvironmentBundle{Tools: tools}
	names := func(conv *aggregate.Conversation) []string {
		var out []string
		for _, s := range RoomTools(conv, driver) {
			out = append(out, s.Name())
		}
		return out
	}
	plain, _ := aggregate.NewConversation("")
	if got := names(plain); !slices.Equal(got, []string{"read_file"}) {
		t.Fatalf("a room running alone is offered %v", got)
	}
	lead, _ := aggregate.NewConversation("")
	if err := lead.SetFusion("fusion_x"); err != nil {
		t.Fatal(err)
	}
	if got := names(lead); !slices.Equal(got, []string{"read_file", "sidekick", "sidekick_answer", "sidekick_stop", "sidekick_wait"}) {
		t.Fatalf("a lead is offered %v", got)
	}
}

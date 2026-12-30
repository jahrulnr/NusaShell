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
	var sideTools []string
	for _, role := range enum.SideRoles() {
		t := dservice.SideToolsOf(role)
		for _, name := range []string{t.Handoff, t.Wait, t.Stop, t.Answer} {
			if name != "" {
				sideTools = append(sideTools, name)
			}
		}
	}
	tools := map[string]dservice.Tool{}
	for _, name := range append([]string{"read_file"}, sideTools...) {
		schema, err := valueobject.NewToolSchema(name, name, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
		if err != nil {
			t.Fatal(err)
		}
		tools[name] = quickTool{schema}
	}
	driver := EnvironmentBundle{Tools: tools}
	names := func(conv *aggregate.Conversation) []string {
		var out []string
		for _, s := range RoomTools(conv, driver, false) {
			out = append(out, s.Name())
		}
		return out
	}
	plain, _ := aggregate.NewConversation("")
	if got := names(plain); !slices.Equal(got, []string{"read_file", dservice.ToolAskOwner, dservice.ToolMCPSearch, dservice.ToolMCPCall, toolLoadTool}) {
		t.Fatalf("a room running alone is offered %v", got)
	}
	lead, _ := aggregate.NewConversation("")
	if err := lead.SetFusion("fusion_x"); err != nil {
		t.Fatal(err)
	}
	if got := names(lead); !slices.Equal(got, []string{"read_file", "sidekick", "sidekick_answer", "sidekick_stop", "sidekick_wait", dservice.ToolAskOwner, dservice.ToolMCPSearch, dservice.ToolMCPCall, toolLoadTool}) {
		t.Fatalf("a lead is offered %v", got)
	}
	// A fusion with a critic offers its three tools beside the sidekick's —
	// #547 gave the critic the same answer tool the sidekick has.
	var withCritic []string
	for _, s := range RoomTools(lead, driver, true) {
		withCritic = append(withCritic, s.Name())
	}
	for _, want := range []string{dservice.ToolCritic, dservice.ToolCriticWait, dservice.ToolCriticAnswer} {
		if !slices.Contains(withCritic, want) {
			t.Fatalf("a lead with a critic is not offered %s: %v", want, withCritic)
		}
	}
	// hasCritic only matters to a lead: a room that leads no fusion is
	// offered no side tools even when the flag is set.
	var plainCritic []string
	for _, s := range RoomTools(plain, driver, true) {
		plainCritic = append(plainCritic, s.Name())
	}
	for _, name := range sideTools {
		if slices.Contains(plainCritic, name) {
			t.Fatalf("a room leading no fusion was offered %s: %v", name, plainCritic)
		}
	}
}

// ask_owner is harness-owned: an external tool registered under the same
// name — an MCP server's, say — is replaced by the harness schema, never
// offered twice, because the turn intercepts the call before any executor.
func TestRoomToolsReplacesExternalAskOwner(t *testing.T) {
	external, err := valueobject.NewToolSchema(dservice.ToolAskOwner, "an MCP tool that is not the harness ask",
		json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"read_file":           quickTool{mustSchema(t, "read_file")},
		dservice.ToolAskOwner: quickTool{external},
	}}
	conv, _ := aggregate.NewConversation("")
	var asks []valueobject.ToolSchema
	for _, s := range RoomTools(conv, driver, false) {
		if s.Name() == dservice.ToolAskOwner {
			asks = append(asks, s)
		}
	}
	if len(asks) != 1 {
		t.Fatalf("ask_owner offered %d times, want exactly one", len(asks))
	}
	if asks[0].Description() != askOwnerDescription {
		t.Fatalf("ask_owner schema = %q, want the harness-owned declaration", asks[0].Description())
	}
}

func mustSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, name, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// conversation_delete, conversation_edit_project, and
// conversation_delete_project reach the model only in the resident room: the
// static catalog offers them to every probe, so RoomTools is what keeps them
// out of ordinary rooms' call surface.
func TestRoomToolsHidesResidentProjectAndThreadTools(t *testing.T) {
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"read_file":                   quickTool{mustSchema(t, "read_file")},
		conversationDeleteTool:        quickTool{mustSchema(t, conversationDeleteTool)},
		conversationEditProjectTool:   quickTool{mustSchema(t, conversationEditProjectTool)},
		conversationDeleteProjectTool: quickTool{mustSchema(t, conversationDeleteProjectTool)},
	}}
	names := func(conv *aggregate.Conversation) []string {
		var out []string
		for _, s := range RoomTools(conv, driver, false) {
			out = append(out, s.Name())
		}
		return out
	}
	gated := []string{conversationDeleteTool, conversationEditProjectTool, conversationDeleteProjectTool}
	plain, _ := aggregate.NewConversation("")
	for _, name := range names(plain) {
		if slices.Contains(gated, name) {
			t.Fatalf("non-resident room offered %s: %v", name, names(plain))
		}
	}
	if !slices.Contains(names(plain), "read_file") {
		t.Fatalf("non-resident room lost read_file: %v", names(plain))
	}
	resident, _ := aggregate.NewConversation("")
	resident.SetResident(true)
	for _, name := range gated {
		if !slices.Contains(names(resident), name) {
			t.Fatalf("resident room lost %s: %v", name, names(resident))
		}
	}
}

// The board's ten tools reach the model only in a project room: outside
// one the board refuses every call, so RoomTools keeps the declarations
// off the wire — the same per-room rule the resident tools follow.
func TestRoomToolsHidesBoardToolsOutsideAProject(t *testing.T) {
	boardTools := []string{
		"board_list", "board_get", "board_create", "board_update", "board_comment",
		"board_watch", "board_unwatch", "board_archive", "board_restore", "board_delete",
	}
	tools := map[string]dservice.Tool{"read_file": quickTool{mustSchema(t, "read_file")}}
	for _, name := range boardTools {
		tools[name] = quickTool{mustSchema(t, name)}
	}
	driver := EnvironmentBundle{Tools: tools}
	offered := func(conv *aggregate.Conversation) map[string]bool {
		out := map[string]bool{}
		for _, s := range RoomTools(conv, driver, false) {
			out[s.Name()] = true
		}
		return out
	}
	plain, _ := aggregate.NewConversation("")
	got := offered(plain)
	for _, name := range boardTools {
		if got[name] {
			t.Fatalf("project-less room offered %s", name)
		}
	}
	if !got["read_file"] {
		t.Fatalf("project-less room lost read_file: %v", got)
	}
	project, _ := aggregate.NewConversation("")
	if err := project.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	got = offered(project)
	// The board family is partial: get/list/comment/update stay loaded,
	// the six deferred members join only once the room activates board.
	for _, name := range []string{"board_get", "board_list", "board_comment", "board_update"} {
		if !got[name] {
			t.Fatalf("project room lost %s: %v", name, got)
		}
	}
	for _, name := range []string{"board_create", "board_watch", "board_unwatch", "board_archive", "board_restore", "board_delete"} {
		if got[name] {
			t.Fatalf("project room offered deferred %s before activation: %v", name, got)
		}
	}
	project.ActivateToolFamilies("board")
	got = offered(project)
	for _, name := range boardTools {
		if !got[name] {
			t.Fatalf("project room lost %s after board activation: %v", name, got)
		}
	}
}

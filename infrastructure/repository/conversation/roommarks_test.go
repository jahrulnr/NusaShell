package repoconversation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// patchMeta rewrites one stored meta.json the way a released or foreign
// writer could have left it: the test edits the record, not the aggregate.
func patchMeta(t *testing.T, r *ConversationRepository, id string, patch func(map[string]any)) {
	t.Helper()
	path := filepath.Join(r.convDir(id), metaFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	patch(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A stored record that carries two roles still opens: Role derives the
// most confined one, and every mark survives on the aggregate.
func TestStoredDualRoleOpensAsMostConfined(t *testing.T) {
	r := newRepo(t).(*ConversationRepository)
	if err := r.Save(t.Context(), newConv(t, "c_dual")); err != nil {
		t.Fatal(err)
	}
	patchMeta(t, r, "c_dual", func(doc map[string]any) {
		doc["sidekickOf"] = "c_lead"
		doc["resident"] = true
	})
	got, err := r.Load(t.Context(), "c_dual")
	if err != nil {
		t.Fatal(err)
	}
	if got.Role() != enum.RoomSidekick {
		t.Fatalf("Role() = %v, want sidekick", got.Role())
	}
	if got.Marks().SidekickOf != "c_lead" || !got.Marks().Resident {
		t.Fatalf("marks = %+v", got.Marks())
	}
	info, err := r.Info(t.Context(), "c_dual")
	if err != nil {
		t.Fatal(err)
	}
	if info.Role() != enum.RoomSidekick {
		t.Fatalf("Info Role() = %v, want sidekick", info.Role())
	}
}

// A sandboxed record that contradicts itself — confined to the harness
// yet bound to an agent — still fails to open.
func TestStoredSandboxedAgentBindingFailsToOpen(t *testing.T) {
	r := newRepo(t).(*ConversationRepository)
	if err := r.Save(t.Context(), newConv(t, "c_sandbox")); err != nil {
		t.Fatal(err)
	}
	patchMeta(t, r, "c_sandbox", func(doc map[string]any) {
		doc["agentId"] = "a_x"
		doc["sandboxed"] = true
	})
	if _, err := r.Load(t.Context(), "c_sandbox"); !errors.Is(err, aggregate.ErrRoomSandboxed) {
		t.Fatalf("Load err = %v, want ErrRoomSandboxed", err)
	}
}

// Each single mark survives a save and a load.
func TestEachRoleMarkRoundTrips(t *testing.T) {
	repo := newRepo(t)
	for _, tc := range []struct {
		name string
		id   string
		set  func(*aggregate.Conversation) error
		role enum.RoomRole
		mark func(*aggregate.Conversation) bool
	}{
		{"resident", "c_resident", func(c *aggregate.Conversation) error { return c.SetResident(true) }, enum.RoomResident, func(c *aggregate.Conversation) bool { return c.Marks().Resident }},
		{"watch", "c_watch", func(c *aggregate.Conversation) error { return c.SetWatchOf("c_res") }, enum.RoomWatch, func(c *aggregate.Conversation) bool { return c.Marks().WatchOf == "c_res" }},
		{"sidekick", "c_sidekick", func(c *aggregate.Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") }, enum.RoomSidekick, func(c *aggregate.Conversation) bool { return c.Marks().SidekickOf == "c_lead" }},
		{"critic", "c_critic", func(c *aggregate.Conversation) error { return c.SetSideOf(enum.RoomCritic, "c_lead") }, enum.RoomCritic, func(c *aggregate.Conversation) bool { return c.Marks().CriticOf == "c_lead" }},
		{"sandboxed", "c_sandboxed", func(c *aggregate.Conversation) error { return c.SetSandboxed() }, enum.RoomOwner, func(c *aggregate.Conversation) bool { return c.Marks().Sandboxed }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv := newConv(t, tc.id)
			if err := tc.set(conv); err != nil {
				t.Fatal(err)
			}
			if err := repo.Save(t.Context(), conv); err != nil {
				t.Fatal(err)
			}
			got, err := repo.Load(t.Context(), tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if got.Role() != tc.role {
				t.Fatalf("Role() = %v, want %v", got.Role(), tc.role)
			}
			if !tc.mark(got) {
				t.Fatalf("mark lost: %+v", got.Marks())
			}
		})
	}
}

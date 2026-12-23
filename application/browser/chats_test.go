package appbrowser

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// For picks the browser a call drives: the owner's by thread for an
// unscoped turn or a whole-host grant, the chat's own — keyed by its
// profile name — for every other scoped turn. A confined turn with no
// bound chat, or no chats browser wired, is refused; so is each of the
// four own-browser tools on a confined turn.
func TestAppForChoosesBrowser(t *testing.T) {
	owner := New(nil, nil, nil, nil)
	chats := New(nil, nil, nil, nil)
	owner.UseChats(chats)

	// Unscoped and whole-host turns drive the owner's browser by thread.
	for name, ctx := range map[string]context.Context{
		"unscoped": context.Background(),
		"whole host": dservice.WithContactAccess(context.Background(), valueobject.AccessRules{
			Tools: []valueobject.AccessCategory{
				valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessExec,
				valueobject.AccessNetwork, valueobject.AccessSendFiles, valueobject.AccessBrowser, valueobject.AccessMemory,
			},
			MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
			Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
			MemoryScope: valueobject.MemoryScopeOwner,
		}),
	} {
		got, key, err := owner.For(ctx, "c_1", "browser_navigate")
		if err != nil || got != owner || key != "c_1" {
			t.Errorf("%s: For = %v, %q, %v — want the owner's app and the thread id", name, got, key, err)
		}
	}

	confined := valueobject.AccessRules{Tools: []valueobject.AccessCategory{valueobject.AccessBrowser, valueobject.AccessNetwork}}
	scoped := dservice.WithContactAccess(context.Background(), confined)

	// A confined turn with a bound chat drives the chats browser under
	// the chat's profile name.
	chatCtx := dservice.WithBrowserChat(scoped, "chat-abc")
	got, key, err := owner.For(chatCtx, "c_1", "browser_navigate")
	if err != nil || got != chats || key != "chat-abc" {
		t.Fatalf("confined with chat: For = %v, %q, %v — want the chats app and the profile", got, key, err)
	}

	// No bound chat: refused, never the owner's browser.
	if _, _, err := owner.For(scoped, "c_1", "browser_navigate"); apperror.As(err).StatusCode() != 403 {
		t.Fatalf("confined without a chat = %v, want 403", err)
	}

	// No chats browser wired: refused the same way.
	unwired := New(nil, nil, nil, nil)
	if _, _, err := unwired.For(chatCtx, "c_1", "browser_navigate"); apperror.As(err).StatusCode() != 403 {
		t.Fatalf("confined with no chats app = %v, want 403", err)
	}

	// Each own-browser tool is refused on a confined turn even with the
	// chat bound.
	for _, tool := range []string{"browser_profile", "browser_vault_fill", "browser_get_annotation", "browser_lock"} {
		if _, _, err := owner.For(chatCtx, "c_1", tool); apperror.As(err).StatusCode() != 403 {
			t.Errorf("%s on a confined turn = %v, want 403", tool, err)
		}
	}
}

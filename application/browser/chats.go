package appbrowser

import (
	"context"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseChats sets the browser that contacts' chats drive. It is a separate
// App over a separate browser, so nothing of the owner's — profiles, tabs,
// saved logins, secrets, history, the Desktop lease — is reachable from it.
func (a *App) UseChats(chats *App) { a.chats = chats }

// For answers which browser a tool call drives and the key of its tabs
// there: the owner's by thread, or the chat's own by its profile name. A
// contact's turn that cannot be tied to a chat is refused; it never falls
// back to the owner's browser.
func (a *App) For(ctx context.Context, convID, tool string) (*App, string, error) {
	if dservice.OwnBrowser(ctx) {
		return a, convID, nil
	}
	if dservice.OwnBrowserTool(tool) {
		return nil, "", apperror.NewCoded(403, "browser_access", tool+" is not available in a chat's browser", nil)
	}
	profile, ok := dservice.BrowserChatFrom(ctx)
	if !ok || a.chats == nil {
		return nil, "", apperror.NewCoded(403, "browser_access", "this chat has no browser", nil)
	}
	return a.chats, profile, nil
}

package service

import "context"

type browserChatCtxKey struct{}

// WithBrowserChat binds the browser profile of the chat a contact's turn
// answers (valueobject.ChatSource.BrowserProfile).
func WithBrowserChat(ctx context.Context, profile string) context.Context {
	return context.WithValue(ctx, browserChatCtxKey{}, profile)
}

// BrowserChatFrom returns the chat browser profile bound to this turn's
// context, if any.
func BrowserChatFrom(ctx context.Context) (string, bool) {
	profile, _ := ctx.Value(browserChatCtxKey{}).(string)
	return profile, profile != ""
}

// OwnBrowser reports whether the turn drives the owner's own browser: an
// unscoped turn, or a grant that covers the whole host. Every other scoped
// turn may only drive its chat's browser.
func OwnBrowser(ctx context.Context) bool {
	rules, scoped := ContactAccessFrom(ctx)
	return !scoped || rules.AllowsHostExec()
}

// ownBrowserTools act on things only the owner's browser has: named
// profiles, the login vault, page marks, a watching owner to lock out,
// and the owner's own files — a contact's browser never opens them.
var ownBrowserTools = map[string]bool{
	"browser_profile": true, "browser_vault_fill": true,
	"browser_get_annotation": true, "browser_lock": true,
	"browser_open_file": true,
}

// OwnBrowserTool reports whether a browser tool works only in the owner's
// own browser.
func OwnBrowserTool(name string) bool { return ownBrowserTools[name] }

package deliverymcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Environment the relay child reads.
const (
	EnvURL   = "NUSASHELL_MCP_URL"
	EnvToken = "NUSASHELL_MCP_TOKEN"
	// EnvToolset names the tool set a launched server serves, so a change
	// in it reopens the agent's session with the new tool list — the
	// fusion server carries it while its fusion has a critic.
	EnvToolset = "NUSASHELL_MCP_TOOLSET"
)

// ToolsetCritic is the tool set name of a fusion that has a critic.
const ToolsetCritic = "critic"

// Grant is what one MCP token resolves to: the thread it serves and, for a
// contact-scoped token, the turn context carrying that contact's access
// rules. A nil Scope is the owner's standing token.
type Grant struct {
	ConversationID string
	Scope          context.Context
}

// Grants maps per-thread tokens to threads. A token lets an agent's relay
// call the built-in servers as that thread and nothing else. Tokens live
// in memory: agents are children of this process and die with it.
type Grants struct {
	mu     sync.Mutex
	byConv map[string]string
	byTok  map[string]Grant
	// active counts the live scoped tokens per thread; while one runs, the
	// thread's owner token resolves to nothing so a stale relay cannot
	// keep owner reach beside a contact's.
	active map[string]int
}

// NewGrants returns an empty grant table.
func NewGrants() *Grants {
	return &Grants{byConv: map[string]string{}, byTok: map[string]Grant{}, active: map[string]int{}}
}

// mint returns a fresh token; callers hold the lock.
func mint() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// Token is the thread's token, minted on first use.
func (g *Grants) Token(convID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tok, ok := g.byConv[convID]; ok {
		return tok
	}
	tok := mint()
	g.byConv[convID] = tok
	g.byTok[tok] = Grant{ConversationID: convID}
	return tok
}

// ScopedToken mints a token bound to the turn context ctx carries: its
// contact's access rules ride the grant's scope, and releasing the token —
// when the turn ends — revokes it. While any scoped token for the thread
// is live, the owner token does not resolve.
func (g *Grants) ScopedToken(ctx context.Context, convID string) (string, func()) {
	scoped, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	tok := mint()
	g.byTok[tok] = Grant{ConversationID: convID, Scope: scoped}
	g.active[convID]++
	g.mu.Unlock()
	return tok, sync.OnceFunc(func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		if _, ok := g.byTok[tok]; ok {
			delete(g.byTok, tok)
			// The counter belongs to this token's registration: after a
			// revoke or a reused conversation id the entry may already
			// belong to a newer scoped token, which this release must
			// not clear.
			if g.active[convID] > 0 {
				g.active[convID]--
				if g.active[convID] == 0 {
					delete(g.active, convID)
				}
			}
		}
	})
}

// Bind ties a request's context to the grant's lifetime: the contact's
// rules ride it for the call's duration, and the grant ending cancels the
// request. An owner grant binds nothing.
func (g Grant) Bind(ctx context.Context) (context.Context, func()) {
	if g.Scope == nil {
		return ctx, func() {}
	}
	rules, ok := dservice.ContactAccessFrom(g.Scope)
	if !ok {
		return ctx, func() {}
	}
	bctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.Scope, cancel)
	bctx = dservice.WithContactAccess(bctx, rules)
	if profile, ok := dservice.BrowserChatFrom(g.Scope); ok {
		bctx = dservice.WithBrowserChat(bctx, profile)
	}
	return bctx, func() { stop(); cancel() }
}

// Resolve answers what a presented token is good for: its thread and,
// when scoped, the live turn context. A scoped token whose turn ended, an
// unknown token, and the owner token while a scoped token runs all fail.
func (g *Grants) Resolve(token string) (Grant, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.byTok[token]
	if !ok || (grant.Scope == nil && g.active[grant.ConversationID] > 0) || (grant.Scope != nil && grant.Scope.Err() != nil) {
		return Grant{}, false
	}
	return grant, true
}

// Revoke drops every credential a deleted thread holds — its owner token
// and any live scoped tokens. Scoped releases still own their cancel; the
// counter is only cleared, never driven negative.
func (g *Grants) Revoke(convID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tok, ok := g.byConv[convID]; ok {
		delete(g.byTok, tok)
		delete(g.byConv, convID)
	}
	for tok, grant := range g.byTok {
		if grant.ConversationID == convID {
			delete(g.byTok, tok)
		}
	}
	delete(g.active, convID)
}

// Launch tells agents how to start the built-in servers: this binary, run
// as `mcp run <server>`, relaying to the server at URL with the thread's
// token.
type Launch struct {
	Exec    string // this binary
	URL     string // this server, as the relay reaches it
	Grants  *Grants
	Servers []string
}

// For lists the servers an agent gets in a thread.
func (l Launch) For(convID string) []dservice.MCPServer {
	out := make([]dservice.MCPServer, 0, len(l.Servers))
	for _, name := range l.Servers {
		out = append(out, l.Server(convID, name))
	}
	return out
}

// Server is how an agent in a thread starts one built-in server.
func (l Launch) Server(convID, name string) dservice.MCPServer {
	return l.ServerWithToken(name, l.Grants.Token(convID))
}

// ServerWithToken is how an agent starts one built-in server under an
// already-minted token — a contact turn's scoped one, never the owner's.
func (l Launch) ServerWithToken(name, token string) dservice.MCPServer {
	return dservice.MCPServer{
		Name: name, Command: l.Exec, Args: []string{"mcp", "run", name},
		Env: map[string]string{EnvURL: l.URL, EnvToken: token},
		// This binary relays the call back to this process, which runs the
		// owner's hooks on it (ADR-0023 §8).
		Relay: true,
	}
}

// ServerWithToolset is Server with the tool set named in the child's
// environment. An empty toolset adds no variable: the launched server's
// environment changes exactly when the tool set does, so the agent's
// session — keyed by its servers' launch — reopens on the new tool list.
func (l Launch) ServerWithToolset(convID, name, toolset string) dservice.MCPServer {
	srv := l.Server(convID, name)
	if toolset != "" {
		srv.Env[EnvToolset] = toolset
	}
	return srv
}

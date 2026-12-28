package httpmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// chatBrowser is a dservice.Browser that records which conversation key
// and which context values each Open saw.
type chatBrowser struct {
	dservice.Browser
	convID  string
	scoped  bool
	tools   []valueobject.AccessCategory
	profile string
}

func (b *chatBrowser) Open(ctx context.Context, convID string) (dservice.BrowserSession, error) {
	rules, scoped := dservice.ContactAccessFrom(ctx)
	b.convID = convID
	b.scoped = scoped
	b.tools = rules.Tools
	b.profile, _ = dservice.BrowserChatFrom(ctx)
	return chatSession{}, nil
}
func (b *chatBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *chatBrowser) Tabs(string) []dservice.BrowserTab          { return nil }

// chatSession answers the navigate path with a fixed page and no image.
type chatSession struct{ dservice.BrowserSession }

func (chatSession) Navigate(context.Context, dservice.BrowserLoad) error { return nil }
func (chatSession) Screenshot(context.Context) ([]byte, error)           { return nil, nil }
func (chatSession) Page() dservice.BrowserPage {
	return dservice.BrowserPage{URL: "https://example.com/", Title: "Example", Width: 800, Height: 600}
}
func (chatSession) State() dservice.BrowserState { return dservice.BrowserState{} }

// A contact with browser+network on a scoped token lists the browser
// tools without the four that act on the owner's own browser, and a call
// drives the chats browser under the chat's profile name — its context
// carrying both the contact's rules and the profile. Memory and media
// stay refused.
func TestScopedBrowserChatRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()

	ownerBrowser := &chatBrowser{}
	chatsBrowser := &chatBrowser{}
	ownerApp := appbrowser.New(ownerBrowser, nil, nil, nil)
	chatsApp := appbrowser.New(chatsBrowser, nil, nil, nil)
	ownerApp.UseChats(chatsApp)

	var memCalls, mediaCalls int
	echo := func(name string, calls *int) deliverymcp.Catalog {
		return deliverymcp.Catalog{
			Name:  name,
			Tools: []mcp.Tool{{Name: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)}},
			Call: func(_ context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error) {
				*calls++
				return mcp.TextResult(convID + " " + name + " " + tool), nil
			},
		}
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{
		deliverymcp.Browser(ownerApp), echo("memory", &memCalls), echo("media", &mediaCalls),
	}, Guard: func(context.Context, context.Context, string, string, json.RawMessage) string { return "" }})
	srv := httptest.NewServer(r)
	defer srv.Close()

	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	rules := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{valueobject.AccessBrowser, valueobject.AccessNetwork},
	}
	ctx := dservice.WithContactAccess(context.Background(), rules)
	ctx = dservice.WithBrowserChat(ctx, "chat-abc")
	token, release := grants.ScopedToken(ctx, "c_1")
	defer release()

	// The list hides the four own-browser tools and keeps the rest.
	w := do(http.MethodGet, "/api/mcp/browser", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET browser = %d: %s", w.Code, w.Body.String())
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	if !names["browser_navigate"] || !names["browser_snapshot"] {
		t.Fatalf("the chat browser list lost ordinary tools: %v", names)
	}
	for _, own := range []string{"browser_profile", "browser_vault_fill", "browser_get_annotation", "browser_lock"} {
		if names[own] {
			t.Errorf("the chat browser list offered %s", own)
		}
	}

	// The call drives the chats browser under the chat's profile, and the
	// context it ran under carries the rules and the profile.
	w = do(http.MethodPost, "/api/mcp/browser", token, `{"tool":"browser_navigate","arguments":{"url":"https://example.com"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST browser_navigate = %d: %s", w.Code, w.Body.String())
	}
	if chatsBrowser.convID != "chat-abc" {
		t.Fatalf("the chats browser opened for %q, want the chat profile", chatsBrowser.convID)
	}
	if !chatsBrowser.scoped || len(chatsBrowser.tools) != 2 ||
		chatsBrowser.tools[0] != valueobject.AccessBrowser || chatsBrowser.tools[1] != valueobject.AccessNetwork {
		t.Fatalf("the call's rules = scoped:%v %v, want the contact's browser+network", chatsBrowser.scoped, chatsBrowser.tools)
	}
	if chatsBrowser.profile != "chat-abc" {
		t.Fatalf("the call's chat profile = %q, want chat-abc", chatsBrowser.profile)
	}
	if ownerBrowser.convID != "" {
		t.Fatalf("the owner's browser opened for %q on a confined turn", ownerBrowser.convID)
	}

	// Memory and media stay refused on both verbs.
	for _, path := range []string{"/api/mcp/memory", "/api/mcp/media"} {
		if w := do(http.MethodGet, path, token, ""); w.Code != http.StatusForbidden {
			t.Fatalf("GET %s = %d, want 403", path, w.Code)
		}
		if w := do(http.MethodPost, path, token, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusForbidden {
			t.Fatalf("POST %s = %d, want 403", path, w.Code)
		}
	}
	if memCalls != 0 || mediaCalls != 0 {
		t.Fatalf("denied catalogs were invoked: memory=%d media=%d", memCalls, mediaCalls)
	}
}

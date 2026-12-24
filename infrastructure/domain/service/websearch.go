package service

import (
	"context"
	"time"
)

// WebBackend is who serves web_search and web_fetch.
type WebBackend string

const (
	// WebBackendAuto uses the thread's own provider when its endpoint has
	// a native web surface, else the built-in metasearch.
	WebBackendAuto WebBackend = "auto"
	// WebBackendSearchwire always uses the built-in metasearch.
	WebBackendSearchwire WebBackend = "searchwire"
	// WebBackendProvider uses one chosen provider for every thread.
	WebBackendProvider WebBackend = "provider"
	// WebBackendACP asks the agent Settings → Web search names to search with
	// its own web tools; web_fetch stays on the metasearch.
	WebBackendACP WebBackend = "acp"
)

// WebSearchSettings are the live web tool settings with credentials
// resolved. Zero numbers and an empty user agent mean the search
// library's defaults; an empty key lets the library read its own
// environment variable.
type WebSearchSettings struct {
	Enabled  bool
	Backend  WebBackend
	Provider WebProvider // set when Backend is WebBackendProvider
	// ProviderProblem says why the provider backend's provider cannot serve
	// this call — it did not load, or its credential cannot be used. The
	// tools then use the metasearch and say so in backendFallback.
	ProviderProblem  string
	Limit            int
	Timeout          time.Duration
	MaxResponseBytes int64
	MaxRawBytes      int64
	UserAgent        string
	Brave            WebSearchSource
	Serper           WebSearchSource
	Tavily           WebSearchSource
	Pixabay          WebSearchSource
	Pexels           WebSearchSource
	YouTube          WebSearchSource
	Google           WebSearchSource
	GitHub           WebSearchGitHub
}

type WebSearchSource struct {
	Enabled bool
	Key     string
}

type WebSearchGitHub struct {
	Enabled      bool
	SearchIssues bool
	Token        string
}

// WebSearchConfigurer answers the current web tool settings. Tools ask on
// every call, so a change in Settings applies at once.
type WebSearchConfigurer interface {
	WebSearchSettings(ctx context.Context) (WebSearchSettings, error)
}

// WebAgentSearcher runs one web search on the agent the acp backend names,
// in a session opened for that search and discarded after it.
type WebAgentSearcher interface {
	AgentWebSearch(ctx context.Context, query string, limit int) (WebAgentAnswer, error)
}

// WebAgentAnswer is the agent's final answer to one search.
type WebAgentAnswer struct {
	AgentID string
	Model   string // the model that answered; "" when the agent reports none
	Text    string // Markdown, ending in a Sources list
}

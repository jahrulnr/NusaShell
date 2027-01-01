// Package toolweb adapts searchwire tool definitions into the domain tool
// port. Searchwire owns the tool semantics (names, descriptions, schemas,
// execution); this package only translates the contract — and carries the
// adapter concerns searchwire must not own: per-turn provider selection,
// conversation-owned output spilling, and document post-processing.
package toolweb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

const (
	// fetchTextBudget is the searchwire-side text cap for fetch — under the
	// domain's 32000-byte tool output budget so the JSON envelope (links,
	// llmsTxt, headers) fits alongside it. Larger pages spill to a
	// conversation artifact instead of silently eliding mid-document.
	fetchTextBudget = 20000
	// maxArtifactBytes bounds a spill copy — artifacts are extracted text,
	// already bounded upstream by searchwire's raw body limit.
	maxArtifactBytes = 32 << 20
	// backendFallbackMaxLen bounds the provider-fallback note embedded in
	// the output document.
	backendFallbackMaxLen = 200
)

// Tool runs one searchwire tool definition under the domain contract.
// When the backend policy names a provider that exposes the same
// capability as a plain API (OmniRoute, OpenCode), Execute prefers that
// endpoint with the provider's own credentials and falls back to
// searchwire on any failure.
// WebAdmitter decides whether a provider-native search may run under the
// local-models-only rule (ADR-0021); nil admits — tests and callers that
// never see switched projects wire none.
type WebAdmitter func(ctx context.Context, p service.WebProvider) error

type Tool struct {
	name       string // searchwire's tool name: search, fetch, answer
	schema     valueobject.ToolSchema
	off        valueobject.ToolSchema // the same schema, disabled
	outputs    drepo.ToolOutput       // conversation-owned spill store; may be nil
	settings   service.WebSearchConfigurer
	agents     service.WebAgentSearcher
	admit      WebAdmitter
	httpClient *http.Client     // injected transport; nil uses the default client
	calls      drepo.ModelCalls // the ledger RecordCalls set; nil records nothing

	// fixed runs a given definition instead of one built from settings —
	// New's tools, which wrap a definition the caller made.
	fixed func(context.Context, json.RawMessage) (json.RawMessage, error)

	// compiled caches the searchwire tool definition built for the
	// settings it was made for, so connections and parsed schemas are
	// reused between calls and rebuilt only when the settings change.
	searcherMu  sync.Mutex
	searcherFor service.WebSearchSettings
	compiled    *compiledTool

	// webSearchUnsupported records endpoint|model pairs that answered a
	// Responses web_search call with zero web_search_call items — the
	// capability is absent, not transient, so later calls skip the probe
	// instead of paying a doomed provider round-trip per search.
	unsupportedMu    sync.Mutex
	unsupportedProbe map[string]bool
}

// Tools adapts the named searchwire capabilities (searchwire.ToolSearch,
// ToolFetch, ToolSearchMedia, ToolSearchProducts, ToolSearchPlaces) into
// domain tools whose behavior follows the owner's live settings: each call
// reads them, so turning the tools off, adding a key, or changing a limit
// applies without a restart. A nil settings source runs on the library's
// defaults. Names advertised to models are prefixed "web_"
// (web_search, web_fetch, …) so they read as web capabilities rather than
// generic verbs. The opt-in Serper tools are offered only while a Serper
// key is configured.
func Tools(outputs drepo.ToolOutput, settings service.WebSearchConfigurer, agents service.WebAgentSearcher, admit WebAdmitter, names ...string) ([]service.Tool, error) {
	return toolsWithHTTPClient(outputs, settings, agents, admit, nil, names...)
}

// toolsWithHTTPClient is the constructor's transport-injection seam: unit
// tests keep searchwire off the network while production passes nil.
func toolsWithHTTPClient(outputs drepo.ToolOutput, settings service.WebSearchConfigurer, agents service.WebAgentSearcher, admit WebAdmitter, client *http.Client, names ...string) ([]service.Tool, error) {
	want := make(map[string]bool, len(names))
	for _, name := range names {
		want[strings.ToLower(strings.TrimSpace(name))] = true
	}
	// The seed only gives the opt-in tools their canonical schema
	// identity; it is never fixed or executed — the live schema and the
	// run come from the settings-built searcher in configured.
	seed := searchwire.Config{}
	if want[searchwire.ToolSearchProducts] || want[searchwire.ToolSearchPlaces] {
		on := true
		seed.Serper = searchwire.SerperConfig{Enabled: &on, APIKey: "schema-only"}
	}
	var tools []service.Tool
	for _, def := range searchwire.New(seed).Tools() {
		if len(want) > 0 && !want[def.Name] {
			continue
		}
		tool, err := newTool(def, outputs)
		if err != nil {
			return nil, err
		}
		tool.settings = settings
		tool.agents = agents
		tool.admit = admit
		tool.httpClient = client
		tools = append(tools, tool)
	}
	return tools, nil
}

// New wraps one fixed searchwire ToolDef: its Run serves every call. The
// advertised name gains a "web_" prefix when it does not already carry one.
func New(def searchwire.ToolDef, outputs drepo.ToolOutput) (service.Tool, error) {
	tool, err := newTool(def, outputs)
	if err != nil {
		return nil, err
	}
	tool.fixed = def.Run
	return tool, nil
}

func newTool(def searchwire.ToolDef, outputs drepo.ToolOutput) (*Tool, error) {
	name := def.Name
	if !strings.HasPrefix(name, "web_") {
		name = "web_" + name
	}
	schema, err := valueobject.NewToolSchema(name, def.Description, def.InputSchema, true, enum.ToolPermissionAgent)
	if err != nil {
		return nil, err
	}
	off, err := valueobject.NewToolSchema(name, def.Description, def.InputSchema, false, enum.ToolPermissionAgent)
	if err != nil {
		return nil, err
	}
	return &Tool{name: def.Name, schema: schema, off: off, outputs: outputs}, nil
}

// Schema is disabled while the owner has the web tools turned off, so
// the model is not offered them. Settings that cannot be read keep the
// core tools offered on their base schema — Execute reports the problem —
// while the opt-in Serper tools stay hidden until settings confirm them.
// A live tool's schema is the one its current sources advertise.
func (t *Tool) Schema() valueobject.ToolSchema {
	if t.fixed != nil {
		if t.settings != nil {
			if st, err := t.settings.WebSearchSettings(context.Background()); err == nil && !st.Enabled {
				return t.off
			}
		}
		return t.schema
	}
	st, err := t.current(context.Background())
	if err == nil && !st.Enabled {
		return t.off
	}
	if err != nil {
		if t.name == searchwire.ToolSearchProducts || t.name == searchwire.ToolSearchPlaces {
			return t.off
		}
		return t.schema
	}
	compiled := t.configured(st)
	if compiled.err != nil {
		return t.off
	}
	return compiled.schema
}

// compiledTool is one searchwire tool bound to the settings it was built
// for: the runner plus the schema those settings advertise. A nil run
// means the current sources do not offer the tool.
type compiledTool struct {
	run    func(context.Context, json.RawMessage) (json.RawMessage, error)
	schema valueobject.ToolSchema
	err    error
}

// configured returns the tool compiled for st: the definition st's
// sources offer, cached under the mutex so catalog reads and calls share
// one searcher per settings shape.
func (t *Tool) configured(st service.WebSearchSettings) *compiledTool {
	// Backend and provider do not shape the searcher; leave them out of
	// the comparison so switching backends keeps the connections.
	key := st
	key.Enabled, key.Backend, key.Provider, key.ProviderProblem = false, "", service.WebProvider{}, ""
	t.searcherMu.Lock()
	defer t.searcherMu.Unlock()
	if t.compiled != nil && t.searcherFor == key {
		return t.compiled
	}
	cfg := searcherConfig(st)
	cfg.HTTPClient = t.client(st.Timeout)
	next := &compiledTool{schema: t.off}
	for _, def := range searchwire.New(cfg).Tools() {
		if def.Name != t.name {
			continue
		}
		next.run = def.Run
		description := def.Description
		if t.name == searchwire.ToolSearch {
			description += " Named sources apply only when this call runs on the built-in metasearch. Provider-native and agent search do not honor this filter."
		}
		if schema, err := valueobject.NewToolSchema(t.schema.Name(), description, def.InputSchema, true, enum.ToolPermissionAgent); err != nil {
			next.err = err
		} else {
			next.schema = schema
		}
		break
	}
	t.searcherFor, t.compiled = key, next
	return next
}

// defaults are the settings without a settings source: every keyless
// source on, the library's numbers.
var defaults = service.WebSearchSettings{
	Enabled: true, Backend: service.WebBackendAuto,
	Brave: service.WebSearchSource{Enabled: true}, GitHub: service.WebSearchGitHub{Enabled: true, SearchIssues: true},
}

func (t *Tool) current(ctx context.Context) (service.WebSearchSettings, error) {
	if t.settings == nil {
		return defaults, nil
	}
	return t.settings.WebSearchSettings(ctx)
}

// run executes the searchwire side: the fixed definition, the confined
// contact's own searcher, or the one compiled for st.
func (t *Tool) run(ctx context.Context, st service.WebSearchSettings, args json.RawMessage) (json.RawMessage, error) {
	if t.fixed != nil {
		return t.fixed(ctx, args)
	}
	if service.ConfinedWorkspace(ctx) {
		// A scoped contact's web calls reach only public addresses through
		// the dedicated transport — never the owner's proxy or a searcher
		// another scope cached — and GitHub issue search (an ambient
		// token) stays off.
		cfg := searcherConfig(st)
		timeout := st.Timeout
		if timeout <= 0 {
			timeout = LibraryDefaults.Timeout
		}
		cfg.HTTPClient = &http.Client{Transport: t.recorded(contactWebTransport), Timeout: timeout}
		cfg.GitHub = searchwire.GitHubConfig{Enabled: new(bool)}
		for _, def := range searchwire.New(cfg).Tools() {
			if def.Name == t.name {
				return def.Run(ctx, args)
			}
		}
		return nil, apperror.New(409, "web search tool is unavailable with the current sources — Settings → Web search", nil)
	}
	compiled := t.configured(st)
	if compiled.err != nil {
		return nil, compiled.err
	}
	if compiled.run == nil {
		return nil, apperror.New(409, "web search tool is unavailable with the current sources — Settings → Web search", nil)
	}
	return compiled.run(ctx, args)
}

// searcherConfig maps the settings onto the library's config. The fetch
// text budget defaults under the domain's 32000-byte tool output budget.
func searcherConfig(st service.WebSearchSettings) searchwire.Config {
	maxText := st.MaxResponseBytes
	if maxText <= 0 {
		maxText = fetchTextBudget
	}
	return searchwire.Config{
		UserAgent:           st.UserAgent,
		Limit:               st.Limit,
		Timeout:             st.Timeout,
		MaxResponseBytes:    maxText,
		MaxRawResponseBytes: st.MaxRawBytes,
		Brave:               searchwire.BraveConfig{Enabled: &st.Brave.Enabled, APIKey: st.Brave.Key},
		Serper:              searchwire.SerperConfig{Enabled: &st.Serper.Enabled, APIKey: st.Serper.Key},
		Tavily:              searchwire.TavilyConfig{Enabled: &st.Tavily.Enabled, APIKey: st.Tavily.Key},
		Pixabay:             searchwire.PixabayConfig{Enabled: &st.Pixabay.Enabled, APIKey: st.Pixabay.Key},
		Pexels:              searchwire.PexelsConfig{Enabled: &st.Pexels.Enabled, APIKey: st.Pexels.Key},
		YouTube:             searchwire.YouTubeConfig{Enabled: &st.YouTube.Enabled, APIKey: st.YouTube.Key},
		Google: searchwire.GoogleConfig{Enabled: &st.Google.Enabled, APIKey: st.Google.Key,
			Services: []searchwire.GoogleService{searchwire.GoogleDeveloperKnowledge, searchwire.GoogleBooks, searchwire.GoogleFactCheck}},
		GitHub: searchwire.GitHubConfig{Enabled: &st.GitHub.Enabled, Token: st.GitHub.Token, SearchIssues: &st.GitHub.SearchIssues},
	}
}

func (t *Tool) Execute(ctx context.Context, call entity.ToolCall, _ service.ToolEmitter) (service.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return service.ToolResult{}, err
	}
	st, err := t.current(ctx)
	if err != nil {
		return service.ToolResult{}, err
	}
	if !st.Enabled {
		return service.ToolResult{}, apperror.New(409, "web tools are turned off — Settings → Web search", nil)
	}
	args := json.RawMessage(call.Input())
	// The backend policy decides which provider, if any, may serve the
	// call natively; the provider's own kind decides whether it can. A
	// confined contact never reaches a provider-native path — its endpoint
	// could be the installation's own loopback service.
	confined := service.ConfinedWorkspace(ctx)
	// Only search and fetch have a provider-native path — no admission,
	// no provider attempt, no fallback note for the metasearch-only tools.
	providerCapable := t.name == searchwire.ToolSearch || t.name == searchwire.ToolFetch
	var (
		p  service.WebProvider
		ok bool
	)
	if providerCapable {
		switch st.Backend {
		case service.WebBackendSearchwire:
		case service.WebBackendProvider:
			p, ok = st.Provider, st.Provider.Endpoint != ""
		case service.WebBackendACP:
			// acp searches through the configured agent alone; it never borrows
			// the thread's provider, and fetch stays on the metasearch.
		default:
			p, ok = service.WebProviderFrom(ctx)
		}
	}
	var fallbackNote string
	if st.Backend == service.WebBackendACP && t.name == searchwire.ToolSearch && t.agents != nil && t.fixed == nil {
		if confined {
			// The ACP backend launches another agent that would run
			// outside this contact's policy; there is no safe fallback.
			return service.ToolResult{}, apperror.New(403, "this contact cannot run the ACP web search backend", nil)
		}
		var input struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &input); err != nil {
			return service.ToolResult{}, err
		}
		answer, agentErr := t.agents.AgentWebSearch(ctx, input.Query, input.Limit)
		if err := ctx.Err(); err != nil {
			return service.ToolResult{}, err
		}
		var citations []acpCitation
		if agentErr == nil {
			citations = acpCitations(answer.Text, input.Limit)
			if len(citations) == 0 {
				agentErr = errors.New("the agent cited no web page")
			}
		}
		if agentErr == nil {
			return t.result(ctx, call, acpSearchDoc(input.Query, answer, citations), "acp", "")
		}
		fallbackNote = "acp failed: " + boundedErrorText(agentErr)
	}
	providerRefused := false
	if !confined && ok && p.Endpoint != "" && t.admit != nil {
		if aerr := t.admit(ctx, p); aerr != nil {
			// A refused provider stays out; the metasearch fallback below
			// still answers — it is the owner's chosen search service,
			// not a model call.
			providerRefused = true
			fallbackNote = "provider native search refused: " + boundedErrorText(aerr)
		}
	}
	if !confined && ok && p.Endpoint != "" && !providerRefused {
		var (
			out     json.RawMessage
			err     error
			backend string
		)
		switch {
		case omniRouteAggregators[p.Aggregator]:
			client := t.omniRouteClient()
			switch t.name {
			case searchwire.ToolSearch:
				// The router picks the service, whatever model the thread runs on.
				out, err = t.native(ctx, p, string(p.Aggregator)+"/search", func(ctx context.Context) (json.RawMessage, error) { return client.search(ctx, p, args) })
			case searchwire.ToolFetch:
				out, err = client.fetch(ctx, p, args)
			}
			backend = omniRouteBackend
		case enum.OpenCode.MatchesEndpoint(p.Endpoint) && t.name == searchwire.ToolSearch && p.Model != "":
			probeKey := p.Endpoint + "\x00" + p.Model
			if !t.probeFailed(probeKey) {
				out, err = t.native(ctx, p, p.Model, func(ctx context.Context) (json.RawMessage, error) { return t.openCodeClient().search(ctx, p, args) })
				backend = openCodeBackend
				if errors.Is(err, errNoWebSearchCall) {
					t.markProbeFailed(probeKey)
				}
			} else {
				// Skipped, not attempted — say so instead of leaving the
				// model guessing why the provider backend stayed silent.
				fallbackNote = "provider native search skipped — this model does not execute web_search (learned from a previous call)"
			}
		case enum.ChatGPT.MatchesEndpoint(p.Endpoint) && t.name == searchwire.ToolSearch && p.Model != "":
			out, err = t.native(ctx, p, p.Model, func(ctx context.Context) (json.RawMessage, error) { return t.chatGPTSearch(ctx, p, args, st) })
			backend = chatGPTBackend
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return service.ToolResult{}, cerr
				}
			}
		}
		if err == nil && out != nil {
			return t.result(ctx, call, out, backend, "")
		}
		if backend != "" && fallbackNote == "" {
			if backend == chatGPTBackend {
				fallbackNote = "chatgpt search failed: " + sanitizeFallbackNote(err, p)
			} else {
				fallbackNote = sanitizeFallbackNote(err, p)
			}
		}
	}
	if providerCapable && fallbackNote == "" && st.Backend == service.WebBackendProvider && st.ProviderProblem != "" {
		// The provider backend's provider could not serve at all — it did
		// not load or its credential cannot be used — so the metasearch
		// answers and says why the provider path stayed silent.
		fallbackNote = "provider unavailable: " + boundedErrorText(errors.New(st.ProviderProblem))
	}
	out, err := t.run(ctx, st, args)
	if err != nil {
		if msg := scrubKeys(err.Error(), st); msg != err.Error() {
			return service.ToolResult{}, errors.New(msg)
		}
		return service.ToolResult{}, err
	}
	return t.result(ctx, call, json.RawMessage(scrubKeys(string(out), st)), searchwireBackend, fallbackNote)
}

// scrubKeys masks the sources' keys: a source's error can echo its
// request, and both the error and the document reach the model.
func scrubKeys(s string, st service.WebSearchSettings) string {
	for _, k := range []string{st.Brave.Key, st.Serper.Key, st.Tavily.Key, st.Pixabay.Key, st.Pexels.Key, st.YouTube.Key, st.Google.Key, st.GitHub.Token} {
		if len(k) >= 4 {
			s = strings.ReplaceAll(s, k, "[api key]")
		}
	}
	return s
}

// result annotates the emitted document with the backend that served it,
// moves a searchwire tempFile artifact into the conversation's tool-output
// store (the library's temp-dir path is unreachable for the turn's file
// tools — the spill path is reachable via exec like every other tool's),
// and spills oversized documents the way exec does so the middle-truncated
// text keeps a recovery pointer instead of silently eliding content.
func (t *Tool) result(ctx context.Context, call entity.ToolCall, out json.RawMessage, backend, fallbackNote string) (service.ToolResult, error) {
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		return service.ToolResult{Text: string(out)}, nil
	}
	doc["backend"] = backend
	if fallbackNote != "" {
		doc["backendFallback"] = fallbackNote
	}
	if src, _ := doc["tempFile"].(string); src != "" {
		if ref := t.respillArtifact(ctx, call, src); ref != "" {
			doc["tempFile"] = ref
		}
	}
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return service.ToolResult{Text: string(out)}, nil
	}
	if len(buf) > call.OutputBudget() {
		if ref := t.spillBytes(ctx, call, buf); ref != "" {
			return service.ToolResult{Text: call.OutputWithMiddleTruncateWindow(string(buf), string(buf), len(buf), entity.SpillRef(ref, 0)), Spilled: true}, nil
		}
	}
	return service.ToolResult{Text: string(buf)}, nil
}

// reserve allocates a conversation-owned spill path; nil when no usable
// conversation or output store is bound (tests, detached contexts).
func (t *Tool) reserve(ctx context.Context, call entity.ToolCall) drepo.ToolOutputSpill {
	if t.outputs == nil {
		return nil
	}
	convID := service.ConversationID(ctx)
	if err := valueobject.ValidID(convID); err != nil {
		return nil
	}
	spill, err := t.outputs.Reserve(ctx, convID, call.ID())
	if err != nil {
		return nil
	}
	return spill
}

// spillBytes writes buf to a reserved conversation spill file and returns
// its reference — "" on any failure, and the caller keeps the inline doc.
func (t *Tool) spillBytes(ctx context.Context, call entity.ToolCall, buf []byte) string {
	spill := t.reserve(ctx, call)
	if spill == nil {
		return ""
	}
	f, err := spill.Open()
	if err != nil {
		return ""
	}
	_, werr := f.Write(buf)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return ""
	}
	return spill.Reference()
}

// respillArtifact copies a searchwire temp artifact into the conversation's
// tool-output store, returning the reachable reference. The original file
// is removed on success so spent artifacts do not accumulate.
func (t *Tool) respillArtifact(ctx context.Context, call entity.ToolCall, srcPath string) string {
	if livedb.Holds(srcPath) {
		return ""
	}
	spill := t.reserve(ctx, call)
	if spill == nil {
		return ""
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return ""
	}
	defer src.Close()
	f, err := spill.Open()
	if err != nil {
		return ""
	}
	_, werr := io.Copy(f, io.LimitReader(src, maxArtifactBytes))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return ""
	}
	_ = os.Remove(srcPath)
	return spill.Reference()
}

func boundedErrorText(err error) string {
	s := strings.TrimSpace(err.Error())
	if len(s) > backendFallbackMaxLen {
		return s[:backendFallbackMaxLen] + "…"
	}
	return s
}

// sanitizeFallbackNote strips provider internals from the note embedded in
// the tool document — the endpoint URL and model id are wiring details the
// model never needs, and leaving them in leaks them into context and UI.
func sanitizeFallbackNote(err error, p service.WebProvider) string {
	s := ""
	if err != nil {
		s = boundedErrorText(err)
	}
	// The key first: a provider error body can echo the request's
	// Authorization header, and the note lands in tool output.
	if p.APIKey != "" {
		s = strings.ReplaceAll(s, p.APIKey, "<api key>")
	}
	if p.AccountID != "" {
		s = strings.ReplaceAll(s, p.AccountID, "<account>")
	}
	if p.Endpoint != "" {
		s = strings.ReplaceAll(s, p.Endpoint, "<provider endpoint>")
	}
	if p.Model != "" {
		s = strings.ReplaceAll(s, p.Model, "<model>")
	}
	return s
}

// probeFailed reports whether this endpoint|model already proved it cannot
// run the web_search server tool.
func (t *Tool) probeFailed(key string) bool {
	t.unsupportedMu.Lock()
	defer t.unsupportedMu.Unlock()
	return t.unsupportedProbe[key]
}

func (t *Tool) markProbeFailed(key string) {
	t.unsupportedMu.Lock()
	defer t.unsupportedMu.Unlock()
	if t.unsupportedProbe == nil {
		t.unsupportedProbe = map[string]bool{}
	}
	t.unsupportedProbe[key] = true
}

// Defaults are the values the tools run on when a setting is 0 or empty:
// the search library's own, and this adapter's fetch text budget.
type Defaults struct {
	Limit            int
	Timeout          time.Duration
	MaxResponseBytes int64
	MaxRawBytes      int64
	UserAgent        string
}

// LibraryDefaults mirrors searchwire's unexported defaults (searchwire.go)
// for display; the tools themselves pass zeros through to the library.
var LibraryDefaults = Defaults{
	Limit:            10,
	Timeout:          10 * time.Second,
	MaxResponseBytes: fetchTextBudget,
	MaxRawBytes:      10 << 20,
	UserAgent:        "searchwire/0 (+https://github.com/jahrulnr/searchwire)",
}

// NativeSearch reports whether a provider's own endpoint can serve web
// search: a declared OmniRoute or 9router as is, OpenCode and a signed-in
// ChatGPT plan (both by their hosts) through a model, which needsModel
// says.
func NativeSearch(prov *aggregate.Provider) (native, needsModel bool) {
	openCode := enum.OpenCode.MatchesEndpoint(prov.Endpoint())
	chatGPT := enum.ChatGPT.MatchesEndpoint(prov.Endpoint())
	return omniRouteAggregators[prov.Aggregator()] || openCode || chatGPT, openCode || chatGPT
}

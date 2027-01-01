package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ToolEmitter streams incremental output while a call runs — chunks are a
// live preview for the frontend, not the call's successful result; when a
// run dies or is canceled mid-tool, the durable prefix may become failure
// evidence. It is synchronous: slow consumers apply backpressure on the
// tool. nil means the caller isn't streaming; the tool may ignore it.
type ToolEmitter func(chunk string)

// ToolResult is the canonical output of one call: Text is raw evidence
// the caller records via ToolCall.SetOutput; provider adapters obtain the
// bounded untrusted-tool envelope from the entity getter.
// Attachments are stored media references (file://, https://, data:) the
// wire resolves at send time — the same rules as Message attachments.
// Attachments never consume the text output budget; whether they reach
// the model is decided per-request by the bound model's input modalities.
type ToolResult struct {
	Text        string
	Attachments []valueobject.Attachment
	// Spilled reports that the tool already spilled its complete output
	// itself; the turn boundary must not spill it again.
	Spilled bool
}

// Tool is one callable capability: its constructor builds and validates
// the ToolSchema it advertises, and Execute runs a model-originated call
// returning the canonical result — the caller stores Text raw via
// ToolCall.SetOutput, while emit delivers
// progressive previews. Execute failures are recorded AS the tool output
// so the model can see and react to them; only context cancellation
// aborts the surrounding turn. Tool selection (call name → tool) is
// application wiring; adapters never call this port.
type Tool interface {
	Schema() valueobject.ToolSchema
	Execute(ctx context.Context, call entity.ToolCall, emit ToolEmitter) (ToolResult, error)
}

// ToolCallDeadline is the one ceiling every blocking tool call runs under,
// enforced at the Execute seams — not per tool, because MCP adapters carry
// no timeout of their own. Two reasons, both measured against the provider
// request gap: Anthropic's 5-minute prompt-cache TTL refreshes per request
// start, so a call longer than the TTL minus its generation turns the next
// request into a full-price cache miss; and a room parked on one call
// cannot take a steer for minutes. 240s leaves ~60s of margin under the
// TTL. When it fires, the call is recorded as a timed-out tool result and
// the turn continues — only the parent ctx dying cancels the turn. Work
// that cannot fit the ceiling runs as a session plus wake instead.
const ToolCallDeadline = 240 * time.Second

// ToolExec is the one-shot command tool.
const ToolExec = "exec"

// The fusion tools a lead calls, and the harness-owned ask tool, by the
// names every runtime offers them under.
const (
	ToolSidekick       = "sidekick"
	ToolSidekickWait   = "sidekick_wait"
	ToolSidekickStop   = "sidekick_stop"
	ToolSidekickAnswer = "sidekick_answer"
	// ToolCritic hands the fusion's critic room a review; ToolCriticWait
	// waits for it again. Offered only to a lead whose fusion has a critic.
	ToolCritic       = "critic"
	ToolCriticWait   = "critic_wait"
	ToolCriticAnswer = "critic_answer"
	// ToolAskOwner is a provider room's question to the owner. No executor
	// is registered for it: the application intercepts the call and parks
	// it on the elicitation broker, so the name only marks the contract.
	ToolAskOwner = "ask_owner"
	// ToolMCPSearch and ToolMCPCall are a provider room's window onto the
	// deferred external-MCP catalog: search discovers refs and schemas,
	// call executes one by ref. No executor is registered for either —
	// the turn intercepts both, so the names only mark the contract.
	ToolMCPSearch = "mcp_search"
	ToolMCPCall   = "mcp_call"
)

// BoardToolPrefix is the wire prefix the runtime gives the board server's
// tools — board_list and the rest of the catalog — so a room's call
// surface scopes them to project rooms by prefix instead of naming each
// tool.
const BoardToolPrefix = "board_"

// Unbounded reports whether a call is exempt from ToolCallDeadline. Three
// calls qualify, for different reasons. A fusion lead's handoff to a side
// and its wait for that side's report park the lead so it spends nothing
// while delegated work runs, and they end when the work ends, when the side
// needs the owner, or when new input reaches the lead — never on a clock. And
// ask_owner is not an ordinary tool at all: the application intercepts it
// and parks the question on the elicitation broker under the explicit
// 15-minute owner-answer deadline, so the 240s ceiling must not kill it —
// the exemption here is the defensive contract for the Execute seam, which
// the intercept means never runs. The ceiling's two reasons still hold for
// a side's wait and are accepted: the lead's next request may miss the
// prompt cache (one cache write instead of a poll every few minutes, each
// of which re-reads the context and spends output), and a steer releases
// the wait instead of waiting behind it. Every seam that applies the
// ceiling asks here.
func Unbounded(name string) bool {
	if role, ok := SideOfTool(name); ok {
		tools := SideToolsOf(role)
		return name == tools.Handoff || name == tools.Wait
	}
	return name == ToolAskOwner
}

// StoppableByOwner reports whether the owner may stop a running call of this
// tool by itself, with the turn going on. Only a command qualifies: it is a
// process of its own, its result keeps the output it already printed, and it
// says who stopped it. Every other call ends with the turn's own Stop.
func StoppableByOwner(name string) bool { return name == ToolExec }

// ToolTimeout is what a tool returns when its own wait on something it
// drives ran out before the call's deadline. What names that thing for the
// reader, e.g. "the browser".
type ToolTimeout struct {
	What string
	Wait time.Duration
	Err  error
}

func (e *ToolTimeout) Error() string {
	return fmt.Sprintf("timed out after %s waiting for %s", e.Wait, e.What)
}
func (e *ToolTimeout) Unwrap() error { return e.Err }

// ToolCallTimeoutText is the tool-result text recorded when the deadline
// fires — one wording at every seam so a slow tool reads as its own
// outcome, never confused with a turn interrupted by cancellation.
const ToolCallTimeoutText = "timed out: the tool call reached the 4-minute ceiling"

// workspaceCtxKey scopes a turn's working directory to directory-aware
// tools (file sandbox, shell cwd) without widening the Execute signature.
type workspaceCtxKey struct{}
type conversationCtxKey struct{}

// WithConversationID identifies the owner of tool-produced files for this turn.
func WithConversationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, conversationCtxKey{}, id)
}

// ConversationID returns the owner of tool-produced files, if bound.
func ConversationID(ctx context.Context) string {
	id, _ := ctx.Value(conversationCtxKey{}).(string)
	return id
}

// WithWorkspaceDir returns a ctx carrying the absolute directory the
// turn's tools must work in. Empty dir leaves the ctx unchanged.
func WithWorkspaceDir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workspaceCtxKey{}, dir)
}

// WorkspaceDir returns the turn-scoped working directory, "" when unset —
// tools fall back to their own configured root.
func WorkspaceDir(ctx context.Context) string {
	dir, _ := ctx.Value(workspaceCtxKey{}).(string)
	return dir
}

type machineCtxKey struct{}

// WithMachine marks a turn whose folder and commands are on another
// machine, under the name the owner gave it.
func WithMachine(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, machineCtxKey{}, name)
}

// Machine names the other machine this turn works on, "" for this one.
func Machine(ctx context.Context) string {
	name, _ := ctx.Value(machineCtxKey{}).(string)
	return name
}

type extraFoldersCtxKey struct{}

// WithExtraFolders returns a ctx carrying further absolute directories the
// turn's file tools may reach beside the workspace dir: a project's other
// folders.
func WithExtraFolders(ctx context.Context, folders []string) context.Context {
	if len(folders) == 0 {
		return ctx
	}
	return context.WithValue(ctx, extraFoldersCtxKey{}, folders)
}

// ExtraFolders returns the turn's further folders, nil when none.
func ExtraFolders(ctx context.Context) []string {
	f, _ := ctx.Value(extraFoldersCtxKey{}).([]string)
	return f
}

type webProviderCtxKey struct{}

// WebProvider carries the bound provider's provider identity for the turn, so
// provider-capable tools (web search/fetch) can prefer the provider's own
// endpoint over the generic backend. Aggregator is the self-hosted software
// the provider declares; a hosted provider is known by its Endpoint's host.
// Endpoint/APIKey are the provider's resolved credentials so a tool never
// needs a second credential source for the same provider.
// Model is the bound model's wire id — required by provider-native paths
// whose search executes through the provider's own model surface (e.g. the
// OpenCode Responses web_search server tool).
type WebProvider struct {
	// ID and Service name the provider in the telemetry ledger.
	ID         string
	Service    enum.ProviderService
	Aggregator enum.Aggregator
	Endpoint   string
	APIKey     string
	// AccountID is the vendor account a sign-in belongs to (""); provider
	// surfaces that route by account, like the ChatGPT plan's, send it.
	AccountID string
	Model     string
}

// WebProviderOf is a provider's web identity with model as the wire model
// and key the resolved credential the caller obtained for the call.
func WebProviderOf(prov *aggregate.Provider, model, key, accountID string) WebProvider {
	return WebProvider{ID: prov.ID(), Service: prov.ServiceKind(), Aggregator: prov.Aggregator(), Endpoint: prov.Endpoint(), APIKey: key, AccountID: accountID, Model: model}
}

// WithWebProvider binds the turn's provider identity for web tools.
func WithWebProvider(ctx context.Context, p WebProvider) context.Context {
	if p.Endpoint == "" {
		return ctx
	}
	return context.WithValue(ctx, webProviderCtxKey{}, p)
}

// ProviderFrom returns the bound provider identity, if any.
func WebProviderFrom(ctx context.Context) (WebProvider, bool) {
	p, ok := ctx.Value(webProviderCtxKey{}).(WebProvider)
	return p, ok
}

type modelIDCtxKey struct{}

// WithModelID binds the id of the model a turn calls, for what depends on
// which model reads it. An empty id binds nothing.
func WithModelID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, modelIDCtxKey{}, id)
}

// ModelID returns the turn's bound model id, "" when none is bound.
func ModelID(ctx context.Context) string {
	id, _ := ctx.Value(modelIDCtxKey{}).(string)
	return id
}

type modelInputsCtxKey struct{}

// WithModelInputs binds the turn's model — its declared input modalities
// plus what this room proved the provider refuses — for the tools that
// must choose a path by them: a file tool attaches what the model can read
// and reads it for the model when it cannot.
func WithModelInputs(ctx context.Context, model entity.Model) context.Context {
	return context.WithValue(ctx, modelInputsCtxKey{}, model)
}

// modelInputs returns the turn's model and whether one was bound.
func modelInputs(ctx context.Context) (entity.Model, bool) {
	m, ok := ctx.Value(modelInputsCtxKey{}).(entity.Model)
	return m, ok
}

// ModelAccepts reports whether the turn's model accepts mod, and whether the
// answer is known: a modality the provider proved it refuses is a definite
// no, a declared list answers by membership, and an undeclared list is
// "unknown" — the caller behaves as it did before the capability existed,
// and the encoder degrades the attachment afterwards.
func ModelAccepts(ctx context.Context, mod enum.Modality) (accepted, known bool) {
	m, ok := modelInputs(ctx)
	if !ok {
		return true, false
	}
	if m.RefusesInput(mod) {
		return false, true
	}
	if len(m.InputModalities()) == 0 {
		return true, false
	}
	return slices.Contains(m.InputModalities(), mod), true
}

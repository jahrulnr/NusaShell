// Package http is the WebUI's HTTP delivery composition root — a
// loopback-only Gin router that mounts the per-boundary packages under
// this tree (conversation, provider, setting, tool, system, webui)
// behind the shared Host/Origin security envelope. The HTTP contract
// and the WebSocket turn channel are live; the embedded WebUI assets
// mount here too so browser, API, and socket share one origin.
//
// The transport serializes projections, never domain entities: key
// material, raw key refs, provider replay artifacts, attachment sha256
// pins, and error causes stay server-side. Normalized message parts,
// tool I/O, and attachment uri/name are owner-visible content.
package http

import (
	"context"
	"io/fs"
	"net/http"
	"strings"

	"github.com/jahrulnr/nusashell/application/filemanager"

	httpbackup "github.com/jahrulnr/nusashell/infrastructure/delivery/http/backup"
	httpboard "github.com/jahrulnr/nusashell/infrastructure/delivery/http/board"
	httpboss "github.com/jahrulnr/nusashell/infrastructure/delivery/http/boss"
	httpcombo "github.com/jahrulnr/nusashell/infrastructure/delivery/http/combo"
	httpcontact "github.com/jahrulnr/nusashell/infrastructure/delivery/http/contact"
	httpdesktop "github.com/jahrulnr/nusashell/infrastructure/delivery/http/desktop"
	httpdocker "github.com/jahrulnr/nusashell/infrastructure/delivery/http/docker"
	httpfusion "github.com/jahrulnr/nusashell/infrastructure/delivery/http/fusion"
	httppersona "github.com/jahrulnr/nusashell/infrastructure/delivery/http/persona"
	httpprofile "github.com/jahrulnr/nusashell/infrastructure/delivery/http/profile"
	httprestore "github.com/jahrulnr/nusashell/infrastructure/delivery/http/restore"
	httpsshtarget "github.com/jahrulnr/nusashell/infrastructure/delivery/http/sshtarget"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/agent"
	authboundary "github.com/jahrulnr/nusashell/infrastructure/delivery/http/auth"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/automation"
	httpbrowser "github.com/jahrulnr/nusashell/infrastructure/delivery/http/browser"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/channel"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/computer"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/control"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/enhance"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/feedback"
	fsboundary "github.com/jahrulnr/nusashell/infrastructure/delivery/http/fs"
	httpgit "github.com/jahrulnr/nusashell/infrastructure/delivery/http/git"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/hook"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	httpleaderboard "github.com/jahrulnr/nusashell/infrastructure/delivery/http/leaderboard"
	httplifecyclehooks "github.com/jahrulnr/nusashell/infrastructure/delivery/http/lifecyclehooks"
	httpllama "github.com/jahrulnr/nusashell/infrastructure/delivery/http/llama"
	httpmcp "github.com/jahrulnr/nusashell/infrastructure/delivery/http/mcp"
	httpmcpserver "github.com/jahrulnr/nusashell/infrastructure/delivery/http/mcpserver"
	httpmedia "github.com/jahrulnr/nusashell/infrastructure/delivery/http/media"
	httpmemory "github.com/jahrulnr/nusashell/infrastructure/delivery/http/memory"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/notify"
	httpplanusage "github.com/jahrulnr/nusashell/infrastructure/delivery/http/planusage"
	httpplugin "github.com/jahrulnr/nusashell/infrastructure/delivery/http/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/project"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/provider"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/setting"
	httpskill "github.com/jahrulnr/nusashell/infrastructure/delivery/http/skill"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/system"
	httptelemetry "github.com/jahrulnr/nusashell/infrastructure/delivery/http/telemetry"
	httpterminal "github.com/jahrulnr/nusashell/infrastructure/delivery/http/terminal"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/tool"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/update"
	httpwebsearch "github.com/jahrulnr/nusashell/infrastructure/delivery/http/websearch"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/webui"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Deps wires the boundary use cases plus the accepted request authorities
// (host:port) the security model validates against. Reader and writer
// fields are optional: a nil surface leaves its routes unregistered.
type Deps struct {
	Conversations      conversation.Reader
	ConversationWrites conversation.Writer
	// Imports previews and confirms conversation imports; nil leaves the
	// routes unregistered.
	Imports        conversation.ImportSurface
	Providers      provider.Reader
	ProviderWrites provider.Writer
	// ProviderSignIn is the device-code sign-in session surface; nil
	// leaves the routes unregistered.
	ProviderSignIn provider.SignIn
	// MediaOptions reports media models' generation options for the
	// provider editor; nil leaves the route unregistered.
	MediaOptions   provider.MediaOptions
	Settings       setting.Reader
	SettingsWriter setting.Writer
	Tools          tool.Catalog
	// Agents manages external agents; Approvals answers their permission
	// requests. Nil leaves the routes unregistered.
	Agents agent.Service
	// PlanUsage serves agents' cached subscription usage; nil leaves the
	// routes unregistered.
	PlanUsage httpplanusage.Service
	// Projects manages projects; nil leaves the routes unregistered.
	Projects project.Service
	// Board serves project tickets; it also needs the project repository for
	// existence checks. Nil leaves the routes unregistered.
	Board httpboard.Deps
	// Memories lets the owner review and edit memory; nil leaves the
	// routes unregistered.
	Memories httpmemory.Service
	// Skills serves the Skills page: the joined catalog and the owner's
	// level moves. Nil fields leave the routes unregistered.
	Skills httpskill.Deps
	// WebSearch edits the web tools' settings; nil leaves the routes
	// unregistered.
	WebSearch httpwebsearch.Service
	// Media transcribes the composer's voice input; nil leaves the route
	// unregistered.
	Media httpmedia.Service
	// Offline serves the offline speech install/status surface; nil
	// leaves the routes unregistered.
	Offline httpmedia.OfflineService
	// Computer serves the computer-use install/status surface; nil
	// leaves the routes unregistered.
	Computer computer.Service
	// Llama serves the local models: llama.cpp, its model files, and the
	// Hugging Face catalog; nil leaves the routes off.
	Llama httpllama.Service
	// Channels serves chat channels; nil leaves the routes unregistered.
	Channels channel.Service
	// Automations manages scheduled prompts; nil leaves the routes
	// unregistered.
	Automations automation.Service
	// Hooks takes webhook deliveries; nil leaves the route unregistered.
	Hooks hook.Service
	// Notifications reports and tests desktop notifications; nil leaves
	// the routes unregistered.
	Notifications notify.Service
	// Boss is NusaBoss's state and event intake; nil registers nothing.
	Boss httpboss.Service
	// Profile is the owner's user.md and soul.md; nil registers nothing.
	Profile httpprofile.Service
	// SSHTargets manages the machines threads run on over SSH; nil registers
	// nothing.
	SSHTargets httpsshtarget.Service
	// Docker manages the containers threads work in; nil registers nothing.
	Docker httpdocker.Service
	// Personas manages personas; nil registers nothing.
	Personas httppersona.Service
	// Contacts manages who may talk to the assistant on a chat channel;
	// nil registers nothing.
	Contacts httpcontact.Service
	// Guard reads the guard's audit log; nil leaves the route unregistered.
	Guard httpcontact.GuardService
	// Telemetry serves the model-call ledger's usage and listing;
	// nil registers nothing.
	Telemetry httptelemetry.Service
	// Leaderboard serves the benchmark leaderboard snapshot and its
	// refresh trigger; nil registers nothing.
	Leaderboard httpleaderboard.Service
	// Fusions manages lead–sidekick pairs; nil registers nothing.
	Fusions httpfusion.Service
	// Combos manages model combos; nil registers nothing.
	Combos httpcombo.Service
	// Browser shows threads' browser sessions; nil leaves the routes
	// unregistered. BrowserWS upgrades the live view.
	Browser   httpbrowser.Service
	BrowserWS gin.HandlerFunc
	// Desktop serves the desktop shell's browser-bridge registration.
	// It mounts unconditionally — the credential compare is the gate.
	Desktop httpdesktop.Deps
	// TerminalWS upgrades the owner's terminal and SignInWS an agent's
	// interactive sign-in; nil leaves each unregistered. Terminals is
	// the session list and kill the pane's tab strip reads.
	TerminalWS gin.HandlerFunc
	SignInWS   gin.HandlerFunc
	Terminals  httpterminal.Service
	// MCP serves the built-in tool servers to agents' relays.
	MCP httpmcp.Deps
	// Control serves the cross-thread activity log and clears it after a
	// delete-all purge; nil leaves the route unregistered and the log kept.
	Control control.Service
	// MCPServers manages the owner's MCP servers; nil leaves the routes
	// unregistered.
	MCPServers httpmcpserver.Service
	// Plugins manages plugins and marketplaces; nil leaves the routes unregistered.
	Plugins httpplugin.Service
	// LifecycleHooks serves Settings → Hooks (ADR-0023). /api/hooks is the
	// automations' webhook and stays d.Hooks; nil leaves the routes
	// unregistered.
	LifecycleHooks httplifecyclehooks.Service
	// Auth admits requests when the server requires a login and serves
	// the login routes. Nil admits every request.
	Auth      authboundary.Service
	Approvals conversation.Approver
	// Elicitations answers agents' requests for input.
	Elicitations conversation.Elicitor
	// Workspace serves reference search and a room's folders.
	Workspace conversation.WorkspaceSurface
	// Uploads keeps files attached before sending.
	Uploads conversation.Uploader
	// Views keeps each thread's draft and side pane.
	Views conversation.Viewer
	// ExecSessions lists and stops a room's live agent background
	// sessions; nil leaves its routes unregistered.
	ExecSessions conversation.ExecSessionSurface
	// SideStops cancels a lead room's attached side turn for the owner;
	// nil leaves its route unregistered.
	SideStops conversation.SideStopper
	// Feedback rates assistant replies; nil leaves the routes unregistered.
	Feedback feedback.Service
	// AgentSurface serves rooms' agent options and approval rules.
	AgentSurface conversation.AgentSurface
	// Commands serves the slash-command catalog and runs one native command.
	Commands conversation.CommandSurface
	// Hello asks one connected model or agent for its first words; nil
	// leaves the route unregistered.
	Hello conversation.HelloSurface
	// Updates answers GET /api/update and POST /api/update/check; nil
	// leaves both routes unregistered.
	Updates update.Checker
	// DesktopUpdates answers the /api/update/desktop routes; nil leaves them
	// unregistered.
	DesktopUpdates update.Checker
	// Backup serves the storage archive's preflight, job, download, and
	// discard; nil registers nothing.
	Backup httpbackup.Service
	// Restore serves the archive intake, unlock, preview, and discard;
	// nil registers nothing.
	Restore  httprestore.Service
	FileTree drepo.FileTree
	// FileManager serves the Files pane's actions — list, create,
	// rename, transfer, delete, upload, text; nil leaves them
	// unregistered while browse and consent still answer.
	FileManager *filemanager.App
	// ContainerFiles is the same for a container; nil serves none.
	ContainerFiles fsboundary.Inside
	// FileConsent serves GET/PUT /api/fs/meaning-consent; nil leaves them
	// unregistered.
	FileConsent fsboundary.ConsentService

	// Git is a thread's source control; nil registers nothing.
	Git httpgit.Deps
	// Enhance rewrites one of the owner's instruction texts with the
	// utility model; nil registers nothing.
	Enhance enhance.Service
	// Jobs is the server-lifecycle context for accepted background work
	// (delete, compact) — decoupled from any single request so a client
	// disconnect can't cancel accepted work; nil means Background.
	Jobs context.Context
	// LiveTurns is the hub's in-progress transport turn, projected onto
	// conversation detail. Nil omits the field.
	LiveTurns conversation.LiveTurn
	// Queue is the worker queue depth, projected onto conversation detail
	// and list rows — the state behind the `conversation.queued` nudge.
	// Nil omits the field.
	Queue conversation.QueueDepth
	// TurnActive reports whether work executes in a room now — a turn, a fold,
	// a fork. It is what a surface reads to say "working" when no turn is
	// watchable. Nil omits the field.
	TurnActive conversation.TurnLiveness
	// Continuing reports an outstanding automatic continuation for a room —
	// pending on a gate or cap, or its Resume running. Nil omits the field.
	Continuing conversation.Continuation
	// Inputs serves the durable acceptance queue — list, recall, resume —
	// and its state on room projections (ADR-0006). Nil omits both.
	Inputs conversation.InputSurface
	// Authorities are configured host:port pairs accepted in Host and
	// Origin headers. The listener address remains a separate loopback bind.
	Authorities []string
	// Shutdown begins the process's shutdown sequence when POST
	// /api/system/stop lands; nil leaves the route unregistered.
	Shutdown func()
	// WS upgrades GET /api/ws into the conversation hub socket.
	WS gin.HandlerFunc
	// WebAssets is the embedded WebUI filesystem served on this origin;
	// nil keeps the binary API-only.
	WebAssets fs.FS
}

// NewHandler builds the contract router. All responses beyond the
// envelope are JSON projections; errors render as RFC 9457 problem+json.
// Callers that care about gin's mode set it at their own entry point —
// a constructor must not mutate process-global state.
func NewHandler(d Deps) *gin.Engine {
	r := gin.New()
	// No proxy trust: the listener is loopback and RemoteIP is unused.
	_ = r.SetTrustedProxies(nil)
	// Redirects would answer an unmatched path before the guard runs —
	// send them through NoRoute instead, which the guard still covers.
	r.RedirectTrailingSlash = false
	r.RedirectFixedPath = false
	r.Use(recoverProblem(), slowRequests(), guard(d.Authorities), authboundary.Middleware(d.Auth))

	api := r.Group("/api")
	system.Register(api, system.Deps{Shutdown: d.Shutdown})
	authboundary.Register(api, d.Auth)
	conversation.Register(api, conversation.Deps{
		Reads:           d.Conversations,
		Writes:          d.ConversationWrites,
		Imports:         d.Imports,
		Jobs:            d.Jobs,
		LiveTurns:       d.LiveTurns,
		Queue:           d.Queue,
		Turns:           d.TurnActive,
		Continuing:      d.Continuing,
		Inputs:          d.Inputs,
		Approvals:       d.Approvals,
		Elicitations:    d.Elicitations,
		Workspace:       d.Workspace,
		Uploads:         d.Uploads,
		Views:           d.Views,
		ExecSessions:    d.ExecSessions,
		SideStops:       d.SideStops,
		Agent:           d.AgentSurface,
		Commands:        d.Commands,
		Hello:           d.Hello,
		ActivityClearer: d.Control,
	})
	feedback.Register(api, d.Feedback)
	control.Register(api, control.Deps{Activity: d.Control})
	agent.Register(api, d.Agents)
	httpplanusage.Register(api, d.PlanUsage)
	project.Register(api, d.Projects)
	httpboard.Register(api, d.Board)
	httpmemory.Register(api, httpmemory.Deps{Service: d.Memories, Jobs: d.Jobs})
	httpskill.Register(api, d.Skills)
	httpwebsearch.Register(api, d.WebSearch)
	httpmedia.Register(api, d.Media)
	httpmedia.RegisterOffline(api, d.Offline)
	computer.Register(api, d.Computer)
	httpllama.Register(api, d.Llama)
	channel.Register(api, d.Channels)
	automation.Register(api, d.Automations)
	hook.Register(api, d.Hooks)
	notify.Register(api, d.Notifications)
	if d.Boss != nil {
		httpboss.Register(api, d.Boss)
	}
	httppersona.Register(api, d.Personas)
	httpsshtarget.Register(api, d.SSHTargets)
	httpdocker.Register(api, d.Docker)
	httpcontact.Register(api, d.Contacts)
	httpcontact.RegisterGuard(api, d.Guard)
	httptelemetry.Register(api, d.Telemetry)
	httpleaderboard.Register(api, d.Leaderboard)
	httpfusion.Register(api, d.Fusions)
	httpcombo.Register(api, d.Combos)
	if d.Profile != nil {
		httpprofile.Register(api, d.Profile)
	}
	provider.Register(api, provider.Deps{Reads: d.Providers, Writes: d.ProviderWrites, SignIn: d.ProviderSignIn, Media: d.MediaOptions, Jobs: d.Jobs})
	setting.Register(api, setting.Deps{Reads: d.Settings, Writes: d.SettingsWriter})
	tool.Register(api, tool.Deps{Tools: d.Tools})
	update.Register(api, update.Deps{Checks: d.Updates, Desktop: d.DesktopUpdates})
	httpbackup.Register(api, httpbackup.Deps{Backup: d.Backup})
	httprestore.Register(api, httprestore.Deps{Restore: d.Restore})
	httpmcp.Register(api, d.MCP)
	httpbrowser.Register(api, d.Browser)
	httpdesktop.Register(api, d.Desktop)
	if d.TerminalWS != nil {
		api.GET("/conversations/:id/terminal", d.TerminalWS)
		api.GET("/terminal", d.TerminalWS)
	}
	httpterminal.Register(api, httpterminal.Deps{Terminals: d.Terminals})
	if d.SignInWS != nil {
		api.GET("/agents/:id/sign-in", d.SignInWS)
	}
	if d.BrowserWS != nil {
		api.GET("/conversations/:id/browser/ws", d.BrowserWS)
	}
	httpmcpserver.Register(api, d.MCPServers)
	httpplugin.Register(api, d.Plugins)
	httplifecyclehooks.Register(api, d.LifecycleHooks)
	if d.FileTree != nil {
		fsboundary.Register(api, d.FileTree, d.FileManager, d.ContainerFiles, d.FileConsent)
	}
	httpgit.Register(api, d.Git)
	enhance.Register(api, d.Enhance)
	if d.WS != nil {
		api.GET("/ws", d.WS)
	}
	webui.Register(r, d.WebAssets)

	// A browser that opens an unknown path gets the app, which shows its
	// not-found view; everything else keeps the contract's problem+json.
	r.NoRoute(func(c *gin.Context) {
		if webui.Shell(c, d.WebAssets) {
			return
		}
		// An /api path that matched no mounted route names that fact. A
		// missing skill or proposal on a route that is mounted stays
		// not_found, written by that handler. Detail stays the same words.
		code := "not_found"
		if c.Request.URL.Path == "/api" || strings.HasPrefix(c.Request.URL.Path, "/api/") {
			code = "route_not_mounted"
		}
		transport.WriteProblem(c, http.StatusNotFound, code, "no such route")
	})
	return r
}

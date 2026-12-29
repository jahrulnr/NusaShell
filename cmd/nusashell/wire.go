package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	appauth "github.com/jahrulnr/nusashell/application/auth"
	appboardsearch "github.com/jahrulnr/nusashell/application/boardsearch"
	appcomputer "github.com/jahrulnr/nusashell/application/computer"
	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appfilesearch "github.com/jahrulnr/nusashell/application/filesearch"
	appfusion "github.com/jahrulnr/nusashell/application/fusion"
	appguard "github.com/jahrulnr/nusashell/application/guard"
	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	appjob "github.com/jahrulnr/nusashell/application/job"
	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	appmedia "github.com/jahrulnr/nusashell/application/media"
	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appmodeldirectory "github.com/jahrulnr/nusashell/application/modeldirectory"
	apppersona "github.com/jahrulnr/nusashell/application/persona"
	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	appprofile "github.com/jahrulnr/nusashell/application/profile"
	appproject "github.com/jahrulnr/nusashell/application/project"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/application/setting"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	apptelemetry "github.com/jahrulnr/nusashell/application/telemetry"
	appthreadsearch "github.com/jahrulnr/nusashell/application/threadsearch"
	appwebsearch "github.com/jahrulnr/nusashell/application/websearch"
	pluginassets "github.com/jahrulnr/nusashell/assets/plugins"
	computerinstall "github.com/jahrulnr/nusashell/infrastructure/computer/install"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoagentinstall "github.com/jahrulnr/nusashell/infrastructure/repository/agentinstall"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	repoboardvector "github.com/jahrulnr/nusashell/infrastructure/repository/boardvector"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repocursortrust "github.com/jahrulnr/nusashell/infrastructure/repository/cursortrust"
	repofilemigration "github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
	repofilevector "github.com/jahrulnr/nusashell/infrastructure/repository/filevector"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
	repolearned "github.com/jahrulnr/nusashell/infrastructure/repository/learned"
	repolog "github.com/jahrulnr/nusashell/infrastructure/repository/log"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	"github.com/jahrulnr/nusashell/infrastructure/repository/mediadescription"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repomemorymaintenance "github.com/jahrulnr/nusashell/infrastructure/repository/memorymaintenance"
	repomemoryshort "github.com/jahrulnr/nusashell/infrastructure/repository/memoryshort"
	repomessagefeedback "github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	repomodelcall "github.com/jahrulnr/nusashell/infrastructure/repository/modelcall"
	repomodeldatabase "github.com/jahrulnr/nusashell/infrastructure/repository/modeldatabase"
	repopersona "github.com/jahrulnr/nusashell/infrastructure/repository/persona"
	repopick "github.com/jahrulnr/nusashell/infrastructure/repository/pick"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	reposshtarget "github.com/jahrulnr/nusashell/infrastructure/repository/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repothreadvector "github.com/jahrulnr/nusashell/infrastructure/repository/threadvector"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
	serviceagentupdate "github.com/jahrulnr/nusashell/infrastructure/service/agentupdate"
	coredecision "github.com/jahrulnr/nusashell/infrastructure/service/core/decision"
	coredescription "github.com/jahrulnr/nusashell/infrastructure/service/core/description"
	coreembedding "github.com/jahrulnr/nusashell/infrastructure/service/core/embedding"
	coreimage "github.com/jahrulnr/nusashell/infrastructure/service/core/image"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	coremediaoption "github.com/jahrulnr/nusashell/infrastructure/service/core/mediaoption"
	coremusic "github.com/jahrulnr/nusashell/infrastructure/service/core/music"
	corerank "github.com/jahrulnr/nusashell/infrastructure/service/core/rerank"
	corespeech "github.com/jahrulnr/nusashell/infrastructure/service/core/speech"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcatalog "github.com/jahrulnr/nusashell/infrastructure/service/core/text/catalog"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	textgeneratecontent "github.com/jahrulnr/nusashell/infrastructure/service/core/text/generatecontent"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	textresponses "github.com/jahrulnr/nusashell/infrastructure/service/core/text/responses"
	coretranscription "github.com/jahrulnr/nusashell/infrastructure/service/core/transcription"
	corevideo "github.com/jahrulnr/nusashell/infrastructure/service/core/video"
	"github.com/jahrulnr/nusashell/infrastructure/service/forwarding"
	servicehook "github.com/jahrulnr/nusashell/infrastructure/service/hook"
	servicemodelsdev "github.com/jahrulnr/nusashell/infrastructure/service/modelsdev"
	servicenetwork "github.com/jahrulnr/nusashell/infrastructure/service/network"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	serviceplanusage "github.com/jahrulnr/nusashell/infrastructure/service/planusage"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	serviceprogram "github.com/jahrulnr/nusashell/infrastructure/service/program"
	servicessh "github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
	toolmedia "github.com/jahrulnr/nusashell/infrastructure/service/tool/media"
	toolmemory "github.com/jahrulnr/nusashell/infrastructure/service/tool/memory"
	toolowner "github.com/jahrulnr/nusashell/infrastructure/service/tool/owner"
	toolplan "github.com/jahrulnr/nusashell/infrastructure/service/tool/plan"
	toolproject "github.com/jahrulnr/nusashell/infrastructure/service/tool/project"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
	toolsummary "github.com/jahrulnr/nusashell/infrastructure/service/tool/summary"
	toolexec "github.com/jahrulnr/nusashell/infrastructure/service/tool/terminal"
	toolweb "github.com/jahrulnr/nusashell/infrastructure/service/tool/web"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	serviceworkload "github.com/jahrulnr/nusashell/infrastructure/service/workload"
	sttinstall "github.com/jahrulnr/nusashell/infrastructure/stt/install"
	"github.com/jahrulnr/nusashell/infrastructure/stt/whisper"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/migration"
	"github.com/jahrulnr/searchwire"
)

// engine is the wired application slice every front-end shares — the
// conversation broker over repositories, provider adapters, and tools,
// plus the diagnostic logger the adapters report to. The
// `serve` HTTP server composes one of these; providers and settings
// come from admin.LoadBoot.
type engine struct {
	conversations *appconversation.ConversationApp
	contacts      *appcontact.App
	// guard is the ADR-0015 §4 use case; part 2 hands it to the jobs.
	guard *appguard.App
	// hooks is the owner's lifecycle-hooks settings use case (ADR-0023): the
	// file in the storage root, its runner, and the last run of each hook.
	hooks *apphooks.App
	// decision is the guard's decision-model adapter; calls is the
	// model-call ledger its telemetry rows land in. localGate is the
	// ADR-0021 admission check serve hands the guard.
	decision  dservice.DecisionModelService
	localGate *applocalmodel.Gate
	calls     drepo.ModelCalls
	// telemetry is the model-call ledger's read side; serve starts its
	// retention loop.
	telemetry *apptelemetry.App
	// profile is the owner's user.md and soul.md; profileStore is the file
	// store beneath it, which serve hangs the resource.changed notice off.
	profile      *appprofile.App
	profileStore *repoprofile.Store
	convs        drepo.Conversation
	agents       *appagent.AgentApp
	agentRuntime dservice.AgentRuntime
	agentQuota   dservice.AgentQuotaSource
	projects     *appproject.ProjectApp
	projectRepo  drepo.Project
	// projectStore is the concrete repository behind projectRepo — tests
	// swap the port field for a fake, so the notice wires off this one.
	projectStore *repoproject.Repository
	providers    drepo.Provider
	personas     *apppersona.App
	personaRepo  *repopersona.Repository
	fusions      *appfusion.App
	fusionRepo   *repofusion.Repository
	// modelDirectory refreshes the public model database the fusion side
	// notes fall back to; serve runs its daily refresh.
	modelDirectory *appmodeldirectory.Service
	auth           *appauth.AuthApp
	// db is the application database; the caller closes it after the
	// conversation app has shut down.
	db     *sql.DB
	logger *repolog.Logger
	// storageDir is the resolved storage root, for stores composed later
	// (the WhatsApp device file).
	storageDir string
	// backupSource is the storage-layout adapter the backup use case
	// snapshots through.
	backupSource *repobackup.Source
	// tools is the model runtime's tool catalog; the server adds the
	// built-in MCP servers' tools before it serves. toolOutputs keeps tool
	// files (images) per thread.
	tools       map[string]dservice.Tool
	toolOutputs drepo.ToolOutput
	// workloads is the shared CPU/memory boundary exec, sessions, and
	// locally launched agents run under; serve closes it at shutdown.
	workloads *serviceworkload.Supervisor
	// terminals is the agent exec-session registry — the owner surface
	// lists and stops through the conversation app; serve hangs the
	// exec-sessions resource.changed notice off it.
	terminals *toolexec.SessionStore
	// mediaTools are the media role tools provider rooms run natively; the
	// server also serves the same instances as the "media" MCP catalog for
	// ACP rooms.
	mediaTools []dservice.Tool
	// mcpTools offers the tools of the owner's MCP servers.
	mcpTools *toolmcp.Registry
	// planEvents is the registry a room's update_plan calls resolve their
	// live turn sink through; delivery binds one per running turn.
	planEvents *toolplan.Dispatcher
	// agentRepo resolves an agent's saved environment; agentCatalog is the
	// model list the server negotiated with each agent — the same
	// repository holds both.
	agentRepo     *repoagent.Repository
	providerRepo  drepo.Provider
	agentCatalog  drepo.AgentCatalogStore
	contactRepo   *repocontact.Repository
	pluginRepo    *repoplugin.Repository
	mcpServerRepo *repomcpserver.Repository
	settings      *setting.SettingApp
	// skills is the skill catalog reference search offers.
	skills drepo.Skills
	// skillResources reads supporting text files through the same catalog.
	skillResources drepo.SkillResources
	// skillWriter is the learned-skill write port an accept or delete goes
	// through. Compose refuses a catalog that cannot write, because pending
	// proposals stay decidable in every mode.
	skillWriter drepo.SkillWriter
	// skillPasses binds each running review pass's source-window facts for
	// skill_manage; the review deps and the manage tool share it.
	skillPasses *appskill.ReviewPasses
	// skillResets is the learned library's whole-reset port, and
	// skillLibrary the write gate every learned-skill write phase runs
	// under — the Skills page, skill_manage, and any future candidate pass
	// share the one instance so a reset serializes against all of them.
	// skillDeletions is the same adapter as the per-skill delete and the
	// page's forget of skills deleted on disk; it is concrete because
	// serve hangs the resource.changed notices off the skill stores.
	skillResets    drepo.SkillResets
	skillDeletions *reposkill.Deletions
	skillLibrary   *appskill.LibraryWrites
	skillLocal     *reposkill.Local
	skillProposals *reposkill.Proposals
	skillOwnership *reposkill.Ownership
	skillDecisions *reposkill.Decisions
	// ssh holds the machines threads can run on and the connections to them;
	// serve builds their use case and closes the connections once nothing
	// runs over them.
	ssh sshEnvironments
	// buildGate admits one skill builder room's build at a time (#318).
	buildGate *appskill.BuildGate
	// uploads and picks keep what the owner attaches to a message: files,
	// and marks made on a thread's live page.
	uploads drepo.Uploads
	picks   drepo.Picks
	// memory remembers the owner and their work across threads; the
	// server serves it as the built-in "memory" MCP server. memoryRepo is
	// the store beneath it, which reference search reads directly; serve
	// hangs the resource.changed notices off both stores.
	memory          *appmemory.App
	memoryRepo      *repomemory.Repository
	memoryProposals *repomemory.Proposals
	// learnedRepo is the learned-lines store beneath the memory app;
	// serve hangs the resource.changed notice off it too.
	learnedRepo *repolearned.Repository
	// threadSearch embeds thread messages for meaning search; serve runs
	// its startup sweep and hands it to the control app.
	threadSearch *appthreadsearch.Indexer
	// boardSearch embeds live tickets for board meaning search; serve runs
	// its startup sweep and hands it to the board app.
	boardSearch *appboardsearch.Indexer
	// fileSearch is the consent-gated meaning index behind the file
	// search tool's meaning parameter and the fs consent endpoints.
	fileSearch *appfilesearch.Service
	// board storage is composed here; the use case itself is built in serve
	// where the control waker exists.
	boardRepo  drepo.Board
	boardFiles drepo.Uploads
	// webSearch edits the web tools' settings.
	webSearch *appwebsearch.App
	// plugins projects enabled plugin skills and MCP servers into the runtime.
	plugins *appplugin.App
	// media runs the media roles; the WebUI transcribes voice input on it.
	media *appmedia.App
	// offline runs the offline speech install use cases; serve attaches
	// the WebSocket progress sink once the hub exists.
	offline *appmedia.Offline
	// computer runs the computer-use install use cases and contributes
	// the built-in "computer" MCP server; serve attaches its progress
	// sink and HTTP dep once the hub and handler exist.
	computer *appcomputer.App
	// configStore and configPath let late-composed readers (the review
	// pass's model and cadence) load live settings the way serve's
	// liveConfig does.
	configStore config.Store
	configPath  string
}

// compose wires repositories, provider adapters, the tool catalog, and
// the conversation broker from boot state. workspaceRoot is the
// delivery's default workspace — the root file tools, file://
// resolution, and the local driver's FallbackRoot run against when a
// room binds no workspace. A fallible step after the logger is created
// closes it (and the database) before returning, so an error return
// never leaks either. Caller owns
// Shutdown on the broker and Close on the logger.
func compose(cfg config.Config, secrets *reposecret.Store, configPath, workspaceRoot string, credentials appprovider.CredentialResolver) (eng *engine, err error) {
	// An empty root would silently resolve to the process cwd inside
	// CheckRoot — exactly the accidental-coupling this param removes.
	if workspaceRoot == "" {
		return nil, errors.New("compose: workspace root is required")
	}
	dir, err := filepath.Abs(cfg.Storage.Dir)
	if err != nil {
		return nil, err
	}
	providers := repoprovider.NewProviderRepository(filepath.Join(dir, "providers"), secrets)
	// The credential seam every provider call resolves bearer material
	// through — serve passes the management app so refresh state is shared.
	convs := repoconversation.NewConversationRepository(filepath.Join(dir, "conversations"))
	tools := map[string]dservice.Tool{}
	workspaceStore := repoworkspace.NewLocal()
	home, err := repofiletree.NewLocal().HomeDir()
	if err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if err := reporuntime.PrepareLaunchers(filepath.Join(dir, "runtimes"), executable); err != nil {
		return nil, err
	}
	commandEnv := toolexec.LocalEnvironment{Storage: dir}
	builtinDir := filepath.Join(dir, "builtin-skills")
	if err := reposkill.InstallBuiltins(builtinDir, toolskill.Builtins()); err != nil {
		return nil, err
	}
	nusaRoot, err := learnedSkillRoot(cfg.Skills.Improvement, dir)
	if err != nil {
		return nil, err
	}
	var skillStore *reposkill.Local
	var skillWriter drepo.SkillWriter
	var skills, readSkill, skillValidate dservice.Tool
	// eng is declared ahead of the tool catalog so skill_validate's budget
	// closure can read the same live settings source skill_manage uses; it
	// is assigned once the engine literal below is built, long before any
	// tool call can run.
	writeFile, err := toolfile.NewFileWriteTool(workspaceStore, workspaceRoot)
	if err != nil {
		return nil, err
	}
	patchFile, err := toolfile.NewFilePatchTool(workspaceStore, workspaceRoot)
	if err != nil {
		return nil, err
	}
	searchFiles, err := toolfile.NewFileSearchTool(workspaceStore, workspaceRoot)
	if err != nil {
		return nil, err
	}
	toolOutputs, err := repoconversation.NewToolOutputRepository(filepath.Join(dir, "conversations"))
	if err != nil {
		return nil, err
	}
	// Exec, sessions, and locally launched agents share a workload supervisor.
	// Linux and Windows bound CPU and memory; other platforms launch unwrapped.
	workloads := serviceworkload.New(cfg.Terminal.Memory.Max.Int64(), dir, slog.Default())
	serviceworkload.SetDefault(workloads)
	// A compose that fails past this point must not leave the instance
	// slice — and its memory cap — behind.
	defer func() {
		if err != nil {
			workloads.Close()
		}
	}()
	self, err := system.SelfPath()
	if err != nil {
		return nil, err
	}
	execTool, err := toolexec.NewExecTool(toolOutputs, toolexec.NewLocalRunner(commandEnv, workloads, self))
	if err != nil {
		return nil, err
	}
	// One terminal-session registry shared by every conversation — tools
	// resolve the room from ctx; the app reaps through it on delete and
	// shutdown.
	terminals := toolexec.NewSessionStore(commandEnv, workloads)
	execSession, err := toolexec.NewExecSessionTool(terminals)
	if err != nil {
		return nil, err
	}
	writeStdin, err := toolexec.NewWriteStdinTool(terminals)
	if err != nil {
		return nil, err
	}
	// project_context is a harness-side hydration tool: the
	// environment runs it before each provider call and persists the
	// AGENTS.md + layout render as a deduped record.
	projectContext, err := toolproject.NewProjectContextTool(workspaceStore, workspaceRoot)
	if err != nil {
		return nil, err
	}
	// The compaction checkpoint contract's schema rides every room's
	// catalog — the turn and the fold send the same tools array — and
	// only the fold executes it.
	summaryTool, err := toolsummary.NewSummaryTool()
	if err != nil {
		return nil, err
	}
	// update_plan events reach the running turn's own event sink —
	// delivery binds one per room through this registry, the role
	// SessionStore plays for exec sessions.
	planEvents := toolplan.NewDispatcher()
	updatePlan, err := toolplan.NewUpdatePlanTool(planEvents)
	if err != nil {
		return nil, err
	}
	// Web search/fetch run locally through searchwire so the bound model
	// reasons over raw results itself — the answer tool is deliberately
	// skipped: it delegates answering to a provider-side model. The
	// conversation output store lets oversized fetches spill to readable
	// artifacts instead of eliding mid-document.
	// Their settings are read live: an edit in Settings or with `config
	// set` reaches the next call, and the master switch the next step.
	// localGate is assigned once the database opens below; dependents
	// only store closures that run long after wiring.
	var localGate *applocalmodel.Gate
	libDefaults := toolweb.LibraryDefaults
	// One settings app serves every writer — the web-search deps, the
	// offline voice picker, the serve routes — so a write announces once.
	settings := setting.New(repoconfig.NewLocal(), configPath)
	webSearch := appwebsearch.New(appwebsearch.Deps{
		Config: func() (config.WebSearchConfig, error) {
			live := cfg
			if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
				return config.WebSearchConfig{}, err
			}
			return live.WebSearch, nil
		},
		Settings:    settings,
		Secrets:     secrets,
		Providers:   providers,
		Credentials: credentials,
		Native:      toolweb.NativeSearch,
		Gate: func() appwebsearch.WebGate {
			return localGate
		},
		Defaults: appwebsearch.Defaults{
			Limit: libDefaults.Limit, Timeout: libDefaults.Timeout, MaxResponseBytes: libDefaults.MaxResponseBytes,
			MaxRawBytes: libDefaults.MaxRawBytes, UserAgent: libDefaults.UserAgent,
		},
		Log: slog.Default(),
	})
	webTools, err := toolweb.Tools(toolOutputs, webSearch, webSearch, func(ctx context.Context, p dservice.WebProvider) error {
		return localGate.AdmitWebProvider(ctx, p)
	}, searchwire.ToolSearch, searchwire.ToolFetch, searchwire.ToolSearchMedia,
		searchwire.ToolSearchProducts, searchwire.ToolSearchPlaces)
	if err != nil {
		return nil, err
	}
	for _, tool := range webTools {
		tools[tool.Schema().Name()] = tool
	}
	webSearch.UseTools(
		tools["web_"+searchwire.ToolSearch],
		tools["web_"+searchwire.ToolFetch],
		tools["web_"+searchwire.ToolSearchMedia],
	)

	// The application database holds relational state (accounts and
	// sessions today). Opened before the logger so a failure leaks nothing.
	authMode, ok := enum.ParseAuthMode(cfg.Server.Auth)
	if !ok {
		return nil, fmt.Errorf("server.auth: unknown mode %q", cfg.Server.Auth)
	}
	db, err := store.Open(context.Background(), filepath.Join(dir, "nusashell.db"), migration.Files)
	if err != nil {
		return nil, err
	}
	// compose runs only on the serve path, after the storage lease is
	// held: the file steps migrate data outside the database before any
	// repository or worker can read it, and the ledger row lands only
	// after each step's files are converted.
	if err := repofilemigration.Run(context.Background(), db, dir, fileMigrationSteps()); err != nil {
		_ = db.Close()
		return nil, err
	}
	pluginFiles := repoplugin.New(db, filepath.Join(dir, "plugins"))
	// The hook runner executes the owner's hook commands on this host and
	// remembers each hook's last run; the plugin view reads those runs beside
	// the hooks a package ships (ADR-0023 §9).
	hookRunner := servicehook.New(commandEnv, workloads)
	pluginApp := appplugin.New(appplugin.Deps{Plugins: pluginFiles, Marketplaces: repoplugin.NewMarketplaceRepository(pluginFiles), Files: pluginFiles,
		Fetcher: serviceplugin.NewFetcher(pluginassets.Recommended()), Secrets: secrets, Accounts: pluginFiles,
		Recommended: pluginassets.Recommended(), LookPath: system.LookPath, GOOS: runtime.GOOS,
		Programs: serviceprogram.New(filepath.Join(dir, "plugins", "programs")),
		Checker:  serviceplugin.NewChecker(), Runs: hookRunner, Environment: commandEnv})
	// A 0.2.1 install cached the released Email 1.0.0 singleton manifest;
	// swap it for the embedded account-scoped package before anything
	// projects plugins. A failure is logged — the old cache keeps working.
	if err := pluginApp.RefreshMigratedEmail(context.Background()); err != nil {
		slog.Warn("plugin account migration refresh failed", "error", err)
	}
	// Program folders outlive their plugin when files were locked at
	// uninstall; drop the ones no installed plugin uses.
	if err := pluginApp.SweepPrograms(context.Background()); err != nil {
		slog.Warn("plugin program sweep failed", "error", err)
	}
	skillStore = reposkill.NewLocal(home, nusaRoot, builtinDir, pluginApp.SkillDirs)
	// accepts and deletes go through this writer in every mode, so a catalog
	// that cannot write refuses compose here.
	skillWriter, err = learnedWriter(skillStore)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	skills, err = toolskill.NewSkillsTool(skillStore)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	readSkill, err = toolskill.NewReadSkillTool(skillStore, reporuntime.SkillLauncher(filepath.Join(dir, "runtimes")))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	// skill_validate is the staged-directory half of admission: it reads a
	// skill directory on disk through the same repository the catalog uses
	// and reports the rules a create would be judged by, minus evidence.
	// It writes nothing, so it sits in the shared catalog beside
	// skills/read_skill rather than behind the review room's allowlist.
	skillValidate, err = toolskill.NewSkillValidateTool(func(ctx context.Context, path, kind, genre string) (toolskill.ValidateResponse, error) {
		res, err := appskill.ValidateDir(ctx, appskill.ValidateDirDeps{
			Drafts:  skillStore,
			Catalog: skillStore,
			Budget:  eng.skillCatalogBudget,
			Convs:   convs,
		}, appskill.ValidateDirInput{
			Workspace: dservice.HostFolder(ctx),
			Dir:       path,
			Kind:      kind,
			Genre:     genre,
		})
		if err != nil {
			return toolskill.ValidateResponse{}, err
		}
		out := toolskill.ValidateResponse{
			Name: res.Name, Valid: len(res.Violations) == 0, Notes: res.Notes, Citable: res.Citable,
		}
		for _, v := range res.Violations {
			out.Violations = append(out.Violations, toolskill.ManageViolation{Rule: string(v.Rule), Message: v.Message})
		}
		return out, nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, tool := range []dservice.Tool{searchFiles, writeFile, patchFile, execTool, execSession, writeStdin, projectContext, skills, readSkill, skillValidate, updatePlan} {
		tools[tool.Schema().Name()] = tool
	}
	// The learned library's reset and per-skill delete share one adapter:
	// it knows the learned root the whole-root quarantine renames beside.
	skillDeletes := reposkill.NewDeletionsAt(db, skillWriter, nusaRoot)
	// The proposal, ownership, and decision stores are singletons: the
	// Skills page, skill_manage, the review pass, and boot recovery all
	// write through these, so their resource.changed notices see every write.
	skillProposals := reposkill.NewProposals(db)
	skillOwnership := reposkill.NewOwnership(db)
	skillDecisions := reposkill.NewDecisions(db)
	// A library reset interrupted mid-wipe leaves its quarantine marker.
	// Settle it before the per-skill and manifest recoveries read the
	// catalog, so they see the world the reset left — never the one it
	// found. The live root suggest mode may already have recreated empty
	// is not touched; only the marker is finished.
	if err := skillDeletes.RecoverReset(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("recover interrupted skill reset: %w", err)
	}
	// Finish or restore any learned-skill delete a crash interrupted before
	// traffic can read the catalog. The ownership row is the committed truth.
	if err := skillDeletes.RecoverDeletes(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("recover interrupted skill deletes: %w", err)
	}
	// Heal manifest writes a crash left between the commit point and the
	// recorded removals. Best-effort like the rest of startup recovery:
	// diagnostics are logged, traffic still comes up.
	if diagnostics, err := appskill.RecoverManifests(context.Background(), appskill.RecoverDeps{
		Proposals: skillProposals,
		Decisions: skillDecisions,
		Ownership: skillOwnership,
		Catalog:   skillStore,
		Writer:    skillWriter,
	}); err != nil {
		slog.Default().Warn("skill manifest recovery failed", "error", err)
	} else {
		for _, diagnostic := range diagnostics {
			slog.Default().Warn("skill manifest recovery", "diagnostic", diagnostic)
		}
	}
	auth, err := appauth.New(repoauth.New(db), password.Bcrypt{}, authMode, cfg.Server.Exposed())
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	logOpts := repolog.Options{MaxLines: cfg.Log.MaxLines, MaxFiles: cfg.Log.MaxFiles, Redact: redact.WithoutBodies}
	uploads, err := repoupload.New(filepath.Join(dir, "uploads"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	boardFiles, err := repoupload.New(filepath.Join(dir, "board-files"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	picks, err := repopick.New(filepath.Join(dir, "picks"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	logger, err := repolog.New(filepath.Join(dir, "logs"), logOpts)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	// One adapter instance per wire style — each is stateless and reads the
	// provider per Send, so the same instance serves every provider of a style.
	// The map is declared empty here and filled below, after the tool catalog
	// decides whether the omitted-attachment placeholder may name a reader;
	// the vision resolver closes over it and reads it per call.
	// The telemetry ledger: provider attempts record through the wire
	// adapters, agent turns through the job deps — one store, one row
	// per model call (migration 0034).
	calls := repomodelcall.New(db)
	textOpts := coretext.Options{
		Title:          cfg.App.Name,
		Referer:        cfg.App.Source,
		Logger:         logger,
		Calls:          calls,
		ConnectTimeout: time.Duration(cfg.Service.ConnectTimeout),
		HeaderTimeout:  time.Duration(cfg.Service.HeaderTimeout),
		IdleTimeout:    time.Duration(cfg.Service.IdleTimeout),
		FileRoot:       workspaceRoot,
		FileStore:      workspaceStore,
		ToolOutputs:    toolOutputs,
	}
	services := make(map[enum.Style]dservice.TextModelService, 4)
	// Media tools run on the models assigned to the media roles in
	// Settings → Models, read from the file on every call so a change
	// applies without a restart.
	mediaClient := coremedia.New(coremedia.Options{
		Logger:        logger,
		Referer:       cfg.App.Source,
		Title:         cfg.App.Name,
		HeaderTimeout: time.Duration(cfg.Service.HeaderTimeout),
		IdleTimeout:   time.Duration(cfg.Service.IdleTimeout),
	})
	// The local-models-only gate (ADR-0021) wraps every model port below:
	// project state and room->project reads are live, and the forwarding
	// probe asks each would-be-local server whether it passes the model on.
	localGate = applocalmodel.New(repoproject.New(db), convs, forwarding.New(3*time.Second))
	// The guard's decision model shares the media client's transport —
	// OpenRouter's Decisions API is a media-style endpoint, not a chat one.
	decision := applocalmodel.Decision(coredecision.New(mediaClient), localGate)
	// Offline speech resolves its inputs per call: the installer owns
	// <data>/whisper, <data>/models/stt, and <data>/piper with
	// <data>/models/tts, and the settings probe reads live config so a
	// model, language, or voice change applies without restart. The
	// speech-source rule needs the offline engine and voice here, so
	// this builds before the media app.
	offlineSettings := func() appmedia.OfflineSettings {
		live := cfg
		if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
			return appmedia.OfflineSettings{}
		}
		return appmedia.OfflineSettings{
			Model:    live.Media.STTOfflineModel,
			Language: live.Media.STTOfflineLanguage,
			Voice:    live.Media.TTSOfflineVoice,
		}
	}
	sttInstaller := sttinstall.New(dir, "", "")
	ttsSynthesizer := sttinstall.NewTTSSynthesizer(dir)
	offline := appmedia.NewOffline(appmedia.OfflineDeps{
		Installer: sttInstaller,
		Settings:  offlineSettings,
		SelectVoice: func(voiceID string) error {
			_, err := settings.Set("media.tts_offline_voice", voiceID)
			return err
		},
		Synthesizer: ttsSynthesizer,
	})
	// The offline transcription engine serves every speech path the
	// source rule picks it for — the media app's Transcribe and the file
	// readers share this one instance.
	offlineSTT := whisper.NewTranscriber(dir,
		func() string { return offlineSettings().Model },
		func() string { return offlineSettings().Language })
	mediaModels := appmedia.New(providers, func() (appmedia.Roles, error) {
		live := cfg
		if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
			return appmedia.Roles{}, err
		}
		role := func(r config.ModelRole) appmedia.Assignment {
			return appmedia.Assignment{ProviderID: r.Provider, ModelID: r.Model}
		}
		m := live.Models
		return appmedia.Roles{
			Embedding: role(m.Embedding), Image: role(m.Image), Video: role(m.Video), Speech: role(m.Speech), Transcription: role(m.Transcription), Music: role(m.Music),
			Vision: role(m.Vision), ReadingConsent: live.Media.ReadingConsent,
			Rerank: role(m.Rerank), RerankEnabled: live.Memory.Rerank,
		}, nil
	}, appmedia.Adapters{
		Embedding:          applocalmodel.Embedding(coreembedding.New(mediaClient), localGate),
		Rerank:             applocalmodel.Rerank(corerank.New(mediaClient), localGate),
		Image:              applocalmodel.Image(coreimage.New(mediaClient), localGate),
		Speech:             applocalmodel.Speech(corespeech.New(mediaClient), localGate),
		Transcription:      applocalmodel.Transcription(coretranscription.New(mediaClient), localGate),
		Video:              applocalmodel.Video(corevideo.New(mediaClient, 0), localGate),
		Music:              applocalmodel.Music(coremusic.New(mediaClient), localGate),
		Description:        applocalmodel.Description(coredescription.New(services), localGate),
		Options:            coremediaoption.New(mediaClient),
		Offline:            offline,
		OfflineTranscriber: offlineSTT,
	}, credentials, calls, localGate)
	mediaMaking := toolmedia.Deps{
		Models: mediaModels, Outputs: toolOutputs, Workspace: workspaceStore, Root: workspaceRoot,
	}
	mediaTools, err := toolmedia.Tools(mediaMaking)
	if err != nil {
		_ = logger.Close()
		_ = db.Close()
		return nil, err
	}
	for _, tool := range mediaTools {
		tools[tool.Schema().Name()] = tool
	}
	// The file readers route by the turn model's capabilities: attach what it
	// can read, describe (or transcribe) what it cannot. The vision bridge
	// and the description store are read per call, so Settings changes apply
	// without a restart; the resolver loads what models.vision names and
	// picks the text adapter for that model's wire style — the same
	// (provider, model) → service resolution a turn uses.
	vision := dservice.VisionFuncs{
		Settings: func(context.Context) (dservice.VisionReading, error) {
			live := cfg
			if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
				return dservice.VisionReading{}, err
			}
			return dservice.VisionReading{
				ProviderID: live.Models.Vision.Provider,
				ModelID:    live.Models.Vision.Model,
				Consent:    live.Media.ReadingConsent,
			}, nil
		},
		Resolve: func(ctx context.Context, providerID, modelID string) (dservice.VisionTarget, error) {
			prov, err := providers.Load(ctx, providerID)
			if err != nil {
				return dservice.VisionTarget{}, err
			}
			model, ok := prov.Model(modelID)
			if !ok {
				return dservice.VisionTarget{}, fmt.Errorf(
					"the vision model %s is no longer in provider %s's catalog — choose another for models.vision", modelID, providerID)
			}
			style := model.WireStyle(prov.Style())
			svc, ok := services[style]
			if !ok {
				return dservice.VisionTarget{}, fmt.Errorf("no adapter for the vision model's wire style %s", style)
			}
			// Admit before credentials resolve: a refused vision call must
			// not even refresh the provider's token.
			if err := localGate.Admit(ctx, prov, model); err != nil {
				return dservice.VisionTarget{}, err
			}
			bearer, err := credentials.CredentialFor(ctx, prov, "")
			if err != nil {
				return dservice.VisionTarget{}, err
			}
			return dservice.VisionTarget{Provider: prov, Model: model, Service: svc, Key: bearer.Token, AccountID: bearer.AccountID}, nil
		},
	}
	// Descriptions live behind a repository, so a deleted room's text leaves
	// with the room: the tool writes it and the broker purges it.
	descriptions := mediadescription.New(filepath.Join(dir, "media-descriptions"))
	media := toolfile.MediaDeps{Descriptions: descriptions, Vision: vision, Describer: applocalmodel.Description(coredescription.New(services), localGate), Transcriber: mediaModels, Offline: offlineSTT, Outputs: toolOutputs}
	readMedia, err := toolfile.NewReadMediaTool(workspaceStore, workspaceRoot, media)
	if err != nil {
		_ = logger.Close()
		_ = db.Close()
		return nil, err
	}
	readFile, err := toolfile.NewFileReadTool(workspaceStore, workspaceRoot, media)
	if err != nil {
		_ = logger.Close()
		_ = db.Close()
		return nil, err
	}
	tools[readMedia.Schema().Name()] = readMedia
	tools[readFile.Schema().Name()] = readFile
	// The placeholder a model without the modality sees names the reader
	// that can actually help with that modality — and only when this build
	// registered it.
	var readers wire.Readers
	if _, ok := tools[toolfile.ReadMediaToolName]; ok {
		readers.Image = toolfile.ReadMediaToolName
	}
	if _, ok := tools[toolmedia.TranscribeToolName]; ok {
		readers.Audio = toolmedia.TranscribeToolName
	}
	textOpts.MediaReaders = readers
	services[enum.StyleCompletion] = applocalmodel.TextModel(textcompletion.New(textOpts), localGate)
	services[enum.StyleResponses] = applocalmodel.TextModel(textresponses.New(textOpts), localGate)
	services[enum.StyleMessages] = applocalmodel.TextModel(textmessages.New(textOpts), localGate)
	services[enum.StyleGenerateContent] = applocalmodel.TextModel(textgeneratecontent.New(textOpts), localGate)
	// Memory is read live too: turning it off in Settings stops the index
	// and the tools at the next step. Memory search embeds with the
	// embedding role when one is assigned, and falls back to full text.
	liveMemory := func() config.MemoryConfig {
		live := cfg
		if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
			return cfg.Memory
		}
		return live.Memory
	}
	projectRepo := repoproject.New(db)
	mcpServerRepo := repomcpserver.New(db, secrets)
	memoryRepo := repomemory.New(db)
	memoryProposals := repomemory.NewProposals(db)
	learnedRepo := repolearned.New(db)
	feedbackRepo := repomessagefeedback.New(db)
	// The owner's user.md and soul.md live beside the config file, where
	// they can be edited by hand too; every thread reads them as context,
	// and promote writes a learned line back through the same app.
	profiles := repoprofile.New(filepath.Dir(configPath))
	profileApp := appprofile.New(profiles, profiles.Dir())
	memory := appmemory.New(appmemory.Deps{
		Memories: memoryRepo, Resets: memoryRepo, Projects: projectRepo, Proposals: memoryProposals, Rooms: convs, Embed: mediaModels, Rerank: mediaModels,
		Redact:        redact.String,
		Enabled:       func() bool { return liveMemory().On() },
		Consolidation: func() string { return liveMemory().Consolidation },
		MaintainAt:    func() string { return liveMemory().Maintain.At },
		Maintenance:   repomemorymaintenance.New(db),
		Feedbacks:     feedbackRepo,
		Short:         repomemoryshort.New(db),
		Learned:       learnedRepo,
		Profile:       profileApp,
		Learn:         func() bool { return liveMemory().LearnOn() },
		Timezone:      system.LocalTimezone,
		Log:           slog.Default(),
	})
	memoryIndex, err := toolmemory.NewIndexTool(memory)
	if err != nil {
		_ = logger.Close()
		_ = db.Close()
		return nil, err
	}
	tools[memoryIndex.Schema().Name()] = memoryIndex
	// The owner's user.md and soul.md live beside the config file, where
	// they can be edited by hand too; every thread reads them as context.
	ownerRecord, err := toolowner.NewTool(profiles, system.LocalTimezone, memory.LearnedBlocks)
	if err != nil {
		_ = logger.Close()
		_ = db.Close()
		return nil, err
	}
	tools[ownerRecord.Schema().Name()] = ownerRecord
	mcpTools := toolmcp.NewRegistry(toolOutputs, admin.CLIName, version, nil)
	// Computer use: the pinned Optimus install plus the built-in "computer"
	// MCP server it contributes. Settings read live so a PATCH lands on the
	// next contributed() call; the runtime status and tool calls go through
	// the same registry the model runtime loads.
	computerInstaller := computerinstall.New(dir, "")
	computerApp := appcomputer.New(appcomputer.Deps{
		Installer: computerInstaller,
		Settings: func() appcomputer.Settings {
			live := cfg
			if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
				return appcomputer.Settings{}
			}
			return appcomputer.Settings{Enabled: live.Computer.Enabled, Pace: live.Computer.Pace, Overlay: live.Computer.Overlay != nil && *live.Computer.Overlay}
		},
		SetEnabled: func(on bool) error {
			_, err := settings.Set("computer.enabled", fmt.Sprint(on))
			return err
		},
		Runtime: func() appcomputer.RuntimeStatus {
			for _, st := range mcpTools.Status() {
				if st.Name == dservice.ComputerMCPServer {
					return appcomputer.RuntimeStatus{Connected: st.Connected, Tools: st.Tools, Error: st.Error}
				}
			}
			return appcomputer.RuntimeStatus{}
		},
		CallTool: func(ctx context.Context, tool string, args map[string]any) (string, error) {
			raw, err := json.Marshal(args)
			if err != nil {
				return "", err
			}
			name := dservice.ComputerMCPServer + "_" + tool
			t, ok := mcpTools.Tool(name)
			if !ok {
				return "", fmt.Errorf("the computer tool %s is not connected", tool)
			}
			call, err := entity.NewToolCall("call_"+time.Now().Format("150405.000000"), name, string(raw), enum.TooltypeOrigin)
			if err != nil {
				return "", err
			}
			res, err := t.Execute(ctx, call, func(string) {})
			if err != nil {
				return "", err
			}
			return res.Text, nil
		},
	})
	localEnv := localEnvironment(workspaceRoot, workspaceStore, services, tools, mcpTools)
	environments := map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: localEnv}
	sshRooms := sshEnvironments{
		targets: reposshtarget.New(db), secrets: secrets,
		pool:  servicessh.NewPool(reposshkeys.New(filepath.Join(dir, "ssh", "known_hosts")), secrets),
		local: localEnv, storageDir: dir,
		outputs: toolOutputs, terminals: terminals, reading: media, making: mediaMaking,
	}

	// External agents run as child processes speaking ACP; one runtime
	// serves every room bound to an agent. The conversation app it reports
	// agent-started runs to is composed below, so the callback reads it
	// through the variable assigned there — no held run can exist before
	// the first turn, which cannot run before the app does.
	var conversations *appconversation.ConversationApp
	agentRepo := repoagent.New(filepath.Join(dir, "agents"), secrets)
	agentRuntimeRaw := serviceagent.New(serviceagent.Options{
		ClientName:       admin.CLIName,
		ClientTitle:      admin.ProductName,
		ClientVersion:    version,
		Workspace:        workspaceStore,
		BuiltinSkillsDir: builtinDir,
		Uploads:          uploads,
		Catalog:          agentRepo,
		Profile:          profiles,
		Timezone:         system.LocalTimezone,
		LearnedBlocks:    memory.LearnedBlocks,
		LoginPath:        system.LoginPath,
		Workloads:        workloads,
		WorkspaceTrust:   repocursortrust.New(),
		OnAgentRun: func(convID string) {
			if conversations != nil {
				conversations.OnAgentRun(convID)
			}
		},
	})
	// Quota reads plan usage without a prompt, so the raw runtime serves it;
	// every prompt path goes through the gate-wrapped runtime.
	agentRuntime := applocalmodel.Agent(agentRuntimeRaw, localGate)
	wsDir := filepath.Join(dir, "websearch")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		return nil, err
	}
	webSearch.UseAgents(agentRepo, agentRuntime, wsDir)

	personaRepo := repopersona.New(db)
	fusionRepo := repofusion.New(db)
	// Contacts resolve and quota channel turns inside the conversation app;
	// serve reuses the same instance for admission and the owner API.
	contactRepo := repocontact.New(db)
	contacts := appcontact.New(contactRepo, contactRepo, slog.Default())
	// The thread-search index decorates the conversation port every turn
	// writes through, so each persisted owner or assistant line queues its
	// embedding; reads keep the raw repository.
	threadSearch := appthreadsearch.New(convs, repothreadvector.New(db), mediaModels, func() bool {
		live := cfg
		if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
			return cfg.Search.Backfill
		}
		return live.Search.Backfill
	}, slog.Default())
	// The board index embeds each live ticket's title and description for
	// meaning search; serve runs its startup sweep and the board app calls
	// Reindex and Drop on committed writes.
	boardSearch := appboardsearch.New(repoboardvector.New(db), mediaModels, slog.Default())
	// The file meaning index refreshes lazily at query time under the
	// folder's consent; the search tool and the consent endpoints share it.
	fileSearch := appfilesearch.New(repofilevector.New(db), workspaceStore, repofiletree.NewLocal(), mediaModels, projectRepo, slog.Default())
	searchFiles.UseFileMeaning(fileSearch)
	boardRepo := repoboard.New(db)
	// The lifecycle hooks (ADR-0023): the owner's file in the storage root,
	// the plugins whose hooks the owner allowed (§9), and the Settings use
	// case over both.
	hookStore := repohook.New(dir)
	hooksApp := apphooks.New(hookStore, hookRunner, pluginApp)
	// The public model database a fusion lead's side notes fall back to
	// when neither the provider nor the agent declares a model's inputs.
	modelDBStore, err := repomodeldatabase.New(dir)
	if err != nil {
		return nil, fmt.Errorf("model database: %w", err)
	}
	modelDirectory := appmodeldirectory.New(appmodeldirectory.Deps{
		Store:   modelDBStore,
		Fetcher: servicemodelsdev.New("", nil),
	})
	conversations = appconversation.New(threadSearch.Watch(), providers, environments, cfg, repoconfig.NewLocal(), configPath, terminals, summaryTool,
		appconversation.WithAgents(agentRepo, agentRepo, agentRuntime),
		appconversation.WithUtilityWorkspace(wsDir),
		appconversation.WithSSHEnvironments(sshRooms.driver),
		appconversation.WithNetworkProbe(servicenetwork.NewProbe()),
		appconversation.WithProjects(projectRepo),
		appconversation.WithLocalGate(localGate),
		appconversation.WithPersonas(personaRepo),
		appconversation.WithLearnedBlocks(memory.LearnedBlocks),
		appconversation.WithFusions(fusionRepo),
		appconversation.WithModelInputs(modelDirectory.Resolve),
		appconversation.WithSkills(skillStore),
		appconversation.WithBoard(boardRepo),
		appconversation.WithMedia(mediaModels, cfg.Boss.WorkspaceDir),
		appconversation.WithCredentials(credentials),
		// Every linked chat's room works in its own folder under this root;
		// the settings file is read on use, so a change reaches the next turn.
		appconversation.WithChatWorkspaceRoot(func() (string, error) {
			live := cfg
			if err := live.Load(repoconfig.NewLocal(), configPath); err != nil {
				return "", err
			}
			return live.Chats.WorkspaceDir()
		}),
		appconversation.WithToolOutputs(toolOutputs),
		appconversation.WithChannelLinks(repochannel.New(db)),
		appconversation.WithUploads(uploads, picks),
		appconversation.WithInputs(repoinputqueue.New(db)),
		appconversation.WithContacts(contacts),
		appconversation.WithMessageFeedbacks(feedbackRepo),
		appconversation.WithModelCalls(calls),
		appconversation.WithSkillBuildOutcomes(reposkill.NewSkillBuildOutcomes(db)),
		appconversation.WithHooks(hooksApp, hookRunner, dir))
	conversations.UseMediaDescriptions(descriptions)
	// The review and builder rooms' turns may use exactly their own
	// surfaces; every other room stays unbound. skill_manage is
	// allowlist-only, so naming the room here is also what makes the tool
	// reachable at all. A builder room loses exec where the host cannot
	// sandbox it.
	conversations.UseToolAllowlist(roomToolAllowlister(func() bool { return builderExec(auth).Available }))
	// A review room's turns run under the pass's compaction budget — the
	// same rooms the allowlist names, resolved live so a Settings change
	// lands on the next pass without a restart.
	conversations.UseTurnLimits(reviewTurnLimiter(func() (config.Config, error) {
		var c config.Config
		err := c.Load(repoconfig.NewLocal(), configPath)
		return c, err
	}))
	skillPasses := appskill.NewReviewPasses()
	eng = &engine{
		conversations: conversations,
		contacts:      contacts,
		decision:      decision,
		localGate:     localGate,
		calls:         calls,
		telemetry: apptelemetry.New(apptelemetry.Options{
			Calls: calls, Convs: convs, Logs: logger, Ring: serverLogRing,
			StorageDir: dir, Version: version,
			Costs:     calls,
			Providers: providers,
			// The price list is OpenRouter's public catalog read without a
			// key — the same ListModels every provider refresh uses, on a
			// throwaway provider that names the endpoint.
			Prices: func(ctx context.Context) ([]dservice.CatalogModel, error) {
				p, err := aggregate.NewProvider("openrouter-prices", "OpenRouter", "https://openrouter.ai/api/v1", enum.StyleCompletion)
				if err != nil {
					return nil, err
				}
				return textcatalog.New(nil).ListModels(ctx, &p, "", "")
			},
		}),
		profile:        profileApp,
		profileStore:   profiles,
		convs:          convs,
		projects:       appproject.New(projectRepo, workspaceStore, conversations),
		projectRepo:    projectRepo,
		projectStore:   projectRepo,
		providers:      providers,
		personas:       apppersona.New(personaRepo, agentRepo),
		personaRepo:    personaRepo,
		hooks:          hooksApp,
		fusions:        appfusion.New(fusionRepo, providers),
		fusionRepo:     fusionRepo,
		modelDirectory: modelDirectory,
		agents: appagent.New(agentRepo, agentRuntime,
			serviceagent.Detector{Run: serviceplanusage.RunCommand, RunOutput: serviceplanusage.RunCommandOutput, LoginPath: system.LoginPath}, slog.Default(),
			appagent.WithUpdates(repoagentinstall.NPM{},
				serviceagentupdate.NewNPM(&http.Client{Timeout: 15 * time.Second},
					"https://registry.npmjs.org", serviceplanusage.RunCommand, system.LoginPath))),
		agentRuntime:    agentRuntime,
		agentQuota:      agentRuntimeRaw,
		auth:            auth,
		db:              db,
		storageDir:      dir,
		uploads:         uploads,
		picks:           picks,
		logger:          logger,
		tools:           tools,
		toolOutputs:     toolOutputs,
		workloads:       workloads,
		terminals:       terminals,
		mediaTools:      mediaTools,
		mcpTools:        mcpTools,
		planEvents:      planEvents,
		agentRepo:       agentRepo,
		providerRepo:    providers,
		agentCatalog:    agentRepo,
		contactRepo:     contactRepo,
		pluginRepo:      pluginFiles,
		mcpServerRepo:   mcpServerRepo,
		settings:        settings,
		skills:          skillStore,
		skillResources:  skillStore,
		skillWriter:     skillWriter,
		skillPasses:     skillPasses,
		skillResets:     skillDeletes,
		skillDeletions:  skillDeletes,
		skillLibrary:    appskill.NewLibraryWrites(skillDeletes),
		skillLocal:      skillStore,
		skillProposals:  skillProposals,
		skillOwnership:  skillOwnership,
		skillDecisions:  skillDecisions,
		ssh:             sshRooms,
		buildGate:       &appskill.BuildGate{},
		memory:          memory,
		memoryRepo:      memoryRepo,
		memoryProposals: memoryProposals,
		learnedRepo:     learnedRepo,
		threadSearch:    threadSearch,
		boardSearch:     boardSearch,
		fileSearch:      fileSearch,
		boardRepo:       boardRepo,
		boardFiles:      boardFiles,
		webSearch:       webSearch,
		plugins:         pluginApp,
		media:           mediaModels,
		offline:         offline,
		computer:        computerApp,
		configStore:     repoconfig.NewLocal(),
		configPath:      configPath,
	}
	// A confined room's turns run under its scope: the resolver binds the
	// room's access rules, builder marker, and exec sandbox scope before
	// the turn cuts its tool surface — a skill builder room (#318) or a
	// sandboxed automation's marked room (#395). Every other room resolves
	// nothing.
	conversations.UseRoomScope(eng.roomScope)
	// skill_manage is the review pass's only write tool. It is registered
	// in the shared catalog but exists only inside a bound tool allowlist —
	// the review room's resolver above is what names it, so no other room's
	// turns offer or run it. Every call it takes becomes a validated
	// proposal applied through the same lifecycle an accepted suggestion
	// uses; the tool itself never writes a file. The learned-skill budget is read
	// live on every call, so a Settings change reaches the next manage call
	// without a restart.
	skillManage, err := toolskill.NewSkillManageTool(func(ctx context.Context, in toolskill.ManageRequest) (toolskill.ManageResponse, error) {
		res, err := appskill.Manage(ctx, appskill.ManageDeps{
			Convs:     convs,
			Passes:    skillPasses,
			Catalog:   skillStore,
			Proposals: eng.skillProposals,
			Ownership: eng.skillOwnership,
			Decisions: eng.skillDecisions,
			Writer:    skillWriter,
			Budget:    eng.skillCatalogBudget(),
			Folders:   appskill.FolderSources{Conversations: convs, Projects: projectRepo, Fallback: home},
			Library:   eng.skillLibrary,
			Deletions: skillDeletes,
			Builds:    reposkill.NewSkillBuildOutcomes(db),
			Log:       slog.Default(),
		}, appskill.ManageInput{
			Action:      in.Action,
			Kind:        in.Kind,
			Name:        in.Name,
			Description: in.Description,
			Body:        in.Body,
			OldString:   in.OldString,
			NewString:   in.NewString,
			FilePath:    in.FilePath,
			FileContent: in.FileContent,
			Files:       in.Files,
			Sources:     in.Sources,
			Genre:       in.Genre,
			Evidence: appskill.Citation{
				Kind: in.Evidence.Kind, Quote: in.Evidence.Quote, Call: in.Evidence.Call,
				Tool: in.Evidence.Tool, Turns: in.Evidence.Turns,
				Skill: in.Evidence.Skill,
			},
			Reason:    in.Reason,
			Workspace: dservice.HostFolder(ctx),
			Now:       time.Now(),
		})
		if err != nil {
			return toolskill.ManageResponse{}, err
		}
		out := toolskill.ManageResponse{
			Applied: res.Applied, ChangeID: res.ChangeID, Digest: res.Digest, Notes: res.Notes,
		}
		for _, v := range res.Violations {
			out.Violations = append(out.Violations, toolskill.ManageViolation{Rule: string(v.Rule), Message: v.Message})
		}
		return out, nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	eng.tools["skill_manage"] = skillManage
	// skill_nominate is the review pass's hand-off to the skill builder
	// (#318): the same allowlist-only reach as skill_manage — only a bound
	// review room's turns offer or run it. Every call proves its evidence
	// against the pass's facts exactly as skill_manage does, then starts a
	// builder room through the same BuildDeps the HTTP route uses, bounded
	// by the one-at-a-time gate and the rolling daily nomination cap.
	skillNominate, err := toolskill.NewSkillNominateTool(func(ctx context.Context, topic, brief string, ev toolskill.ManageEvidence) (string, error) {
		return appskill.Nominate(ctx, appskill.NominateDeps{
			Build: eng.buildDeps(),
			Manage: appskill.ManageDeps{
				Convs:  convs,
				Passes: skillPasses,
			},
			Limit:  eng.nominationLimit,
			Recent: eng.nominationRecent,
		}, appskill.NominateInput{
			Topic: topic,
			Brief: brief,
			Evidence: appskill.Citation{
				Kind: ev.Kind, Quote: ev.Quote, Call: ev.Call,
				Tool: ev.Tool, Turns: ev.Turns,
			},
			Now: time.Now(),
		})
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	eng.tools["skill_nominate"] = skillNominate
	eng.backupSource = repobackup.NewSource(repobackup.SourceConfig{
		StorageDir: dir, ConfigPath: configPath,
		BrowserDir: browserProfileDir(cfg.Browser.Dir, dir), Rooms: convs,
		// Partial backups export the DB-backed domains through the same
		// repository ports the rest of the app reads them with.
		Domains: &repobackup.DomainSources{
			Projects:        projectRepo,
			Automations:     repoautomation.New(db),
			MCPServers:      mcpServerRepo,
			ChannelSettings: repochannel.New(db),
			Memories:        memoryRepo,
		},
	})
	// A session the agent opted in to report ends here: its exit becomes a record
	// the room reads, and — while idle and under the cap — a turn that reads it.
	terminals.OnExit(conversations.OnCompletion)
	// An exit a tool result already returned is read there, so its record is
	// acknowledged and the room is not woken to repeat it.
	terminals.OnRead(conversations.AcknowledgeCompletions)
	return eng, nil
}

// localEnvironment bundles the host-machine driver: the workspace repo,
// provider adapters, and tools all default to the delivery's workspace
// root, so a room with no bound workspace runs there.
func localEnvironment(root string, workspaceStore drepo.Workspace, services map[enum.Style]dservice.TextModelService, tools map[string]dservice.Tool, extra appjob.ToolSource) appjob.EnvironmentBundle {
	return appjob.EnvironmentBundle{
		WorkspaceStore: workspaceStore,
		DefaultRoot:    root,
		Services:       services,
		Tools:          tools,
		Extra:          extra,
	}
}

// fileMigrationSteps is every store's file steps as one sequence.
func fileMigrationSteps() []repofilemigration.Step {
	steps := append(repoconversation.FileMigrationSteps(), repoleaderboard.FileMigrationSteps()...)
	steps = append(steps, repoplugin.FileMigrationSteps()...)
	sort.Slice(steps, func(i, j int) bool { return steps[i].Version < steps[j].Version })
	return steps
}

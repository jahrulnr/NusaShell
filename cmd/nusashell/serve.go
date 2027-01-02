package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	appboss "github.com/jahrulnr/nusashell/application/boss"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	appautomation "github.com/jahrulnr/nusashell/application/automation"
	appbackup "github.com/jahrulnr/nusashell/application/backup"
	appboard "github.com/jahrulnr/nusashell/application/board"
	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	appchannel "github.com/jahrulnr/nusashell/application/channel"
	appcombo "github.com/jahrulnr/nusashell/application/combo"
	appcomputer "github.com/jahrulnr/nusashell/application/computer"
	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appdocker "github.com/jahrulnr/nusashell/application/docker"
	appenhance "github.com/jahrulnr/nusashell/application/enhance"
	appfilemanager "github.com/jahrulnr/nusashell/application/filemanager"
	appgit "github.com/jahrulnr/nusashell/application/git"
	appguard "github.com/jahrulnr/nusashell/application/guard"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appleaderboard "github.com/jahrulnr/nusashell/application/leaderboard"
	appllama "github.com/jahrulnr/nusashell/application/llama"
	appmcp "github.com/jahrulnr/nusashell/application/mcp"
	appmedia "github.com/jahrulnr/nusashell/application/media"
	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appnotify "github.com/jahrulnr/nusashell/application/notify"
	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	apprestore "github.com/jahrulnr/nusashell/application/restore"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	appupdate "github.com/jahrulnr/nusashell/application/update"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	httpboard "github.com/jahrulnr/nusashell/infrastructure/delivery/http/board"
	httpdesktop "github.com/jahrulnr/nusashell/infrastructure/delivery/http/desktop"
	httpdocument "github.com/jahrulnr/nusashell/infrastructure/delivery/http/document"
	httpgit "github.com/jahrulnr/nusashell/infrastructure/delivery/http/git"
	httpmcp "github.com/jahrulnr/nusashell/infrastructure/delivery/http/mcp"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	wsdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoappicon "github.com/jahrulnr/nusashell/infrastructure/repository/appicon"
	repoapprovalrule "github.com/jahrulnr/nusashell/infrastructure/repository/approvalrule"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
	repobrowserdocument "github.com/jahrulnr/nusashell/infrastructure/repository/browserdocument"
	repobrowserhistory "github.com/jahrulnr/nusashell/infrastructure/repository/browserhistory"
	repobrowserlogin "github.com/jahrulnr/nusashell/infrastructure/repository/browserlogin"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	repocodeworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/codeworkspace"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	repoterminalhistory "github.com/jahrulnr/nusashell/infrastructure/repository/terminalhistory"
	repothreadview "github.com/jahrulnr/nusashell/infrastructure/repository/threadview"
	servicebenchmark "github.com/jahrulnr/nusashell/infrastructure/service/benchmark"
	servicebrowser "github.com/jahrulnr/nusashell/infrastructure/service/browser"
	svcnative "github.com/jahrulnr/nusashell/infrastructure/service/browser/native"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
	"github.com/jahrulnr/nusashell/infrastructure/service/channel/telegram"
	"github.com/jahrulnr/nusashell/infrastructure/service/channel/whatsapp"
	gitlocal "github.com/jahrulnr/nusashell/infrastructure/service/git"
	servicenetwork "github.com/jahrulnr/nusashell/infrastructure/service/network"
	"github.com/jahrulnr/nusashell/infrastructure/service/notify"
	serviceruntime "github.com/jahrulnr/nusashell/infrastructure/service/runtime"
	"github.com/jahrulnr/nusashell/infrastructure/service/shell"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/service/watch"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/desktopkey"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
	"github.com/jahrulnr/nusashell/migration"
	"github.com/jahrulnr/nusashell/web"
)

const serveUsage = `Usage: ` + admin.CLIName + ` serve [--port N] [--open]
       ` + admin.CLIName + ` serve install|start|stop|status|shortcut

Local WebUI — embedded browser UI, HTTP API, and WebSocket turn channel.
Binds server.bind (127.0.0.1 by default) on server.port. A login is
required when the server is reachable beyond this machine (server.auth).
install/start/stop/status manage the host service that runs this same
binary; ` + admin.CLIName + ` uninstall removes it. shortcut syncs the
NusaShell launcher entry: Desktop when it is installed, the WebUI otherwise.

Flags:
  --port N   port for this process (1..65535)
`

// serve hosts the WebUI — embedded browser UI, HTTP API, and the
// WebSocket turn channel — on 127.0.0.1. The port and accepted HTTP
// hostnames come from server settings; --port can override the configured
// port for one process invocation.
func serve(args []string, svc system.Service) (serveErr error) {
	if serveHelpRequested(args) {
		fmt.Print(serveUsage)
		return nil
	}
	cfg, configPath, err := admin.LoadConfig(true)
	if err != nil {
		return err
	}
	// A confirmed restore leaves pending.json in the staging area: this
	// boot swaps the storage root under the exclusive lease before the
	// shared server lease is taken. A failed apply is recorded and
	// serve continues — it never refuses over a restore.
	if reporestore.PendingExists(cfg.Storage.Dir) {
		cfg, configPath, err = applyPendingRestore(cfg, configPath, version, slog.Default())
		if err != nil {
			return err
		}
	}
	// The server's own log goes to stderr and to a daily file under the
	// storage dir — rotated at local midnight and kept seven days — so a
	// Windows install whose launcher discards stderr still keeps its log,
	// and any later look back can read it. Installed before the lease so
	// a refused second process records why it stopped.
	serveOut := io.Writer(os.Stderr)
	if logFile, logErr := serverlog.OpenDailyFile(filepath.Join(cfg.Storage.Dir, "logs"), serverlog.DefaultKeepDays, nil); logErr != nil {
		slog.Warn("server log file unavailable; logging to stderr only", "error", logErr)
	} else {
		serveOut = fanoutWriter{os.Stderr, logFile}
		configureServerLog(serveOut)
		defer func() {
			if serveErr != nil {
				slog.Error("serve failed", "error", serveErr)
			}
			configureServerLog(os.Stderr)
			if closeErr := logFile.Close(); serveErr == nil {
				serveErr = closeErr
			}
		}()
	}
	lease, err := admin.AcquireStorageLease(&cfg, storagelease.RoleServer)
	if err != nil {
		return err
	}
	// Panic reporting starts once the storage is ours: recovered panics
	// append to panic.log beside the daily server log, and the runtime's
	// own crash output lands there too. A failure only costs the file —
	// stderr and the server log still carry every panic.
	if err := serverlog.OpenPanicFile(filepath.Join(cfg.Storage.Dir, "logs")); err != nil {
		slog.Warn("panic log unavailable; crashes reach stderr only", "error", err)
	}
	// Deferred before OpenBootAfterLease so the secret store and every later
	// storage handle close before the lease is released.
	defer func() {
		if closeErr := lease.Close(); serveErr == nil {
			serveErr = closeErr
		}
	}()
	b, err := admin.OpenBootAfterLease(cfg, configPath)
	if err != nil {
		return err
	}
	// Deferred before EnsureConfig so a config failure still closes the
	// secret store.
	defer func() {
		if closeErr := b.Close(); serveErr == nil {
			serveErr = closeErr
		}
	}()
	if err := admin.EnsureConfig(b.ConfigPath(), os.Stderr); err != nil {
		return err
	}
	port, open, err := serveFlags(args, b.Config().Server.Port)
	if err != nil {
		return err
	}
	// Ask before composing: a healthy server already owns the port, and
	// starting this process's browser manager first would reap the live
	// server's Chrome as an orphan. --open on a running WebUI only opens
	// the browser.
	srvCfg := b.Config().Server
	if open {
		if local := srvCfg.LocalAuthority(port); healthy(local) {
			openBrowser(openTargetURL(srvCfg, port))
			return nil
		}
	}
	// A WebUI room with no bound workspace runs its tools under the
	// owner's home — the same root the workspace picker opens on. The
	// process launch dir is not a workspace here: the systemd unit pins
	// it to the storage dir, and a manual serve cwd is incidental.
	fileTree := repofiletree.NewLocal()
	home, err := fileTree.HomeDir()
	if err != nil {
		return err
	}
	eng, err := compose(b.Config(), b.Secrets(), b.ConfigPath(), home, b.Providers())
	if err != nil {
		return err
	}
	// One close each: the barrier's storage phase runs them, and the defers
	// only cover an early return before the barrier exists.
	closeLogger := sync.OnceValue(func() error { return eng.logger.Close() })
	defer func() {
		if closeErr := closeLogger(); serveErr == nil {
			serveErr = closeErr
		}
	}()
	// Runs after the conversation app's shutdown below (defers unwind in
	// reverse), so no turn writes to a closed database.
	closeDB := sync.OnceValue(func() error { return eng.db.Close() })
	defer func() {
		if closeErr := closeDB(); serveErr == nil {
			serveErr = closeErr
		}
	}()
	// A server that needs a login and has no password gets a generated
	// one, shown once. `nusashell password` replaces it. A foreground
	// serve prints it on stdout — the terminal the owner reads; a
	// service manager may discard either stream (the Windows launcher
	// does), so the managed route keeps it on stderr where journals
	// still capture it, and the generated marker is what `serve status`
	// reports for recovery.
	pwOut := os.Stdout
	if os.Getenv(admin.EnvManaged) != "" {
		pwOut = os.Stderr
	}
	if generated, err := eng.auth.EnsurePassword(context.Background()); err != nil {
		return err
	} else if generated != "" {
		fmt.Fprintf(pwOut, "%s: login is required; generated owner password (shown once): %s\n", admin.CLIName, generated)
		fmt.Fprintf(pwOut, "%s: change it with `%s password`\n", admin.CLIName, admin.CLIName)
	}
	defer func() {
		// Registered before Listen/Serve so an early failure or a
		// shutdown error still retires the conversation workers.
		if shutdownErr := eng.conversations.Shutdown(context.Background()); serveErr == nil {
			serveErr = shutdownErr
		}
	}()

	// SIGHUP joins the set because closing the terminal is the most common way
	// a foreground run dies, and without it the process gets no shutdown at
	// all — no persisted turn, no killed children.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	gin.SetMode(gin.ReleaseMode)
	portText := strconv.Itoa(port)
	listenAuthority := net.JoinHostPort(srvCfg.Bind, portText)
	authorities := make([]string, 0, 2*len(srvCfg.Hosts))
	for _, host := range srvCfg.Hosts {
		authorities = append(authorities, net.JoinHostPort(host, portText))
		// A reverse proxy on the default port forwards the bare host.
		if srvCfg.Exposed() {
			authorities = append(authorities, host)
		}
	}
	// The hub's context ignores the signal — Hub.Shutdown owns turn
	// cancellation so terminal frames land before teardown, never on
	// signal arrival. Deferred so an early Serve failure still closes it.
	hub := wsconversation.NewHub(context.WithoutCancel(ctx), eng.conversations)
	eng.announceWrites(hub)
	hub.UseUploads(eng.conversations)
	// The queued notice names the worker's own queue depth, read when the
	// frame is emitted.
	hub.UseQueueDepth(eng.conversations.QueueDepth)
	// The queued frame's inputs field is the same projection the room DTO
	// carries — one read, two surfaces.
	hub.UseInputQueue(func(convID string) appconversation.InputQueueState {
		state, err := eng.conversations.InputQueueProjection(context.Background(), convID)
		if err != nil {
			return appconversation.InputQueueState{}
		}
		return state
	})
	hub.UseAgentRoom(eng.conversations.AgentRoom)
	eng.conversations.OnQueueChanged(hub.QueueChanged)
	hub.UsePlanEvents(eng.planEvents)
	// Offline speech install progress is a roomless broadcast — every
	// socket sees the same engine/model/verify frames.
	eng.offline.UseProgress(func(ev appmedia.OfflineInstallEvent) { hub.OfflineInstall(ev) })
	eng.computer.UseProgress(func(ev appcomputer.InstallEvent) { hub.ComputerInstall(ev) })
	planUsage := newPlanUsage(ctx, eng.agentRepo, eng.providerRepo, b.Providers(), eng.agentQuota, hub.PlanUsage)
	go planUsage.RefreshAll(ctx)
	go planUsage.WatchResets(ctx)
	hub.OnFinished(func(convID, _ string, _ valueobject.TurnOrigin, _ bool, _ error, _ valueobject.TurnFact) {
		info, err := eng.conversations.Info(ctx, convID)
		if err != nil {
			return
		}
		if info.Kind() == enum.RuntimeAgent {
			planUsage.AfterTurn(appplanusage.KindAgent, info.AgentID)
		} else if info.ProviderID != "" {
			planUsage.AfterTurn(appplanusage.KindProvider, info.ProviderID)
		}
	})
	eng.conversations.UseShells(shell.Local{})
	eng.conversations.UseContainerShells(func(id string) dservice.Shells { return containerShells{eng.docker, id} })
	eng.agents.UseShells(shell.Local{})
	// Owner terminals keep their command history per project under the
	// storage dir; a deleted project's history goes at the next start, so
	// Undo keeps it. Neither step may stop the server.
	termHist := repoterminalhistory.New(filepath.Join(eng.storageDir, "terminal"))
	eng.conversations.UseTerminalHistory(termHist)
	if projects, err := eng.projectRepo.List(context.Background()); err != nil {
		slog.Warn("could not list projects; terminal histories kept", "error", err)
	} else {
		keep := make(map[string]bool, len(projects))
		for _, p := range projects {
			keep[p.ID()] = true
		}
		if err := termHist.PruneProjects(keep); err != nil {
			slog.Warn("could not prune terminal histories", "error", err)
		}
	}
	eng.conversations.UseThreadViews(repothreadview.New(eng.db))
	defer hub.Shutdown()
	// Chat channels run their turns through the hub, so the web sees them
	// live. They stop before the hub does (defers unwind in reverse).
	// Settings read on use (model roles, notifications) come from the file
	// each time, so a change in Settings applies without a restart.
	configStore := repoconfig.NewLocal()
	liveConfig := func() (config.Config, error) {
		var c config.Config
		err := c.Load(configStore, b.ConfigPath())
		return c, err
	}
	// Local models: one llama.cpp server for every model on this computer.
	// It starts once the listener is up, below.
	llama := newLlama(eng, b.Providers(), liveConfig)
	llama.UseEvents(func(ev appllama.Event) { hub.LlamaUpdate(ev) })
	eng.llamaSettings = llama.SettingsChanged
	eng.localGate.UseReady(func(ctx context.Context, provider string) error {
		if provider != dservice.LlamaProviderID {
			return nil
		}
		return llama.Ready(ctx)
	})
	stopLlama := sync.OnceFunc(llama.Shutdown)
	defer stopLlama()
	eng.docker.app.UseEvents(
		func(id string) { hub.ResourceChanged(wsconversation.ResourceChange{Kind: "docker-container", ID: id}) },
		func(job appdocker.Job) { hub.DockerUpdate(job) })
	stopDocker := sync.OnceFunc(eng.docker.app.Shutdown)
	defer stopDocker()
	channelRepo := repochannel.New(eng.db)
	// eng.contacts is composed in wire.go beside the conversation app it
	// serves; channels admit through it and jobs re-resolve through it.
	chats := appchannel.New(channelRepo, channelRepo, eng.uploads, eng.projectRepo, eng.conversations, hub, appchannel.ConfiguredCatalog{
		Agents: eng.agents, Providers: b.Providers(), Combos: eng.comboCatalog.Names,
		Preferred: func() appchannel.Runtime {
			c, err := liveConfig()
			if err != nil {
				return appchannel.Runtime{}
			}
			r := c.Models.Chat
			return appchannel.Runtime{Kind: r.Kind(), AgentID: r.Agent, ProviderID: r.Provider, ModelID: r.Model, Effort: r.Effort}
		},
	}, slog.Default())
	chats.UseContacts(eng.contacts)
	// Every linked chat's room keeps its own folder under chats.workspace.
	// The root is read from the file on use, so a Settings change applies to
	// the next chat turn.
	chats.UseChatWorkspace(func() (string, error) {
		c, err := liveConfig()
		if err != nil {
			return "", err
		}
		return c.Chats.WorkspaceDir()
	})
	// chats.telegram.api_base, chats.whatsapp.endpoint and
	// chats.whatsapp.root_key are process settings for development against a
	// fake server (FakeChannels): read once here at startup, never shown in
	// Settings. Empty means the real services.
	chatsCfg := b.Config().Chats
	if chatsCfg.Telegram.APIBase != "" {
		slog.Warn("Telegram is redirected", "api_base", chatsCfg.Telegram.APIBase)
	}
	chats.Register(telegram.New(channelRepo, b.Secrets(), chatsCfg.Telegram.APIBase, slog.Default()))
	chatIndex := repochatindex.New(eng.db)
	chats.UseChatIndex(chatIndex)
	var waFake whatsapp.FakeServer
	if chatsCfg.WhatsApp.Endpoint != "" {
		key, err := chatsCfg.WhatsApp.RootKeyBytes()
		if err != nil {
			return err
		}
		waFake = whatsapp.FakeServer{Addr: chatsCfg.WhatsApp.Endpoint, RootKey: key}
	}
	chats.Register(whatsapp.New(filepath.Join(eng.storageDir, "whatsapp.db"), admin.ProductName, channelRepo, chatIndex, waFake, slog.Default()))
	// The contacts directory reads what the registered channels can list and
	// what the chat archive has seen (ADR-0015 §1). It is a read model:
	// discovery never creates or enables a record.
	eng.contacts.UseDirectory(chats)
	eng.contacts.UseArchive(chatIndex)
	hub.OnFinished(chats.TurnFinished)
	eng.conversations.UseChannelProgress(chats.Progress)
	eng.conversations.UseChannelRefused(chats.Refused)
	// The utility model names a thread after its first turn — an agent
	// (with an optional model pick) or a provider and model.
	eng.conversations.UseUtility(func() appconversation.UtilityRole {
		c, err := liveConfig()
		if err != nil || !c.Models.Utility.Assigned() {
			return appconversation.UtilityRole{}
		}
		role := appconversation.UtilityRole{
			Agent:      c.Models.Utility.Agent,
			AgentModel: c.Models.Utility.Model,
			Model:      c.Models.Utility.Model,
		}
		if role.Agent == "" {
			role.Provider = c.Models.Utility.Provider
		}
		return role
	})
	// The guard (ADR-0015 §4) is a decision model on OpenRouter's
	// Decisions API; it reads its model from live config on every check,
	// like the utility model above. The audit's change rows read the same
	// live answer for their guard_assigned flag, so the flag can never
	// disagree with what the guard saw.
	guardModel := func() (string, string) {
		c, err := liveConfig()
		if err != nil || !c.Models.Guard.Assigned() {
			return "", ""
		}
		return c.Models.Guard.Provider, c.Models.Guard.Model
	}
	eng.guard = appguard.New(repoguard.New(eng.db), eng.providerRepo, eng.decision, eng.calls, b.Providers(), eng.localGate, guardModel, slog.Default())
	eng.conversations.UseGuard(eng.guard)
	// Guard change rows label a contact scope with the contact's current
	// name, read live like the guard_assigned flag.
	eng.guard.SetContactNames(eng.contacts)
	eng.contacts.UseGuardAssigned(func() bool {
		p, m := guardModel()
		return p != "" && m != ""
	})
	// After a compaction the utility model reads what the owner said in
	// the sealed part and suggests memories for Settings → Memory. It runs
	// beside the turn and never fails it.
	eng.memory.UseGenerator(eng.conversations.RunText)
	eng.conversations.OnCompacted(func(convID string, sealed []entity.Message) {
		go func() {
			// The memory task's own time limit bounds the model call.
			memCtx := context.WithoutCancel(ctx)
			if n, err := eng.memory.Consolidate(memCtx, convID, sealed); err != nil {
				slog.Warn("could not read a compacted thread for memories", "conversation", convID, "err", err)
			} else if n > 0 {
				slog.Info("suggested memories", "conversation", convID, "count", n)
			}
		}()
	})
	hub.OnFinished(func(convID, kind string, _ valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
		if kind != "send" || err != nil {
			return
		}
		go func() {
			// The title task's own time limit bounds the model call.
			if err := eng.conversations.AutoTitle(context.WithoutCancel(ctx), convID); err != nil {
				slog.Warn("could not name the thread", "conversation", convID, "err", err)
			}
		}()
	})
	// The Skills page mounts in every mode.
	learned := eng.skillSurface()
	eng.conversations.OnDeleted(chats.ForgetRoom)
	// A deleted thread takes its own memories with it; a deleted project's
	// are archived, since deleting a project can be undone.
	eng.conversations.OnDeleted(func(convID string) {
		if err := eng.memory.ForgetThread(context.Background(), convID); err != nil {
			slog.Warn("could not drop a deleted thread's memories", "conversation", convID, "err", err)
		}
	})
	eng.projects.OnDeleted(func(ctx context.Context, projectID string) {
		if err := eng.memory.ForgetProject(context.WithoutCancel(ctx), projectID); err != nil {
			slog.Warn("could not archive a deleted project's memories", "project", projectID, "err", err)
		}
	})
	eng.projects.OnRestored(func(ctx context.Context, projectID string) {
		if err := eng.memory.RestoreProject(context.WithoutCancel(ctx), projectID); err != nil {
			slog.Warn("could not restore a project's memories", "project", projectID, "err", err)
		}
	})
	// Forgotten memories are restorable for 30 days, then purged: at
	// start and daily after.
	go func() {
		for {
			if n, err := eng.memory.Purge(ctx); err != nil {
				slog.Warn("could not purge forgotten memories", "err", err)
			} else if n > 0 {
				slog.Info("purged forgotten memories", "count", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(24 * time.Hour):
			}
		}
	}()
	// The nightly memory pass reads the owner's reply ratings for memory
	// suggestions: checked at start and every minute, the pass's own
	// state row decides once a day is enough.
	go func() {
		for {
			due, err := eng.memory.MaintenanceDue(ctx, time.Now())
			switch {
			case err != nil:
				slog.Warn("could not read the memory pass schedule", "err", err)
			case due:
				if err := eng.memory.RunMaintenance(ctx, time.Now()); err != nil && !errors.Is(err, appmemory.ErrMaintenanceRunning) {
					slog.Warn("could not run the memory pass", "err", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	eng.conversations.OnChanged(hub.RoomChanged)
	eng.conversations.OnDeleted(func(convID string) {
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "conversation", ID: convID, Deleted: true})
	})
	b.Providers().OnChange(hub.ProvidersChanged)
	// A provider's catalog marks the model new threads start on, read from the
	// live models.threads role on each request.
	b.Providers().UseThreadDefault(func() (string, string, error) {
		c, err := liveConfig()
		if err != nil {
			return "", "", err
		}
		return c.Models.Threads.Provider, c.Models.Threads.Model, nil
	})
	// Model catalogs refresh on an hourly cadence, first pass at boot —
	// newly advertised ids merge into provider records so the WebUI picker
	// sees them without a manual import. Outcomes land in the diagnostic
	// log; the loop dies with the signal context on shutdown. The hook is
	// wired before the first pass so a boot-time merge is broadcast too.
	go b.Providers().StartAutoImport(ctx, time.Hour, func(r appprovider.AutoImportResult) {
		eng.logger.Append(context.Background(), "provider.autoimport", r)
	})
	// A command runs only in an idle room: the hub is the one place that knows
	// whether a transport turn is live, so commands read it from there.
	// A queued turn still has an audience — its room. The hub journals it like a
	// turn a socket admitted, so a relay-driven room is watchable instead of
	// looking idle behind "N waiting to run".
	eng.conversations.UseTurnSurface(hub)
	eng.conversations.UseLiveTurns(func(convID string) bool {
		_, _, live := hub.ActiveTurn(convID)
		return live
	})
	// A journaled turn's execution belongs to the room's worker, so the hub
	// reaches it through the application — one direction, never back. Cancel
	// is honest: true only when a live worker took the interruption.
	hub.UseJobControl(
		func(convID string) bool {
			return eng.conversations.Cancel(context.Background(), convID) == nil
		},
		func(convID, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool, error) {
			return eng.conversations.AcceptSteer(context.Background(), convID, turnID, in)
		},
		func(convID, turnID, inputID string) error {
			return eng.conversations.RecallInput(convID, turnID, inputID)
		},
	)
	// Every steering acknowledgement consults the durable record's
	// authoritative status — the ack linearizes on it, outside the hub's
	// lock (ADR-0006 §1). A composition without an input queue answers
	// none and keeps the mailbox receipt as the whole verdict.
	hub.UseSteerInputState(eng.conversations.SteerInputState)
	// Exec sessions have no time limit, so one that outlived a crashed server
	// would run unseen for good. They end here, before any turn starts; their
	// rooms hear it below, once each room's continuation is settled.
	cutSessions, err := eng.terminals.EndLeftovers(ctx)
	if err != nil {
		return fmt.Errorf("leftover exec sessions: %w", err)
	}
	// Rooms an interruption left behind find their continuation here —
	// the sweep evaluates each stored interruption once, under the same
	// predicate the idle path runs (ADR-0005 decision 6). It also
	// materializes pending reply journals before anything reads history;
	// a failure must stop boot rather than serve over unreconciled rooms.
	if err := eng.conversations.ContinueSweep(ctx); err != nil {
		return fmt.Errorf("continue sweep: %w", err)
	}
	// Durable owner inputs an interrupted run left behind drain here —
	// tombstones pruned, orphaned claims recovered, each room's waiting
	// head offered under the same idle discipline (ADR-0006 §3).
	eng.conversations.InputSweep(ctx)
	eng.terminals.SettleCut(ctx, cutSessions)
	// Completions a stop parked before their batch timer fired find their
	// wake here — offered through the same broker path a live arrival
	// takes, so every room gate still decides what spends a turn.
	if err := eng.conversations.CompletionSweep(ctx); err != nil {
		return fmt.Errorf("completion sweep: %w", err)
	}
	// Threads work with each other and drive a browser through two
	// built-in MCP servers. The model runtime reaches them over an
	// in-process connection; agents start this binary as a relay that
	// calls back here with the thread's token.
	profileDir := browserProfileDir(b.Config().Browser.Dir, eng.storageDir)
	if strings.TrimSpace(b.Config().Browser.Dir) == "" {
		var moved bool
		if profileDir, moved = servicebrowser.ProfileRoot(profileDir); moved {
			slog.Info("browser profiles are kept outside the data folder, whose filesystem cannot hold the symlink Chrome's lock needs",
				"dir", profileDir)
		}
	}
	profileSettings := repobrowserprofile.New(profileDir)
	profileSettings.OnChange(func(name string, deleted bool) {
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "browser-profile", ID: name, Deleted: deleted})
	})
	browserMgr := servicebrowser.New(servicebrowser.Options{
		ExecPath: b.Config().Browser.Exec, InstallDir: filepath.Join(eng.storageDir, "chrome"),
		ProfileDir: profileDir, Idle: 30 * time.Minute, Settings: profileSettings, Log: slog.Default(),
	})
	if offer := browserMgr.InstallOffer(); offer.Missing {
		slog.Warn("no Chrome or Chromium found; threads cannot use a browser until one is installed",
			"hint", "Settings → Tools, or `nusashell browser install`")
	}
	// Chrome starts on the first browser tool call, never at boot. A measured
	// idle instance used to hold 148 MiB cgroup / 113 MiB PSS across 13 Chrome
	// processes for a browser nobody opened; the cold start it bought is
	// 208 ms–1.95 s, paid once, by the thread that asked. On a machine that has
	// already lost a session to memory pressure that trade is not close.
	var chatBrowser *servicebrowser.Manager
	var chatProxy *servicenetwork.PublicProxy
	stopBrowser := sync.OnceFunc(func() {
		var wg sync.WaitGroup
		wg.Go(func() { ; browserMgr.Shutdown() })
		if chatBrowser != nil {
			wg.Go(func() { ; chatBrowser.Shutdown() })
		}
		wg.Wait()
		if chatProxy != nil {
			chatProxy.Close()
		}
	})
	defer stopBrowser()
	// [[env:NAME]] in typed text resolves against the thread's agent's
	// saved environment; a model thread has none.
	loginRepo := repobrowserlogin.New(eng.db, b.Secrets())
	loginRepo.OnChange(func(id string, deleted bool) {
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "browser-login", ID: id, Deleted: deleted})
	})
	browsers := appbrowser.New(browserMgr, func(ctx context.Context, convID string) (map[string]string, error) {
		info, err := eng.conversations.Info(ctx, convID)
		if err != nil || !info.Kind().ReadsAgentLaunchEnvironment() {
			return nil, err
		}
		a, err := eng.agentRepo.Load(ctx, info.AgentID)
		if err != nil {
			return nil, err
		}
		return a.Env(), nil
	}, loginRepo, profileSettings)
	defer browsers.StopNative()
	// The desktop shell registers its private browser bridge as a lease;
	// while one is live every room's browser calls route to it.
	browsers.UseNativeConnector(func(ctx context.Context, endpoint, token string) (dservice.NativeBrowser, func(), error) {
		c, err := svcnative.Connect(ctx, endpoint, token)
		if err != nil {
			return nil, nil, err
		}
		return c, c.Shutdown, nil
	})
	browsers.UseKeyEvents(servicebrowser.KeyEvents)
	browsers.UsePageScripts(appbrowser.PageScripts{
		Snapshot:          pagescript.Snapshot,
		ActionPoint:       pagescript.ActionPoint,
		Focus:             pagescript.Focus,
		Fill:              pagescript.Fill,
		Select:            pagescript.Select,
		WaitText:          pagescript.WaitText,
		Find:              pagescript.Find,
		SnapshotText:      pagescript.SnapshotText,
		ActionPointDecode: pagescript.ActionPointDecode,
		FocusDecode:       pagescript.FocusDecode,
		SelectDecode:      pagescript.SelectDecode,
		FillDecode:        pagescript.FillDecode,
		WaitTextDecode:    pagescript.WaitTextDecode,
		ConsoleTap:        servicebrowser.ConsoleTapJS,
		ConsoleRead:       servicebrowser.ConsoleRead,
		WSShim:            pagescript.WSShim,
		SecretPrep:        pagescript.SecretPrep,
		SecretFinish:      pagescript.SecretFinish,
		LoginTap:          servicebrowser.LoginTapJS,
		LoginDrain:        pagescript.LoginDrain,
		LoginLocate:       pagescript.LoginLocate,
		LoginFocus:        pagescript.LoginFocus,
		LoginCommit:       pagescript.LoginCommit,
		Annotate: appbrowser.AnnotateScripts{
			DescribeAt:       pagescript.AnnotateDescribeAt,
			Picker:           pagescript.AnnotatePicker,
			PickerOff:        pagescript.AnnotatePickerOff,
			PickerRead:       pagescript.AnnotatePickerRead,
			PickerClear:      pagescript.AnnotatePickClear,
			PickerResultRead: pagescript.AnnotatePickerResultRead,
			PageInfo:         pagescript.AnnotatePageInfo,
			MarkerPaint:      pagescript.AnnotateMarkerPaint,
			RegionPaint:      pagescript.AnnotateRegionPaint,
			MarkerRemove:     pagescript.AnnotateMarkerRemove,
			ChromeHide:       pagescript.AnnotateChromeHide,
			ChromeShow:       pagescript.AnnotateChromeShow,
		},
	})
	browsers.UseAnnotations(eng.uploads, eng.picks)
	browsers.UseInstaller(browserMgr)
	browsers.UseHistory(repobrowserhistory.New(eng.db))
	browsers.UseToolOutputs(eng.toolOutputs)
	// File browsing: every document capability is a d-<hex>.localhost
	// address on this loopback listener, bound before UseDocuments so the
	// capability URLs carry the port. A listen or store failure costs
	// file browsing only — threads keep their ordinary browser.
	var docSrv *http.Server
	var docHandler *httpdocument.Handler
	docLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		slog.Warn("file browsing is unavailable: its listener did not start", "err", err)
	} else {
		docPort := docLn.Addr().(*net.TCPAddr).Port
		var docs drepo.BrowserDocuments
		if store, serr := repobrowserdocument.New(eng.storageDir); serr != nil {
			slog.Warn("file browsing keeps no restart memory: the document store did not open", "err", serr)
		} else {
			docs = store
		}
		browsers.UseDocuments(documentFiles{conv: eng.conversations}, docs, docPort)
		docHandler = httpdocument.New(browsers, web.Assets)
		docSrv = &http.Server{Handler: serverlog.RecoverHTTP(docHandler)}
		go func() {
			if err := docSrv.Serve(docLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Warn("file browsing listener stopped", "err", err)
			}
		}()
	}
	// Contacts' chats drive a browser of their own: separate processes and
	// profiles beside the owner's, public addresses only, and none of the
	// owner's logins, secrets, history, or Desktop tabs wired in.
	if proxy, err := servicenetwork.StartPublicProxy(); err != nil {
		slog.Warn("contacts' chats have no browser: its proxy did not start", "err", err)
	} else {
		chatProxy = proxy
		chatBrowser = servicebrowser.New(servicebrowser.Options{
			ExecPath: b.Config().Browser.Exec, InstallDir: filepath.Join(eng.storageDir, "chrome"),
			ProfileDir: filepath.Clean(profileDir) + "-chats", Idle: 10 * time.Minute,
			Chats: &servicebrowser.ChatOptions{Proxy: proxy.URL(), MaxBrowsers: 4},
		})
		browsers.UseChats(appbrowser.New(chatBrowser, nil, nil, nil))
	}
	// The page watcher opens the local pages a thread's agent starts in
	// the thread's tab; the serve port is never one of them.
	browsers.UseAgentPages(appbrowser.AgentPageDeps{
		Ports:    system.NewPortListeners(),
		OwnPorts: []int{port},
		// Read on each watch so a Settings change applies without a
		// restart, like the other live settings above.
		Enabled: func() bool {
			c, err := liveConfig()
			return err == nil && c.Browser.AgentPages()
		},
	})
	control := appcontrol.New(context.WithoutCancel(ctx), eng.conversations, hub, eng.conversations, eng.conversations, eng.conversations, eng.uploads, eng.projectRepo, eng.projects, chats, eng.toolOutputs, slog.Default(), eng.agentCatalog, eng.personaRepo)
	control.UseFusions(eng.fusionRepo, eng.conversations)
	control.UseRetainedSides(eng.conversations.RetainedSide)
	control.UseSideCompletions(eng.conversations.OnCompletion, eng.conversations.AcknowledgeCompletions)
	// A spawn that names no runtime resolves from the live models.threads
	// role, read on each call like the board's owner route below.
	control.UseThreadDefault(func() (appcontrol.ThreadDefault, error) {
		c, err := liveConfig()
		if err != nil {
			return appcontrol.ThreadDefault{}, err
		}
		r := c.Models.Threads
		return appcontrol.ThreadDefault{Agent: r.Agent, Provider: r.Provider, Model: r.Model, Effort: r.Effort, Fusion: r.Fusion}, nil
	})
	control.UseThreadSearch(eng.threadSearch)
	go eng.threadSearch.Run(ctx)
	go eng.boardSearch.Run(ctx)
	control.OnRoomChanged(hub.RoomChanged)
	// The board needs the control app as its waker, so it is built here, and
	// everything that calls it is registered only once it exists: a hook or
	// goroutine registered earlier would read a nil board.
	boardApp := appboard.New(eng.boardRepo, eng.conversations, eng.boardFiles, control, appboard.Options{
		Log:      slog.Default(),
		Spawner:  control,
		Projects: eng.projectRepo,
		// A "new" assignee by the owner spawns on the live models.threads
		// role, read on each assignment so a Settings change applies
		// without a restart.
		ThreadRoute: func() (appboard.ThreadRoute, error) {
			c, err := liveConfig()
			if err != nil {
				return appboard.ThreadRoute{}, err
			}
			r := c.Models.Threads
			return appboard.ThreadRoute{Agent: r.Agent, Provider: r.Provider, Model: r.Model, Effort: r.Effort, Fusion: r.Fusion}, nil
		},
	})
	boardApp.UseBoardSearch(eng.boardSearch)
	boardApp.OnChange(hub.BoardChanged)
	boardApp.OnCommentChange(hub.BoardCommentChanged)
	defer boardApp.Close()
	// Source control reads the host's git through the place's own folders and
	// asks the utility model for commit messages; the board is not involved.
	gitApp := appgit.New(appgit.Options{Git: gitlocal.Local{}, Container: eng.docker.git, Installer: &gitlocal.Installer{}, Places: eng.conversations, Text: eng.conversations, Projects: eng.projectRepo, Log: slog.Default()})
	// Instruction rewrites ask the same utility model for one plain answer
	// and store nothing.
	enhanceApp := appenhance.New(eng.conversations)
	// The Files pane's actions protect the owner's home, the storage
	// dir, and the config dir — and only those roots; their children
	// stay reachable.
	fileManager := appfilemanager.New(fileTree,
		[]string{home, eng.storageDir, filepath.Dir(b.ConfigPath())}, runtime.GOOS, repocodeworkspace.Codec{})
	eng.conversations.OnDeleted(func(convID string) {
		if err := boardApp.ForgetThread(context.Background(), convID); err != nil {
			slog.Warn("could not forget a deleted thread's board state", "conversation", convID, "err", err)
		}
	})
	// A deleted project's board is hidden, not purged, since deleting a
	// project can be undone; it is purged 30 days later, at start and daily.
	eng.projects.OnDeleted(func(ctx context.Context, projectID string) {
		if err := boardApp.ProjectDeleted(context.WithoutCancel(ctx), projectID); err != nil {
			slog.Warn("could not mark a deleted project's board", "project", projectID, "err", err)
		}
	})
	eng.projects.OnRestored(func(ctx context.Context, projectID string) {
		if err := boardApp.ProjectRestored(context.WithoutCancel(ctx), projectID); err != nil {
			slog.Warn("could not restore a project's board", "project", projectID, "err", err)
		}
	})
	go func() {
		for {
			if err := boardApp.PurgeDeletedProjects(ctx, 30*24*time.Hour); err != nil {
				slog.Warn("could not purge deleted project boards", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(24 * time.Hour):
			}
		}
	}()
	hub.OnFinished(func(convID, _ string, origin valueobject.TurnOrigin, _ bool, err error, fact valueobject.TurnFact) {
		control.TurnEnded(convID, err)
		control.SideSettled(convID, origin, err, fact)
	})
	hub.OnEvent(control.SideEvent)
	// A tool that quotes a time writes it in this machine's zone: the owner
	// reads the report where the server runs, not in UTC.
	chatLoc := time.Local
	if l, lerr := time.LoadLocation(system.LocalTimezone()); lerr == nil {
		chatLoc = l
	}
	skillRuntime, err := appskill.NewRuntime(appskill.RuntimeDeps{Workspace: eng.conversations, Catalog: eng.skills, Resources: eng.skillResources, Python: reporuntime.SkillLauncher(filepath.Join(eng.storageDir, "runtimes"))})
	if err != nil {
		return err
	}
	var boss *appboss.App
	catalogs := []deliverymcp.Catalog{deliverymcp.Conversation(control), deliverymcp.Browser(browsers), deliverymcp.Memory(eng.memory), deliverymcp.Chat(chats, func(ctx context.Context, convID, text string, urgent bool) (int, error) {
		if boss == nil {
			return 0, errors.New("NusaBoss is not ready")
		}
		return boss.NotifyOwner(ctx, convID, text, urgent)
	}, chatLoc), deliverymcp.Board(boardApp, control.ReadAttachment), deliverymcp.Skill(skillRuntime), deliverymcp.Media(eng.mediaTools, eng.conversations.Workspace), deliverymcp.Fusion(control)}
	mcpPool := toolmcp.NewPool()
	closeMCPPool := sync.OnceFunc(func() { mcpPool.Close() })
	defer closeMCPPool()
	serverNames := builtinServerNames(catalogs)
	if err := registerBuiltinMCPTools(ctx, catalogs, mcpPool, eng.toolOutputs, eng.tools); err != nil {
		return err
	}
	// The owner's MCP servers: the model runtime connects to them in the
	// background, agents get them with the built-in ones in each session.
	mcpServers := appmcp.New(eng.mcpServerRepo, mcpRuntime{eng.mcpTools}, slog.Default(), func(ctx context.Context) ([]aggregate.MCPServer, error) {
		servers, err := eng.plugins.MCPServers(ctx)
		if err != nil {
			return nil, err
		}
		extra, err := eng.computer.Contributed(ctx)
		if err != nil {
			return nil, err
		}
		return append(servers, extra...), nil
	})
	// Joined after the built-in names and the provider tools were taken from
	// the catalogs: owner agent sessions alone get it, in UseMCPServers.
	catalogs = append(catalogs, deliverymcp.OwnerMCP(mcpServers))
	eng.computer.UseReload(mcpServers.Reload)
	eng.plugins.UseServersChanged(mcpServers.Reload)
	closeMCPTools := sync.OnceFunc(func() { eng.mcpTools.Close() })
	defer closeMCPTools()
	go mcpServers.Reload(context.WithoutCancel(ctx))
	go mcpServers.Watch(ctx, 30*time.Second)
	grants := deliverymcp.NewGrants()
	local := srvCfg.LocalAuthority(port)
	launch := deliverymcp.Launch{URL: "http://" + local, Grants: grants, Servers: serverNames}
	// Children — agents, shells — find this server for `nusashell channel`
	// and the other commands that call it, whatever --port said.
	os.Setenv(admin.EnvAddr, local)
	if exe, err := os.Executable(); err == nil {
		launch.Exec = exe
	} else {
		slog.Warn("agents get no built-in tools: this binary's path is unknown", "error", err)
	}
	eng.conversations.UseMCPServers(func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func()) {
		rules, scoped := dservice.ContactAccessFrom(ctx)
		restricted := scoped && !rules.Unrestricted()
		var out []dservice.MCPServer
		var done func()
		if restricted {
			// The turn's servers ride a scoped token: while it lives the
			// room's owner token resolves to nothing, and the relay's
			// calls re-check the contact's rules per request.
			token, release := grants.ScopedToken(ctx, convID)
			done = release
			if launch.Exec != "" {
				for _, name := range serverNames {
					if rules.AllowsMCPServer(name, true, "") {
						out = append(out, launch.ServerWithToken(name, token))
					}
				}
			}
		} else if launch.Exec != "" {
			// owner_mcp is in every owner session from its start, so a server
			// added while the agent works is in reach without a new session.
			out = append(launch.For(convID), launch.Server(convID, deliverymcp.OwnerMCPServer))
			// The fusion server is attached while the thread leads a fusion
			// and detached once it does not: a changed server list reopens
			// the agent's session with the new set. fusionID is the turn's
			// in-memory binding — on a pre-created room's first turn it can
			// name a fusion storage has not saved yet.
			if fusionID != "" {
				// A fusion with a critic names the critic tool set in the
				// launched server's environment, so adding or removing the
				// critic reopens the agent's session with the new list.
				toolset := ""
				if f, err := eng.fusionRepo.Get(ctx, fusionID); err == nil {
					if _, ok := f.Critic(); ok {
						toolset = deliverymcp.ToolsetCritic
					}
				}
				out = append(out, launch.ServerWithToolset(convID, deliverymcp.FusionServer, toolset))
			}
		}
		for _, s := range mcpServers.ForAgents(ctx) {
			// Without this binary's path no relay starts, so nothing is live.
			s.Live = s.Live && launch.Exec != ""
			if !restricted || rules.AllowsMCPServer(s.Name, false, s.Transport) {
				out = append(out, s)
			}
		}
		return out, done
	})
	eng.conversations.UseBrowser(browserTabPresenter{Browser: browserMgr, app: browsers})
	eng.conversations.UseAgentPages(browsers)
	automationRepo := repoautomation.New(eng.db)
	// Automation writes announce themselves so an open Automations page
	// patches what changed instead of polling.
	automationRepo.OnChange(func(id string, deleted bool) {
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "automation", ID: id, Deleted: deleted})
	})
	eng.conversations.UseReferenceSources(eng.skills, func(ctx context.Context) []string {
		var names []string
		if launch.Exec != "" {
			names = append(names, serverNames...)
		}
		for _, s := range mcpServers.ForAgents(ctx) {
			names = append(names, s.Name)
		}
		return names
	}, eng.memoryRepo, automationRepo, boardApp)
	approvalRules := repoapprovalrule.New(eng.db)
	eng.conversations.UseApprovalRules(approvalRules)
	eng.conversations.OnDeleted(func(convID string) {
		_ = approvalRules.DeleteByConversation(context.Background(), convID)
		browsers.Close(convID)
		browsers.ForgetAgentPages(convID)
		browsers.ForgetNative(convID)
		mcpPool.Release(convID)
		eng.mcpTools.Release(convID)
		grants.Revoke(convID)
	})
	// Desktop notifications read their setting on each send, so turning
	// them off applies at once.
	// Every notification carries the NusaShell icon, a file the notification
	// daemon reads; without one the system shows its stock icon.
	iconPath, err := repoappicon.Write(eng.storageDir)
	if err != nil {
		slog.Warn("notifications go out without the NusaShell icon", "err", err)
	}
	sender := notify.Detect(admin.ProductName, iconPath)
	// On macOS only Desktop can show the NusaShell icon; osascript stays the fallback.
	if runtime.GOOS == "darwin" {
		sender = notify.ViaDesktop(sender, browsers.NotifyDesktop)
	}
	alerts := appnotify.New(sender, func() bool {
		c, err := liveConfig()
		if err != nil {
			return true
		}
		return c.Notifications.DesktopOn()
	}, eng.conversations, admin.ProductName, slog.Default())
	// The per-event and per-role switches read the live config on every
	// decision, like the desktop switch above: a settings save applies at
	// once. A config that cannot be read keeps notifications flowing —
	// events on, role turns silent, the defaults.
	alerts.UsePolicy(appnotify.Policy{
		Category: func(c enum.NotificationCategory) bool {
			cfg, err := liveConfig()
			if err != nil {
				return true
			}
			return cfg.Notifications.EventOn(string(c))
		},
		SidekickOn: func() bool {
			cfg, err := liveConfig()
			if err != nil {
				return false
			}
			return cfg.Notifications.SidekickOn()
		},
	})
	hub.OnFinished(alerts.TurnFinished)
	hub.OnEvent(alerts.TurnEvent)
	chats.UseAskOwner(alerts.ContactRequest)
	// NusaBoss, the resident assistant: its room exists before anything can
	// address it, and its heartbeat and probes run with the server.
	appboss.UseDiskProbe(system.DiskSpace)
	// One probe serves NusaBoss's watchers and automations' pre-run checks.
	watchProbe := watch.New()
	boss = appboss.New(appboss.Deps{
		Rooms: eng.convs, Inbox: eng.conversations, Runner: hub, Bindings: eng.conversations, Chats: channelRepo,
		Sender: bossSender{chats: chats}, Alerts: alerts, DataDir: eng.storageDir,
		State: repoboss.New(filepath.Join(eng.storageDir, "boss", "state.json")),
		// The owner's watchers: checks run without a model, reported as
		// NusaBoss incidents.
		Watchers: repoboss.NewWatchers(filepath.Join(eng.storageDir, "boss", "watchers.json")), Probe: watchProbe,
		WatcherChanged: func(id string) {
			hub.ResourceChanged(wsconversation.ResourceChange{Kind: "watcher", ID: id})
		},
		Crashes: system.NewHostCrashLog(), Shutdowns: system.NewHostShutdownLog(), BootTime: system.BootTime,
		Settings: func() (config.BossConfig, error) {
			c, err := liveConfig()
			return c.Boss, err
		},
		Route: func() appboss.Route {
			c, err := liveConfig()
			if err != nil {
				return appboss.Route{}
			}
			r := c.Models.Threads
			return appboss.Route{Agent: r.Agent, Provider: r.Provider, Model: r.Model, Fusion: r.Fusion}
		},
		Log: slog.Default(),
	})
	// How automation runs end reaches the desktop, and NusaBoss when it runs:
	// one failing again and again is an incident for it to diagnose.
	runWatchers := runAlerts{alerts}
	if startBoss(ctx, hub, boss) {
		runWatchers = append(runWatchers, boss)
		// A model picked for NusaBoss reaches its heartbeat at once.
		eng.conversations.OnChanged(boss.RoomChanged)
	}
	// A clean shutdown clears NusaBoss's run marker; a process that dies
	// before it leaves the marker, which the next start reports.
	stopBoss := sync.OnceFunc(func() { boss.Close(context.Background()) })
	defer stopBoss()
	// The owner's private chats talk to NusaBoss, not to threads of their own.
	chats.UseResident(boss.ConversationID)
	chats.Start(context.WithoutCancel(ctx))
	stopChats := sync.OnceFunc(func() { chats.Stop() })
	defer stopChats()
	// Agents kept resident start with the server; the others stop after a
	// while without a turn, and their rooms resume where they were.
	eng.agents.WarmResident(ctx)
	go func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				// Read on each pass, so a change in Settings applies
				// without a restart; an unreadable file skips the pass.
				if c, err := liveConfig(); err == nil {
					eng.agentRuntime.ReapIdle(time.Duration(c.Agents.IdleTimeout))
				}
			}
		}
	}()
	// Automations run through the hub like chats do; on shutdown they stop
	// before it (the explicit Stop below — this defer covers early exits).
	automations := appautomation.New(automationRepo, eng.projectRepo, eng.providers, eng.fusionRepo, b.Secrets(), hub, eng.conversations, chats, runWatchers,
		appautomation.Checks{Probe: watchProbe, Broke: alerts.AutomationCheckBroke}, system.LocalTimezone(), slog.Default())
	// A sandboxed automation's save and run pass the same host confinement
	// the conversation jobs enforce; the list reports its capability
	// (ADR-0019 §8).
	automations.UseConfinement(eng.confinement)
	automations.UseCombos(eng.comboCatalog)
	automations.UseWorkspaceRoot(func() (string, error) {
		c, err := liveConfig()
		if err != nil {
			return "", err
		}
		return c.Automation.WorkspaceDir()
	})
	automations.Start(context.WithoutCancel(ctx))
	stopAutomations := sync.OnceFunc(func() { automations.Stop() })
	defer stopAutomations()
	settings := eng.settings
	// server.* writes are vetted against the owner password the running
	// database holds — the same check `config set` applies — so an
	// exposed candidate cannot strand a UI-only owner without a login.
	ownerAuth := repoauth.New(eng.db)
	settings.UseServerGuard(func(srv config.ServerConfig) error {
		return appauth.CheckServerWrite(ownerAuth, srv)
	})
	// The barrier is built here — before any update can run and long before a
	// signal — so the update job's restart hook always has it. Its socket
	// phase needs the listener, which is the one piece that arrives later; the
	// closure reads it when the phase runs, and by then Serve has long started.
	var srv *http.Server
	// restarting marks a shutdown the update job started: once the drain
	// closes the listener, serve must not return and let main exit — the
	// replacement is about to exec, and only it can finish the restart.
	var restarting atomic.Bool
	// stopRequested marks a shutdown POST /api/system/stop started: the
	// barrier runs on its own goroutine so the 202 can leave before the
	// drain closes the listener, and the flag keeps serve from returning
	// ahead of the barrier's last phases.
	var stopRequested atomic.Bool
	shutdown := appjob.NewBarrier(appjob.BarrierSteps{
		// Nothing may start once shutdown does.
		CloseAdmission: func(context.Context) error {
			alerts.Mute()
			stopAutomations()
			eng.conversations.CloseAdmission()
			return nil
		},
		// Workers terminate with the restart cause and their turns unwind —
		// a tool is killed, its head and restart suffix written, the reply
		// sealed interrupted. The hub cuts the transport turns with the same
		// cause and lands their terminal frames.
		StopTurns: func(phaseCtx context.Context) error {
			err := eng.conversations.Shutdown(phaseCtx)
			hub.StopTurns()
			return err
		},
		// Everything still holding a file or a process. Child processes die
		// here because syscall.Exec keeps the process tree and a Windows exit
		// leaves it.
		FlushWriters: func(phaseCtx context.Context) error {
			stopChats()
			stopBoss()
			stopBrowser()
			stopLlama()
			closeMCPPool()
			closeMCPTools()
			err := eng.conversations.TerminateChildren(phaseCtx)
			eng.ssh.pool.Close()
			stopDocker()
			eng.workloads.Close()
			return err
		},
		// Hijacked WebSocket conns are invisible to http.Server.Shutdown, so
		// the hub drains them first; a client that missed a frame reconnects
		// and resyncs. An error here ends the phase, not the barrier.
		DrainSockets: func(phaseCtx context.Context) error {
			hub.DrainSockets(phaseCtx)
			if docSrv != nil {
				// Document event streams never end on their own; end
				// them first so Shutdown does not wait out the phase.
				docHandler.Stop()
				_ = docSrv.Shutdown(phaseCtx)
			}
			if srv == nil {
				return nil
			}
			return srv.Shutdown(phaseCtx)
		},
		CloseStorage: func(context.Context) error {
			if err := closeDB(); err != nil {
				return err
			}
			return closeLogger()
		},
	})
	// requestStop is the one way a stop begins besides the signal: the
	// shutdown endpoint and, on Windows, the session-end broadcast both
	// land here — possibly twice (query, then end), so it runs once. The
	// barrier runs on its own goroutine so an HTTP answer or a window
	// message can leave before the drain closes the listener. stopDone
	// lets serve return even when the barrier ran before the listener
	// existed — its drain had nothing to close then.
	stopDone := make(chan struct{})
	requestStop := sync.OnceFunc(func() {
		stopRequested.Store(true)
		go func() {
			shutdown.Run(context.Background())
			close(stopDone)
		}()
	})
	system.WatchEndSession(requestStop, stopDone)
	updates, desktopUpdates, err := newUpdates(svc, ctx, restartHook(shutdown, &restarting))
	if err != nil {
		return err
	}
	// The release check also runs unattended: a newer release raises one
	// desktop notification per version.
	go updates.Watch(ctx, func(info appupdate.Info) { alerts.UpdateAvailable(info.Latest) })
	// The backup use case snapshots the storage layout through the source
	// adapter; its lifetime is the server's so shutdown cancels a running
	// job and removes its files.
	backups := appbackup.New(appbackup.Deps{
		Source: eng.backupSource, Threads: eng.conversations,
		AppVersion: version, Lifetime: ctx,
	})
	// The restore use case stages an uploaded archive next to the storage
	// root, unlocks and verifies it, and previews what a restore would
	// do; nothing outside the staging folder changes until the apply
	// chapter. Its ports read the live install: rooms for the thread
	// diff, busy threads a restart would cut, and the owner-password
	// fact for the D9 login question.
	ownerRepo := repoauth.New(eng.db)
	restores := apprestore.New(apprestore.Deps{
		StorageDir: eng.storageDir,
		Rooms: restoreRoomsFunc(func(rctx context.Context) ([]valueobject.ThreadRef, error) {
			infos, err := eng.convs.List(rctx)
			if err != nil {
				return nil, err
			}
			rooms := make([]valueobject.ThreadRef, 0, len(infos))
			for _, info := range infos {
				rooms = append(rooms, valueobject.ThreadRef{ID: info.ID, Title: info.Title, Label: info.Label})
			}
			return rooms, nil
		}),
		Threads: eng.conversations,
		Owner: restoreOwnerFunc(func(rctx context.Context) (bool, error) {
			hash, err := ownerRepo.OwnerPasswordHash(rctx)
			if err != nil {
				if se, ok := err.(interface{ StatusCode() int }); ok && se.StatusCode() == 404 {
					return false, nil
				}
				return false, err
			}
			return hash != "", nil
		}),
		BinaryMigration: migrationCount(),
		ConfigPaths: func(_ context.Context, raw []byte) []string {
			return reporestore.ConfigPaths(raw)
		},
		Lifetime:      ctx,
		Restarter:     restoreRestarter(svc),
		BeforeRestart: restartHook(shutdown, &restarting),
	})
	terminals := wsdelivery.NewTerminalHandler(eng.conversations, eng.agents, authorities)
	// The telemetry ledger prunes rows past its 90-day retention at
	// start and daily after, on the server lifecycle.
	go eng.telemetry.Run(ctx)
	// The cost estimator refreshes OpenRouter's public price list daily
	// and prices calls whose provider or agent reported no cost.
	go eng.telemetry.RunCostEstimates(ctx)
	// The first start after an install or update prepares the skills' Python
	// and document converter while nobody waits for them. A failure costs
	// nothing but the wait later: the launchers prepare them on first use, and
	// the next start tries again.
	if b.Config().Skills.RuntimePrefetch == "on" {
		go func() {
			root := filepath.Join(eng.storageDir, "runtimes")
			runtimes := reporuntime.NewLocal(root)
			for name, program := range map[string]dservice.ManagedRuntime{
				"python":     serviceruntime.NewSkillPython(runtimes, root),
				"office2pdf": serviceruntime.NewOffice2PDF(runtimes),
			} {
				if _, err := program.Ensure(ctx, nil); err != nil && ctx.Err() == nil {
					slog.Warn("skills runtime is not ready; its first use will prepare it", "runtime", name, "err", err)
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err := runtimes.Prune(); err != nil {
				slog.Warn("replaced skills runtime cleanup", "err", err)
			}
		}()
	}
	// Detached side rooms are retained machinery: the sweep deletes
	// those older than a day through the idle-guarded delete, so a room
	// mid-turn is refused and retried by a later sweep. It runs at start
	// and hourly until the server context ends; each sweep finishes before
	// the next begins, and shutdown waits on it only through that context.
	go func() {
		for {
			deleteIdle := func(delCtx context.Context, convID string) error {
				_, derr := eng.conversations.DeleteReport(delCtx, convID, true)
				return derr
			}
			now := time.Now()
			if err := appconversation.CleanupDetachedSides(ctx, eng.convs, deleteIdle, now); err != nil {
				slog.Warn("detached side room cleanup", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
		}
	}()
	// The benchmark leaderboard refreshes its LMArena cache daily on the
	// server lifecycle and serves the tiered snapshot to the WebUI.
	// Thresholds and overrides arrive as validated config values; an
	// override tier that does not parse is a startup error.
	lbCache, err := repoleaderboard.New(filepath.Join(eng.storageDir, "leaderboard", "cache.json"))
	if err != nil {
		return fmt.Errorf("leaderboard cache: %w", err)
	}
	lbCfg := b.Config().Leaderboard
	lbSettings := appleaderboard.Settings{
		Thresholds: valueobject.Thresholds{
			FrontierMin: lbCfg.Thresholds.Arena.FrontierMin,
			MidMin:      lbCfg.Thresholds.Arena.MidMin,
		},
		Overrides: make(map[string]valueobject.Tier, len(lbCfg.Overrides)),
		Aliases:   make(map[string]string, len(lbCfg.Aliases)),
	}
	for key, raw := range lbCfg.Overrides {
		tier, ok := valueobject.ParseTier(raw)
		if !ok || tier == valueobject.TierUnknown {
			return fmt.Errorf("leaderboard override %q: %q is not a tier", key, raw)
		}
		lbSettings.Overrides[key] = tier
	}
	for key, raw := range lbCfg.Aliases {
		lbSettings.Aliases[key] = strings.TrimSpace(raw)
	}
	lbHTTP := &http.Client{}
	leaderboardSvc := appleaderboard.New(appleaderboard.Deps{
		Cache:     lbCache,
		Fetcher:   servicebenchmark.NewArena("", lbHTTP),
		Providers: eng.providerRepo,
		Settings:  lbSettings,
		Lifetime:  ctx,
	})
	go leaderboardSvc.Run(ctx)
	// The public model database refreshes daily on the same lifecycle: a
	// fusion lead's side notes read it when neither the provider nor the
	// agent declares a model's inputs.
	go eng.modelDirectory.Run(ctx)
	// The desktop shell's bridge registration credential: created once
	// and kept while valid, never logged — only its path is.
	bridgeKeyPath, err := desktopkey.Path()
	if err != nil {
		return fmt.Errorf("desktop browser bridge credential: %w", err)
	}
	bridgeKey, err := desktopkey.Ensure(bridgeKeyPath)
	if err != nil {
		return fmt.Errorf("desktop browser bridge credential: %w", err)
	}
	slog.Info("desktop browser bridge credential ready", "path", bridgeKeyPath)
	handler := httpdelivery.NewHandler(httpdelivery.Deps{
		Conversations:      eng.conversations,
		ConversationWrites: eng.conversations,
		Imports:            eng.conversations,
		Providers:          b.Providers(),
		ProviderWrites:     b.Providers(),
		ProviderSignIn:     b.Providers(),
		MediaOptions:       eng.media,
		Settings:           settings,
		SettingsWriter:     settings,
		Tools:              eng.conversations,
		Agents:             eng.agents,
		Auth:               eng.auth,
		Projects:           eng.projects,
		Board:              httpboard.Deps{Board: boardApp, Projects: eng.projectRepo},
		Memories:           eng.memory,
		WebSearch:          eng.webSearch,
		Media:              eng.media,
		Offline:            eng.offline,
		Computer:           eng.computer,
		Llama:              llama,
		Channels:           chats,
		Automations:        automations,
		Hooks:              automations,
		Notifications:      alerts,
		Boss:               boss,
		Profile:            eng.profile,
		Personas:           eng.personas,
		SSHTargets:         appsshtarget.New(eng.ssh.targets, eng.ssh.pool, eng.ssh.secrets, eng.forgetSSHMachine),
		Docker:             eng.docker.app,
		Contacts:           eng.contacts,
		Guard:              eng.guard,
		Telemetry:          eng.telemetry,
		Leaderboard:        leaderboardSvc,
		Fusions:            eng.fusions,
		Combos: appcombo.New(eng.comboRepo, eng.comboCatalog, func(_ context.Context, id string) ([]string, error) {
			c, err := liveConfig()
			return c.Models.ComboRoles(id), err
		}),
		Browser:        browsers,
		BrowserWS:      wsdelivery.NewBrowserHandler(browsers, authorities).Serve,
		Desktop:        httpdesktop.Deps{Key: bridgeKey, Bridge: browsers},
		TerminalWS:     terminals.Serve,
		SignInWS:       terminals.ServeSignIn,
		Terminals:      eng.conversations,
		MCP:            httpmcp.Deps{Grants: grants, Catalogs: catalogs, Guard: eng.conversations.GuardRelayedCall, Hooks: eng.conversations.RelayedToolHooks},
		Control:        control,
		MCPServers:     mcpServers,
		Plugins:        eng.plugins,
		LifecycleHooks: eng.hooks,
		Approvals:      eng.conversations,
		Elicitations:   eng.conversations,
		AgentSurface:   eng.conversations,
		Commands:       eng.conversations,
		Hello:          eng.conversations,
		Workspace:      eng.conversations,
		Uploads:        eng.conversations,
		Views:          eng.conversations,
		ExecSessions:   eng.conversations,
		SideStops:      control,
		Feedback:       eng.conversations,
		Updates:        updates,
		DesktopUpdates: desktopUpdates,
		Backup:         backups,
		Restore:        restores,
		PlanUsage:      planUsage,
		FileTree:       fileTree,
		FileManager:    fileManager,
		ContainerFiles: eng.docker.files,
		FileConsent:    eng.fileSearch,
		Git:            httpgit.Deps{App: gitApp},
		Enhance:        enhanceApp,
		Skills:         learned,
		// Accepted delete/compaction jobs ride the server lifecycle —
		// a client that abandons a request can't cancel them, but
		// shutdown does.
		Jobs:        ctx,
		LiveTurns:   hub,
		Queue:       eng.conversations,
		TurnActive:  eng.conversations,
		Continuing:  eng.conversations,
		Inputs:      eng.conversations,
		WS:          wsdelivery.NewHandler(hub, authorities).Serve,
		Authorities: authorities,
		WebAssets:   webAssets(),
		Shutdown:    requestStop,
	})
	// Host aliases only affect request validation; the socket binds
	// server.bind.
	ln, err := net.Listen("tcp", listenAuthority)
	if err != nil {
		if addrInUse(err) {
			// A port already held by a healthy NusaShell answers --open
			// with a browser tab instead of an error — the user asked for
			// the UI, and it already runs.
			if open && healthy(local) {
				openBrowser(openTargetURL(srvCfg, port))
				return nil
			}
			// The holder is not identified here: the installed service may be
			// active on another port, so it is named only as a hint. It is
			// skipped when this process is the service itself, or a unit
			// losing its own bind race would blame itself.
			if svc.ActiveElsewhere(admin.CLIName) {
				return fmt.Errorf("listen on %s: address already in use — if the %s holds this port, `%s serve stop` it or pass --port", listenAuthority, svc.Name(), admin.CLIName)
			}
			return fmt.Errorf("listen on %s: address already in use by another process", listenAuthority)
		}
		return fmt.Errorf("listen on %s: %w", listenAuthority, err)
	}
	srv = &http.Server{Handler: handler}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ln) }()
	llama.Boot()
	eng.docker.app.Boot()
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go watchStalls(watchCtx)

	login := "no login"
	if eng.auth.Required() {
		login = "login required"
	}
	fmt.Fprintf(serveOut, "%s: listening on %s (%s)\n", admin.CLIName, listenAuthority, login)
	for _, host := range srvCfg.Hosts {
		fmt.Fprintf(serveOut, "%s: WebUI available at http://%s\n", admin.CLIName, net.JoinHostPort(host, portText))
	}
	if srvCfg.PublicURL != "" {
		fmt.Fprintf(serveOut, "%s: public URL %s\n", admin.CLIName, srvCfg.PublicURL)
	}
	if open {
		openBrowser(openTargetURL(srvCfg, port))
	}
	select {
	case err := <-serveDone:
		// A listener closed by our own drain — a signal or a restart — is not
		// a failure: the sequence owns what happens next.
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		if !restarting.Load() && !stopRequested.Load() {
			return nil
		}
	case <-ctx.Done():
	case <-stopDone:
		// The barrier finished before or without draining this listener —
		// a stop that arrived during startup. Nothing left to wait for.
		return nil
	}

	// The signal path runs the same sequence the update path does: one pass,
	// save first, sockets after.
	shutdown.Run(ctx)
	if restarting.Load() {
		// The update job is replacing this image now. Returning here would let
		// main exit 0 while syscall.Exec is still on its way — the binary
		// installed, no process running it. Park instead: the exec ends this
		// process, or its failure exits 1 with a message.
		//
		// While parked this process handles no signal: a second SIGTERM (or
		// SIGHUP) is ignored — signal.NotifyContext already used its one
		// notification and the handler does nothing now — so only SIGKILL
		// stops it before the exec lands. That window is the exec itself, and
		// a supervisor's stop timeout covers it.
		select {}
	}
	return nil
}

// announceWrites hangs one resource.changed notice off every store the
// screens read, so a write from any path — the page, a tool, a worker —
// reaches an open screen.
func (e *engine) announceWrites(hub *wsconversation.Hub) {
	notice := func(kind string) func(string, bool) {
		return func(id string, deleted bool) {
			hub.ResourceChanged(wsconversation.ResourceChange{Kind: kind, ID: id, Deleted: deleted})
		}
	}
	e.memoryRepo.OnChange(notice("memory"))
	e.learnedRepo.OnChange(notice("memory"))
	e.memoryProposals.OnChange(notice("memory-suggestion"))
	e.personaRepo.OnChange(notice("persona"))
	e.fusionRepo.OnChange(notice("fusion"))
	e.comboRepo.OnChange(notice("combo"))
	e.agentRepo.OnChange(notice("agent"))
	e.mcpServerRepo.OnChange(notice("mcp-server"))
	e.contactRepo.OnChange(notice("contact"))
	e.pluginRepo.OnChange(notice("plugin"))
	e.projectStore.OnChange(notice("project"))
	e.skillLocal.OnChange(notice("skill"))
	e.profileStore.OnChange(notice("profile"))
	e.ssh.targets.OnChange(notice("ssh-target"))
	e.docker.store.OnChange(func(kind, id string, deleted bool) { notice(kind)(id, deleted) })
	// The room id is the notice's id: a client's exec-session list for
	// that room re-reads on register, exit, and eviction alike.
	e.terminals.OnChanged(func(convID string) {
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "exec-sessions", ID: convID})
	})
	e.settings.OnChange(func() {
		if e.llamaSettings != nil {
			e.llamaSettings()
		}
		hub.ResourceChanged(wsconversation.ResourceChange{Kind: "setting"})
	})
}

// restartHook is what the update job runs before a process-mode restart: the
// one shutdown barrier, created at composition time and passed by value to the
// hook, so a restart can never find it missing. A service-mode restart skips
// it — the manager's stop sends the signal that runs the same sequence.
func restartHook(shutdown *appjob.Barrier, restarting *atomic.Bool) func(context.Context) error {
	return func(ctx context.Context) error {
		restarting.Store(true)
		shutdown.Run(ctx)
		return nil
	}
}

// serveFlags parses the optional one-process overrides. With no flag,
// the effective port comes from server.port in config.json; --open asks
// a desktop browser to open the WebUI once the listener is up (or the
// URL of the NusaShell server already holding the port).
func serveFlags(args []string, configuredPort int) (port int, open bool, err error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	p := fs.Int("port", configuredPort, "port to bind for this process")
	o := fs.Bool("open", false, "open the WebUI in a browser")
	if err := fs.Parse(args); err != nil {
		return 0, false, err
	}
	if fs.NArg() > 0 {
		return 0, false, fmt.Errorf("serve: unexpected argument %q", fs.Arg(0))
	}
	if *p < 1 || *p > 65535 {
		return 0, false, fmt.Errorf("serve: --port must be 1..65535, got %d", *p)
	}
	return *p, *o, nil
}

// openTargetURL is where --open points the browser: the configured
// public URL when one exists, else this machine's accepted authority.
func openTargetURL(c config.ServerConfig, port int) string {
	if c.PublicURL != "" {
		return c.PublicURL
	}
	return "http://" + c.LocalAuthority(port)
}

// healthy reports whether a NusaShell server already answers on the
// authority — a bound port with a healthy API means --open just needs a
// browser, not a second listener.
func healthy(authority string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get("http://" + authority + "/api/health")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

// openBrowser asks the desktop to open url and returns at once — the
// server must not block on a browser that may never answer.
func openBrowser(url string) {
	var program string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		program, args = "open", []string{url}
	case "windows":
		program, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	default:
		program, args = "xdg-open", []string{url}
	}
	if path, err := system.LookPath(program); err == nil {
		program = path
	}
	cmd := exec.Command(program, args...)
	cmd.Env = system.LoginEnviron(os.Environ())
	if err := cmd.Start(); err != nil {
		slog.Warn("could not open the browser", "url", url, "error", err)
	}
}

// serveHelpRequested detects a bareword/flag help request. A token
// consumed as a flag value — the arg after --port/-port — is not a help
// token (`--port=help` already fails in flag.Int).
func serveHelpRequested(args []string) bool {
	for i, a := range args {
		if i > 0 && (args[i-1] == "--port" || args[i-1] == "-port") {
			continue
		}
		switch a {
		case "-h", "--help", "help":
			return true
		}
	}
	return false
}

// webAssets is the embedded WebUI, or the directory named by
// NUSASHELL_WEB_DIR so UI edits show on reload without rebuilding.
func webAssets() fs.FS {
	if dir := os.Getenv("NUSASHELL_WEB_DIR"); dir != "" {
		return os.DirFS(dir)
	}
	return web.Assets
}

// mcpRuntime hands the owner's enabled MCP servers to the model runtime's
// registry.
type mcpRuntime struct{ reg *toolmcp.Registry }

func (m mcpRuntime) Load(ctx context.Context, list []aggregate.MCPServer) {
	ext := make([]toolmcp.External, 0, len(list))
	for _, s := range list {
		ext = append(ext, toolmcp.External{Name: s.Name(), Transport: s.Transport(), Command: s.Command(), Args: s.Args(),
			Env: s.Env(), URL: s.URL(), Headers: s.Headers(), ThreadEnv: s.ThreadEnv(), Cwd: s.Cwd(), Builtin: s.Builtin()})
	}
	m.reg.Load(ctx, ext)
}

func (m mcpRuntime) Tools() []dservice.Tool { return m.reg.Tools() }

func (m mcpRuntime) Status() map[string]appmcp.Status {
	out := map[string]appmcp.Status{}
	for _, st := range m.reg.Status() {
		out[st.Name] = appmcp.Status{Connected: st.Connected, Starting: st.Starting, Tools: st.Tools, Error: st.Error, ErrorKind: st.ErrorKind}
	}
	return out
}

// restoreRoomsFunc and restoreOwnerFunc adapt the composition's closures
// to the restore use case's narrow ports.
type restoreRoomsFunc func(context.Context) ([]valueobject.ThreadRef, error)

func (f restoreRoomsFunc) Rooms(ctx context.Context) ([]valueobject.ThreadRef, error) {
	return f(ctx)
}

type restoreOwnerFunc func(context.Context) (bool, error)

func (f restoreOwnerFunc) HasOwnerPassword(ctx context.Context) (bool, error) {
	return f(ctx)
}

// restoreRestarter builds the restart capability a confirmed restore
// needs: this binary re-executes itself in process mode or asks the
// service manager in service mode — unlike an update, the target is
// the running binary, not the installed path. restartAfterBarrier owns
// the post-shutdown failure path exactly as it does for updates. A nil
// result leaves Confirm able to stage but not restart.
func restoreRestarter(svc system.Service) apprestore.Restarter {
	self, err := system.SelfPath()
	if err != nil {
		slog.Warn("restore: cannot resolve own executable; a confirmed restore cannot restart", "error", err)
		return nil
	}
	return restartAfterBarrier{restarter: system.NewRestarter(svc, admin.CLIName, self, os.Args)}
}

// migrationCount is the highest migration number this binary embeds —
// the files are numbered sequentially (store.Open enforces it), so the
// count is the revision an archive's manifest is compared against.
func migrationCount() int {
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			n++
		}
	}
	return n
}

// browserTabPresenter is the Browser the conversations' reference
// resolution sees: the manager underneath, with each tab list
// presenting a document address as the file it shows.
type browserTabPresenter struct {
	dservice.Browser
	app *appbrowser.App
}

func (b browserTabPresenter) Tabs(convID string) []dservice.BrowserTab {
	tabs := b.Browser.Tabs(convID)
	for i := range tabs {
		p := b.app.PresentPage(dservice.BrowserPage{URL: tabs[i].URL, Title: tabs[i].Title})
		tabs[i].URL, tabs[i].Title, tabs[i].File = p.URL, p.Title, p.File
	}
	return tabs
}

// documentFiles adapts ConversationApp's file methods to the browser's
// DocumentFiles port: OpenFile's rules for reads, AnchorFile's confined
// session for writes and folder assets, PlaceMachine for the machine
// the capability records.
type documentFiles struct {
	conv *appconversation.ConversationApp
}

func (d documentFiles) Open(ctx context.Context, convID, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	return d.conv.OpenFile(ctx, appconversation.Place{ConversationID: convID}, path)
}

func (d documentFiles) Anchor(ctx context.Context, convID, abs string) (drepo.WorkspaceSession, string, error) {
	return d.conv.AnchorFile(ctx, appconversation.Place{ConversationID: convID}, abs)
}

func (d documentFiles) Machine(ctx context.Context, convID string) (string, error) {
	return d.conv.PlaceMachine(ctx, appconversation.Place{ConversationID: convID})
}

// browserProfileDir resolves where profile folders live: the configured
// directory when set, else `<storage.dir>/browser`. A leading `~` names the
// owner's home, since this is the one setting likely to leave the data
// folder entirely.
func browserProfileDir(dir, storageDir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return filepath.Join(storageDir, "browser")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
		}
	}
	return dir
}

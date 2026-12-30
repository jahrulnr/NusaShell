// Package appcomputer runs the computer-use install use cases: the
// pinned Optimus release on disk, the computer.enabled/pace/overlay
// settings, the built-in "computer" MCP server it contributes to the
// runtime, and the permissions readiness probe.
package appcomputer

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Settings is the owner's computer-use choices at one moment, read live
// so edits apply without a restart.
type Settings struct {
	Enabled bool
	Pace    string // "natural" | "fast"
	Overlay bool
}

// RuntimeStatus is the model runtime's view of the computer server.
type RuntimeStatus struct {
	Connected bool
	Tools     int
	Error     string
}

// InstallEvent is the computer.install WebSocket payload.
type InstallEvent struct {
	Phase        string `json:"phase"`
	BytesFetched int64  `json:"bytesFetched"`
	BytesTotal   int64  `json:"bytesTotal"`
	Message      string `json:"message"`
	Error        string `json:"error,omitempty"`
}

// Licence names the licence Optimus ships under.
type Licence struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Runtime is the runtime block of the status projection.
type Runtime struct {
	Connected bool   `json:"connected"`
	Tools     int    `json:"tools"`
	Error     string `json:"error,omitempty"`
}

// Readiness is the screen probe result.
type Readiness struct {
	Checked bool   `json:"checked"`
	Ready   bool   `json:"ready"`
	Text    string `json:"text"`
}

// Status is the whole computer-use surface for GET /api/computer.
type Status struct {
	Platform         string    `json:"platform"`
	Supported        bool      `json:"supported"`
	PinnedVersion    string    `json:"pinnedVersion"`
	InstalledVersion string    `json:"installedVersion"`
	UpdateAvailable  bool      `json:"updateAvailable"`
	Installing       bool      `json:"installing"`
	Enabled          bool      `json:"enabled"`
	Pace             string    `json:"pace"`
	Overlay          bool      `json:"overlay"`
	Licence          Licence   `json:"licence"`
	Runtime          Runtime   `json:"runtime"`
	Readiness        Readiness `json:"readiness"`
}

// Deps wires the computer use cases. Runtime reports the model runtime's
// connection to the computer server; CallTool invokes one of its tools
// (the permissions probe); Reload re-loads the MCP runtime after the
// contributed set changes; Emit publishes computer.install frames; Spawn
// runs the install goroutine (nil means go).
type Deps struct {
	Installer  dservice.ComputerInstaller
	Settings   func() Settings
	SetEnabled func(enabled bool) error
	Runtime    func() RuntimeStatus
	CallTool   func(ctx context.Context, tool string, args map[string]any) (string, error)
	Reload     func(ctx context.Context)
	Emit       func(InstallEvent)
	Spawn      func(func())
}

// ErrComputerNotConnected refuses permission requests while the server
// is not connected to the runtime.
var ErrComputerNotConnected = apperror.New(409, "computer use is not connected", nil)

// App is the computer-use use case. One install runs at a time.
type App struct {
	installer  dservice.ComputerInstaller
	settings   func() Settings
	setEnabled func(bool) error
	runtime    func() RuntimeStatus
	callTool   func(ctx context.Context, tool string, args map[string]any) (string, error)
	reload     func(ctx context.Context)
	emit       func(InstallEvent)
	spawn      func(func())

	mu     sync.Mutex
	active bool
	cancel context.CancelFunc
	done   chan struct{}
}

// New builds the use case. installer may be nil — status then reports
// nothing installed and installs are refused.
func New(d Deps) *App {
	a := &App{
		installer:  d.Installer,
		settings:   d.Settings,
		setEnabled: d.SetEnabled,
		runtime:    d.Runtime,
		callTool:   d.CallTool,
		reload:     d.Reload,
		emit:       d.Emit,
	}
	if a.settings == nil {
		a.settings = func() Settings { return Settings{Pace: "natural", Overlay: true} }
	}
	if d.Spawn != nil {
		a.spawn = d.Spawn
	} else {
		a.spawn = func(f func()) { go f() }
	}
	return a
}

// UseProgress wires the progress sink after construction — the WebSocket
// hub exists only after compose returns, so serve attaches it then.
func (a *App) UseProgress(emit func(InstallEvent)) { a.emit = emit }

// UseReload wires the MCP runtime reload after construction — the MCP
// app exists only once serve composes it, so serve attaches it then.
func (a *App) UseReload(reload func(context.Context)) { a.reload = reload }

func (a *App) settingsNow() Settings {
	s := a.settings()
	if s.Pace != "fast" {
		s.Pace = "natural"
	}
	return s
}

func (a *App) runtimeNow() RuntimeStatus {
	if a.runtime == nil {
		return RuntimeStatus{}
	}
	return a.runtime()
}

// Status snapshots the computer-use surface.
func (a *App) Status(ctx context.Context) (Status, error) {
	goos, goarch := runtime.GOOS, runtime.GOARCH
	out := Status{
		Platform:      goos + "/" + goarch,
		PinnedVersion: dservice.ComputerOptimusVersion,
		Licence:       Licence{Name: dservice.ComputerLicenceName, URL: dservice.ComputerLicenceURL},
	}
	_, out.Supported = dservice.ComputerAssetFor(goos, goarch)
	if a.installer != nil {
		out.Supported = a.installer.Supported()
	}
	s := a.settingsNow()
	out.Enabled = s.Enabled
	out.Pace = s.Pace
	out.Overlay = s.Overlay
	if a.installer != nil {
		out.InstalledVersion = a.installer.InstalledVersion()
	}
	out.UpdateAvailable = out.InstalledVersion != "" && out.InstalledVersion != out.PinnedVersion
	a.mu.Lock()
	out.Installing = a.active
	a.mu.Unlock()

	rt := a.runtimeNow()
	out.Runtime = Runtime{Connected: rt.Connected, Tools: rt.Tools, Error: rt.Error}
	out.Readiness = a.readiness(ctx, rt.Connected, map[string]any{})
	return out, nil
}

// readiness probes the screen, then the permissions tool, when the
// server is connected. look with capture disabled still has to enumerate
// displays, so a server with no desktop session fails there; the probe
// itself is tool calls, so each gets its own deadline.
func (a *App) readiness(ctx context.Context, connected bool, permArgs map[string]any) Readiness {
	if !connected || a.callTool == nil {
		return Readiness{}
	}
	lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
	text, err := a.callTool(lctx, "look", map[string]any{
		"mercury_screenshot": map[string]any{"include": false},
	})
	lcancel()
	if err != nil {
		return Readiness{Checked: true, Text: err.Error()}
	}
	if strings.HasPrefix(text, "FAILED") {
		return Readiness{Checked: true, Text: text}
	}
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	defer pcancel()
	text, err = a.callTool(pctx, "permissions", permArgs)
	if err != nil {
		return Readiness{Checked: true, Text: err.Error()}
	}
	return Readiness{Checked: true, Ready: true, Text: text}
}

// computerCheckTimeout bounds the host requirement probe — a stuck
// check must not hold the install slot.
const computerCheckTimeout = 5 * time.Second

// Install starts one Optimus install and returns immediately; progress
// rides Emit as computer.install events ending in done or failed. A
// second start while one runs is a 409; an unsupported platform a 400.
// A host missing a prerequisite is refused with the typed
// *dservice.ComputerInstallRequirement before any download starts.
func (a *App) Install(ctx context.Context) error {
	if a.installer == nil {
		return apperror.New(501, "computer use is not available in this build", nil)
	}
	if !a.installer.Supported() {
		return apperror.New(400, fmt.Sprintf("computer use is not available on %s/%s", runtime.GOOS, runtime.GOARCH), nil)
	}
	if !a.begin() {
		return apperror.New(409, "a computer install is already running", nil)
	}
	checkCtx, checkCancel := context.WithTimeout(ctx, computerCheckTimeout)
	checkErr := a.installer.CheckRequirements(checkCtx)
	checkCancel()
	if checkErr != nil {
		a.end()
		if req, ok := errors.AsType[*dservice.ComputerInstallRequirement](checkErr); ok {
			return req
		}
		if ctx.Err() != nil {
			return apperror.New(408, "the request was canceled", ctx.Err())
		}
		return apperror.NewInternalError("Could not check Optimus installation requirements.", checkErr)
	}
	if err := ctx.Err(); err != nil {
		a.end()
		return apperror.New(408, "the request was canceled", err)
	}
	octx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.cancel = cancel
	a.done = make(chan struct{})
	a.mu.Unlock()

	a.spawn(func() {
		defer a.end()
		err := a.installer.Install(octx, func(p dservice.ComputerInstallProgress) {
			a.emitEvent(InstallEvent{Phase: p.Phase, BytesFetched: p.BytesFetched, BytesTotal: p.BytesTotal, Message: p.Message})
		})
		if err == nil && a.reload != nil {
			a.reload(context.Background())
		}
		// The terminal frame must land after the install is marked
		// inactive: the web re-reads GET /api/computer the moment it
		// arrives, and a still-true installing flag would pin the tile
		// on the spinner over the fresh status.
		a.end()
		switch {
		case err == nil:
			a.emitEvent(InstallEvent{Phase: dservice.ComputerPhaseDone, Message: "Optimus " + dservice.ComputerOptimusVersion + " installed"})
		case errors.Is(err, context.Canceled) || octx.Err() != nil:
			a.emitEvent(InstallEvent{Phase: dservice.ComputerPhaseFailed, Error: "install cancelled"})
		default:
			a.emitEvent(InstallEvent{Phase: dservice.ComputerPhaseFailed, Error: err.Error()})
		}
	})
	return nil
}

// Remove deletes the install and turns computer.enabled off. A running
// install is refused with 409 — removing mid-download would race the
// verify-and-rename.
func (a *App) Remove(ctx context.Context) error {
	if a.installer == nil {
		return apperror.New(501, "computer use is not available in this build", nil)
	}
	a.mu.Lock()
	if a.active {
		a.mu.Unlock()
		return apperror.New(409, "a computer install is running — wait for it before removing", nil)
	}
	a.mu.Unlock()
	if err := a.installer.Remove(ctx); err != nil {
		return err
	}
	if a.setEnabled != nil && a.settingsNow().Enabled {
		if err := a.setEnabled(false); err != nil {
			return err
		}
	}
	if a.reload != nil {
		a.reload(ctx)
	}
	return nil
}

// RequestPermissions asks Optimus to request the OS permissions the
// desktop needs (the macOS prompts); the answer is the readiness text.
// A disconnected server is a 409.
func (a *App) RequestPermissions(ctx context.Context) (Readiness, error) {
	rt := a.runtimeNow()
	if !rt.Connected || a.callTool == nil {
		return Readiness{}, ErrComputerNotConnected
	}
	return a.readiness(ctx, rt.Connected, map[string]any{"request": true}), nil
}

// Contributed projects the built-in computer server for the MCP runtime
// — present only when installed AND computer.enabled. The server is
// stdio: the staged launcher with the desktop-session environment and
// MERCURY_PLUGIN_SETTINGS carrying the owner's pace/overlay choices.
func (a *App) Contributed(ctx context.Context) ([]aggregate.MCPServer, error) {
	if a.installer == nil || a.installer.InstalledVersion() == "" || !a.settingsNow().Enabled {
		return nil, nil
	}
	command := a.installer.CommandPath()
	if command == "" {
		return nil, nil
	}
	settingsJSON, err := json.Marshal(map[string]any{
		"allowControl": true,
		"mode":         "chat",
		"pace":         a.settingsNow().Pace,
		"showOverlay":  a.settingsNow().Overlay,
	})
	if err != nil {
		return nil, err
	}
	env := map[string]string{"MERCURY_PLUGIN_SETTINGS": string(settingsJSON)}
	// The child inherits the serve process's environment; setting the
	// desktop-session variables explicitly keeps the contract visible
	// and survives an environ scrub.
	for _, key := range []string{"DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "DBUS_SESSION_BUS_ADDRESS"} {
		if v := os.Getenv(key); v != "" {
			env[key] = v
		}
	}
	// The ID pins the installed version so an update changes the
	// runtime signature and restarts the server; timestamps stay fixed
	// so the signature moves only on real changes (the env digest in
	// appmcp.signature covers pace/overlay toggles).
	sum := sha1.Sum([]byte(dservice.ComputerMCPServer + "\x00" + a.installer.InstalledVersion()))
	server, err := aggregate.NewContributedMCPServer("mcp_cub"+hex.EncodeToString(sum[:])[:20], dservice.ComputerMCPServer, a.epoch())
	if err != nil {
		return nil, err
	}
	if err := server.SetStdio(command, nil, env); err != nil {
		return nil, err
	}
	server.SetEnabled(true)
	server.Restore(a.epoch(), a.epoch())
	return []aggregate.MCPServer{*server}, nil
}

// epoch is the fixed timestamp contributed servers carry — presence,
// ID, and env decide the runtime signature, not wall-clock reads.
func (a *App) epoch() time.Time { return time.Unix(0, 0).UTC() }

// begin claims the single install slot; false when one already runs.
func (a *App) begin() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active {
		return false
	}
	a.active = true
	return true
}

// end releases the install slot and closes the done channel.
func (a *App) end() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active = false
	a.cancel = nil
	if a.done != nil {
		close(a.done)
		a.done = nil
	}
}

// emitEvent publishes one progress frame when a sink is wired.
func (a *App) emitEvent(ev InstallEvent) {
	if a.emit != nil {
		a.emit(ev)
	}
}

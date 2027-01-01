package appconversation

import (
	"context"
	"slices"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseShells sets how the owner's terminals start.
func (app *ConversationApp) UseShells(s dservice.Shells) {
	app.mu.Lock()
	app.shells = s
	app.mu.Unlock()
}

// UseContainerShells sets how the owner's terminals start in a container.
func (app *ConversationApp) UseContainerShells(in func(containerID string) dservice.Shells) {
	app.mu.Lock()
	app.containerShells = in
	app.mu.Unlock()
}

// UseTerminalHistory keeps the owner's terminal history per project. Without
// it a shell uses its own.
func (app *ConversationApp) UseTerminalHistory(h drepo.TerminalHistory) {
	app.mu.Lock()
	app.termHist = h
	app.mu.Unlock()
}

// OpenTerminal attaches the caller to an owner terminal of the place.
// sessionID names a live session to reattach — its scrollback replays
// first, then output streams live; an empty sessionID starts a new one
// in dir (the primary folder unless dir names another inside one), on this
// computer or in the place's container.
func (app *ConversationApp) OpenTerminal(ctx context.Context, p Place, dir string, cols, rows int, sessionID string) (*TerminalView, error) {
	place := ownerTermPlaceKey(p)
	reg := app.terms()
	if sessionID != "" {
		s, err := reg.find(place, sessionID)
		if err != nil {
			return nil, err
		}
		return reg.attach(s, cols, rows), nil
	}
	return app.openTerminal(ctx, p, place, dir, cols, rows)
}

// openTerminal starts a new owner shell after the place's folder rules
// pass — the checks a brand-new session needs; an attach skips them.
func (app *ConversationApp) openTerminal(ctx context.Context, p Place, place, dir string, cols, rows int) (*TerminalView, error) {
	app.mu.Lock()
	shells, inside := app.shells, app.containerShells
	termHist := app.termHist
	log := app.deps.Log
	app.mu.Unlock()
	at, err := app.OwnerPlace(ctx, p)
	if err != nil {
		return nil, err
	}
	roots := at.Folders
	if at.Container != "" {
		if shells = nil; inside != nil {
			shells = inside(at.Container)
		}
	}
	if shells == nil {
		return nil, apperror.New(503, "terminals are unavailable", nil)
	}
	if len(roots) == 0 {
		return nil, apperror.New(400, "this thread has no folder to open a terminal in", nil)
	}
	if dir == "" {
		dir = roots[0]
	}
	dir = at.Clean(dir)
	if !slices.ContainsFunc(roots, func(root string) bool { return at.Clean(root) == dir || at.Within(root, dir) }) {
		return nil, apperror.New(400, "the terminal opens in the thread's folders only", nil)
	}
	var history *valueobject.TerminalHistory
	if termHist != nil && at.Container == "" {
		h, err := termHist.Open(dservice.TerminalHistoryKey(at.ProjectID, roots[0]))
		if err != nil {
			if log != nil {
				log.Warn("terminal history unavailable", "error", err)
			}
		} else {
			history = &h
		}
	}
	sh, err := shells.Open(ctx, dservice.ShellCommand{Dir: dir, History: history}, cols, rows)
	if err != nil {
		// A host whose workload boundary is missing refuses with the
		// diagnosis: 503 workload_unavailable, carrying the block so the
		// pane can show the cause and the fix.
		if block := dservice.BlockedBy(err); block != nil {
			return nil, terminalBlockedError(*block)
		}
		if at.Container != "" {
			return nil, err
		}
		return nil, apperror.New(500, "could not start the terminal", err)
	}
	s, err := app.terms().open(place, dir, sh)
	if err != nil {
		return nil, ownerTermCapError(err)
	}
	return app.terms().attach(s, cols, rows), nil
}

// terminalBlockedError refuses a terminal on a host whose workload
// boundary is unavailable: 503 workload_unavailable, the diagnosis beside
// detail — the same object the terminal list carries, because a browser
// cannot read the body of a refused WebSocket.
func terminalBlockedError(block dservice.WorkloadBlock) error {
	return apperror.NewCodedExtra(503, "workload_unavailable", block.Message, map[string]any{"blocked": block}, dservice.ErrWorkloadUnavailable)
}

// workloadBlocked is the host's workload diagnosis for the owner's
// terminals, asking the host again first: reading the list or trying to
// open is the owner's "is it fixed?" moment, and a fixed machine opens
// terminals without a server restart. nil when the boundary runs or the
// shell port cannot report one (a test fake).
func (app *ConversationApp) workloadBlocked() *dservice.WorkloadBlock {
	app.mu.Lock()
	shells := app.shells
	app.mu.Unlock()
	reporter, ok := shells.(dservice.WorkloadReporter)
	if !ok {
		return nil
	}
	reporter.Recheck()
	return reporter.Blocked()
}

// ownerTermCapError maps the domain's cap sentinels to the owner-facing
// refusal texts.
func ownerTermCapError(err error) error {
	switch {
	case err == dservice.ErrOwnerTerminalPlaceCap:
		return apperror.New(409, "This thread already has 8 terminals. Kill one to open another.", err)
	case err == dservice.ErrOwnerTerminalInstallCap:
		return apperror.New(409, "NusaShell is running 32 terminals. Kill one to open another.", err)
	default:
		return apperror.New(500, "could not start the terminal", err)
	}
}

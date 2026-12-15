package appconversation

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseShells sets how the owner's terminals start.
func (app *ConversationApp) UseShells(s dservice.Shells) {
	app.mu.Lock()
	app.shells = s
	app.mu.Unlock()
}

// OpenTerminal attaches the caller to an owner terminal of the place.
// sessionID names a live session to reattach — its scrollback replays
// first, then output streams live; an empty sessionID starts a new one
// in dir (the primary folder unless dir names another inside one). Only
// a thread on this machine has a terminal here.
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
	shells := app.shells
	app.mu.Unlock()
	if shells == nil {
		return nil, apperror.New(503, "terminals are unavailable", nil)
	}
	if p.ConversationID != "" {
		conv, err := app.depsSnapshot().Convs.Load(ctx, p.ConversationID)
		if err != nil {
			return nil, err
		}
		if conv.Environment() != enum.EnvironmentLocal {
			return nil, apperror.New(400, "this thread works on another machine; its terminal is not here", nil)
		}
	}
	_, roots, err := app.Roots(ctx, p)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, apperror.New(400, "this thread has no folder to open a terminal in", nil)
	}
	if dir == "" {
		dir = roots[0]
	}
	dir = filepath.Clean(dir)
	inside := false
	for _, root := range roots {
		if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			inside = true
			break
		}
	}
	if !inside {
		return nil, apperror.New(400, "the terminal opens in the thread's folders only", nil)
	}
	sh, err := shells.Open(ctx, dservice.ShellCommand{Dir: dir}, cols, rows)
	if err != nil {
		return nil, apperror.New(500, "could not start the terminal", err)
	}
	s, err := app.terms().open(place, dir, sh)
	if err != nil {
		return nil, ownerTermCapError(err)
	}
	return app.terms().attach(s, cols, rows), nil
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

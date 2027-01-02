package appplugin

import (
	"context"
	"errors"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Tool reports a runtime plugin servers start with, and what installing it
// would change on this machine.
func (a *App) Tool(ctx context.Context, tool string) (dservice.ToolOffer, error) {
	if a.tools == nil {
		return dservice.ToolOffer{}, apperror.New(503, "runtimes cannot be installed here", nil)
	}
	offer, err := a.tools.Offer(ctx, tool)
	return offer, toolError(offer, err)
}

// InstallTool installs it after the owner said yes to the offer's steps, and
// starts the servers that waited for it.
func (a *App) InstallTool(ctx context.Context, tool string) (dservice.ToolOffer, error) {
	if a.tools == nil {
		return dservice.ToolOffer{}, apperror.New(503, "runtimes cannot be installed here", nil)
	}
	// Closing the window does not stop an installer halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
	defer cancel()
	offer, err := a.tools.Install(ctx, tool)
	if err == nil {
		a.serversChanged(ctx)
	}
	return offer, toolError(offer, err)
}

func toolError(offer dservice.ToolOffer, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, dservice.ErrToolUnknown):
		return apperror.New(apperror.StatusNotFound, "NusaShell offers node and uv", err)
	case errors.Is(err, dservice.ErrToolInstallRunning):
		return apperror.NewCoded(409, "tool_install_running", "An installation is already running.", err)
	case errors.Is(err, dservice.ErrToolInstallManual):
		return apperror.NewCoded(409, "tool_install_manual", offer.Guide, err)
	default:
		return apperror.New(502, "Could not install "+offer.Title+": "+err.Error(), err)
	}
}

package appdocker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Setup takes the next step toward a usable Docker on the owner's click.
// What needs a restart goes on by itself after it.
func (a *App) Setup(ctx context.Context, in dservice.DockerSetupRun) (Job, error) {
	chosen, err := a.endpoint(ctx)
	if err != nil {
		return Job{}, err
	}
	st := a.d.Engine.Status(ctx, chosen)
	if st.State == dservice.DockerReady {
		return Job{}, apperror.New(409, "Docker already works", errors.New("docker setup: nothing to do"))
	}
	offer := a.d.Setup.Offer(ctx, st)
	switch {
	case !offer.CanRun || offer.Action != in.Action:
		return Job{}, apperror.New(409, "this step cannot be done from here; follow the guide", errors.New("docker setup: "+in.Action+" is not on offer"))
	case offer.Terms != nil && !in.AcceptTerms:
		return Job{}, refuse("accept Docker Desktop's terms first")
	}
	return a.setup(st, in), nil
}

func (a *App) setup(st dservice.DockerStatus, in dservice.DockerSetupRun) Job {
	return a.start(setupJob, func(ctx context.Context, j *job) error {
		ready := func(ctx context.Context) bool {
			chosen, err := a.endpoint(ctx)
			return err == nil && a.d.Engine.Status(ctx, chosen).State == dservice.DockerReady
		}
		restart, err := a.d.Setup.Run(ctx, st, in, ready, j.step, j)
		pending := ""
		if err == nil && restart != "" {
			next, _ := json.Marshal(in)
			pending = string(next)
		}
		if saveErr := a.d.Store.SetState(context.WithoutCancel(ctx), drepo.DockerInstallState, pending); saveErr != nil {
			return errors.Join(err, saveErr)
		}
		if err != nil {
			return err
		}
		switch restart {
		case dservice.DockerRestartComputer:
			return apperror.NewCoded(409, "docker_restart_computer", "Restart this computer. Setup goes on by itself afterwards.", nil)
		case dservice.DockerRestartSession:
			return apperror.NewCoded(409, "docker_restart_session", "Sign out of this computer and back in. NusaShell can use Docker after that.", nil)
		}
		return nil
	})
}

// resumeInstall goes on with a setup that waited for a restart.
func (a *App) resumeInstall() {
	value, err := a.d.Store.State(a.ctx, drepo.DockerInstallState)
	if err != nil || value == "" {
		return
	}
	var in dservice.DockerSetupRun
	if err := json.Unmarshal([]byte(value), &in); err != nil {
		slog.Warn("an interrupted Docker setup could not be read", "err", err)
		return
	}
	if err := a.d.Store.SetState(a.ctx, drepo.DockerInstallState, ""); err != nil {
		slog.Warn("an interrupted Docker setup could not go on", "err", err)
		return
	}
	chosen, err := a.endpoint(a.ctx)
	if err != nil {
		return
	}
	st := a.d.Engine.Status(a.ctx, chosen)
	if st.State == dservice.DockerReady {
		return
	}
	// The restart may have moved the next step along: installed now, and
	// waiting to be started.
	offer := a.d.Setup.Offer(a.ctx, st)
	if offer.CanRun && (offer.Terms == nil || in.AcceptTerms) {
		in.Action = offer.Action
		a.setup(st, in)
	}
}

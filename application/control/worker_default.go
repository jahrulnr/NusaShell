package appcontrol

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// WorkerDefault is the owner's runtime for an ephemeral worker — the
// models.worker role: a provider and model with the effort it starts on.
// It is read live on each worker spawn that names no runtime of its own.
type WorkerDefault struct {
	Provider string
	Model    string
	Effort   enum.Effort
}

// UseWorkerDefault lets a worker spawn that names no provider, model, or
// persona binding resolve from the owner's Worker model. Without it such a
// spawn answers that the route is unavailable.
func (a *App) UseWorkerDefault(fn func() (WorkerDefault, error)) {
	a.workerDefault = fn
}

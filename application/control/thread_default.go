package appcontrol

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// ThreadDefault is the owner's default for a new thread's runtime — the
// models.threads role: a fusion, an agent, or a provider and model with
// the effort it starts on. It is read live on each spawn that names no
// runtime of its own, so a Settings change applies without a restart.
type ThreadDefault struct {
	Agent    string
	Provider string
	Model    string
	Effort   enum.Effort
	Fusion   string
}

// UseThreadDefault lets a spawn that names no agent, provider, persona, or
// fusion resolve from the owner's default thread model. Without it such a
// spawn answers that the route is unavailable.
func (a *App) UseThreadDefault(fn func() (ThreadDefault, error)) {
	a.threadDefault = fn
}

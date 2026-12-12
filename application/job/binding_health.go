package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BindingSnapshot is one catalog read for binding health. Projections use it
// to answer every row without one provider/agent lookup per room.
type BindingSnapshot struct {
	providers map[string]drepo.ProviderSnapshot
	agents    map[string]bool
}

// LoadBindingSnapshot reads both catalogs once. Provider inspection is the
// catalog-presence read, so an unresolvable key does not make a configured
// provider disappear from binding health.
func LoadBindingSnapshot(ctx context.Context, providers drepo.Provider, agents drepo.Agent) (BindingSnapshot, error) {
	snap := BindingSnapshot{providers: map[string]drepo.ProviderSnapshot{}, agents: map[string]bool{}}
	if providers != nil {
		rows, err := providers.InspectList(ctx)
		if err != nil {
			return snap, err
		}
		for _, row := range rows {
			snap.providers[row.ID] = row
		}
	}
	if agents != nil {
		rows, err := agents.List(ctx)
		if err != nil {
			return snap, err
		}
		for _, row := range rows {
			snap.agents[row.ID()] = true
		}
	}
	return snap, nil
}

// Status answers the health of the binding the projection carries. An
// unbound harness room is ok: there is nothing dangling yet. Agent loss never
// becomes provider/model fallback.
func (s BindingSnapshot) Status(info drepo.ConversationInfo) enum.BindingStatus {
	if info.Kind().MirrorsAgentCommands() {
		if !s.agents[info.AgentID] {
			return enum.BindingMissingAgent
		}
		return enum.BindingOK
	}
	if info.ProviderID == "" || info.ModelID == "" {
		return enum.BindingOK
	}
	row, ok := s.providers[info.ProviderID]
	if !ok {
		return enum.BindingMissingProvider
	}
	if row.Provider == nil {
		return enum.BindingMissingModel
	}
	if _, ok := row.Provider.Model(info.ModelID); !ok {
		return enum.BindingMissingModel
	}
	return enum.BindingOK
}

// Preview answers the configured role that would cover an interactive send,
// or nil. A role naming an agent or a fusion is the other runtime kind for a
// harness problem, so it is not a cover; missing_agent never previews at all.
func (s BindingSnapshot) Preview(status enum.BindingStatus, roleName string, role config.ModelRole) *valueobject.BindingFallbackPreview {
	if status != enum.BindingMissingProvider && status != enum.BindingMissingModel {
		return nil
	}
	if !role.Assigned() || role.Agent != "" || role.Fusion != "" || role.Provider == "" || role.Model == "" {
		return nil
	}
	row, ok := s.providers[role.Provider]
	if !ok || row.Provider == nil {
		return nil
	}
	if _, ok := row.Provider.Model(role.Model); !ok {
		return nil
	}
	return &valueobject.BindingFallbackPreview{Role: roleName, ProviderID: role.Provider, ModelID: role.Model}
}

// DecorateBindingHealth writes status and the optional fallback preview on
// each projection from the one catalog snapshot. A channel-linked room's
// usual origin is ambiguous (the link may postdate WebUI use), so its preview
// is omitted entirely; the correct role is still chosen when a turn sends.
func DecorateBindingHealth(infos []drepo.ConversationInfo, snap BindingSnapshot, models config.ModelsConfig, channelRooms map[string]bool) {
	for i := range infos {
		status := snap.Status(infos[i])
		infos[i].BindingStatus = status
		if channelRooms[infos[i].ID] {
			infos[i].BindingFallback = nil
			continue
		}
		infos[i].BindingFallback = snap.Preview(status, "threads", models.Threads)
	}
}

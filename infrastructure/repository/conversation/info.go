package repoconversation

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Info projects meta.json and checks the archive filenames, without parsing messages.
func (r *ConversationRepository) Info(ctx context.Context, convID string) (drepo.ConversationInfo, error) {
	if err := validID(convID); err != nil {
		return drepo.ConversationInfo{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return drepo.ConversationInfo{}, err
	}
	defer unlock()
	meta, err := r.readMeta(convID)
	if err != nil {
		return drepo.ConversationInfo{}, err
	}
	return infoForMeta(meta), nil
}

// infoForMeta projects one metadata record. Info and the indexed sidekick
// lookup share it so both read the same storage contract.
func infoForMeta(meta metaRecord) drepo.ConversationInfo {
	// Info cannot fail the way Load does: an outcome that does not decode
	// projects as the terminal word with nothing behind it.
	failure, interruption, _ := decodeOutcome(meta)
	autoContinue := enum.AutoContinue(meta.AutoContinue)
	if autoContinue != enum.AutoContinueOn && autoContinue != enum.AutoContinueOff {
		autoContinue = enum.AutoContinueInherit
	}
	var detachedAt time.Time
	if meta.SidekickDetachedAt != nil {
		detachedAt = meta.SidekickDetachedAt.UTC()
	}
	// A stored build marker that no longer validates projects as an
	// ordinary room here — Info cannot fail the way Load does.
	var build valueobject.SkillBuild
	if meta.Build != nil {
		if b, err := valueobject.NewSkillBuild(meta.Build.Source, meta.Build.Project); err == nil {
			build = b
		}
	}
	return drepo.ConversationInfo{
		ID:                  meta.ID,
		Generation:          meta.Generation,
		Title:               meta.Title,
		ProviderID:          meta.ProviderID,
		ModelID:             meta.ModelID,
		Effort:              meta.Effort,
		Upstream:            meta.Upstream,
		PersonaID:           meta.PersonaID,
		FusionID:            meta.FusionID,
		SidekickOf:          meta.SidekickOf,
		SidekickDetachedAt:  detachedAt,
		SidekickPrepared:    meta.SidekickPrepared,
		WatchOf:             meta.WatchOf,
		ReviewOf:            meta.ReviewOf,
		Build:               build,
		Workspace:           meta.Workspace,
		Environment:         enum.Environment(meta.Environment),
		EnvironmentTargetID: meta.EnvironmentTargetID,
		AgentID:             meta.AgentID,
		Studio:              enum.ModelType(meta.Studio),
		StudioOptions:       decodeMediaOptions(meta.StudioOptions),
		StudioParams:        decodeStudioParams(meta.StudioParams),
		Runtime:             enum.RuntimeOfBinding(meta.AgentID, enum.ModelType(meta.Studio)),
		ProjectID:           meta.ProjectID,
		AutomationID:        meta.AutomationID,
		Pinned:              meta.Pinned,
		Resident:            meta.Resident,
		Sandboxed:           meta.Sandboxed,
		MemoryOff:           meta.MemoryOff,
		Label:               meta.Label,
		AgentOptions:        agentOptionsFromMeta(meta),
		AgentSession:        meta.AgentSession,
		Routing:             decodeRouting(meta.Routing),
		Usage:               mustUsage(meta.Usage),
		MessageCount:        meta.MessageCount,
		ActiveCount:         meta.ActiveCount,
		SealedSegments:      meta.SealedSegments,
		Terminal:            meta.Terminal,
		Failure:             failure,
		Interruption:        interruption,
		AutoContinue:        autoContinue,
		CreatedAt:           meta.CreatedAt,
		UpdatedAt:           meta.UpdatedAt,
	}
}

func decodeStudioParams(r *studioParamsRecord) valueobject.StudioParams {
	if r == nil {
		return valueobject.StudioParams{}
	}
	p, err := valueobject.NewStudioParams(r.AspectRatio, r.Size, r.Resolution, r.Count, r.Duration, r.GenerateAudio)
	if err != nil {
		return valueobject.StudioParams{}
	}
	return p
}

func decodeMediaOptions(r *mediaOptionsRecord) valueobject.MediaOptions {
	if r == nil {
		return valueobject.MediaOptions{}
	}
	o, err := valueobject.NewMediaOptions(r.Endpoint, r.Options, r.ProviderOptions)
	if err != nil {
		return valueobject.MediaOptions{}
	}
	return o
}

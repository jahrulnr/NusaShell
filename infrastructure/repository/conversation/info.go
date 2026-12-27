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
	var failure *valueobject.TurnFailure
	if meta.Terminal == "failed" && meta.Failure != nil {
		failure = &valueobject.TurnFailure{Status: meta.Failure.Status, Code: meta.Failure.Code, Message: meta.Failure.Message, At: meta.Failure.At, AfterText: meta.Failure.AfterText}
	}
	var interruption *valueobject.TurnInterruption
	switch {
	case meta.Terminal == "running":
		// The same synthesis Load makes: a stored running read with no
		// live turn is an interruption by the process's death. Consumers
		// gate on liveness — a live turn's own running word must not read
		// as one.
		interruption = &valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: meta.UpdatedAt}
	case meta.Terminal == "interrupted" && meta.Interruption != nil:
		if cause, ok := enum.ParseInterruptCause(meta.Interruption.Cause); ok {
			interruption = &valueobject.TurnInterruption{Cause: cause, At: meta.Interruption.At, Attempted: meta.Interruption.Attempted}
		}
	}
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
		WorkerOf:            meta.WorkerOf,
		WorkerGroup:         meta.WorkerGroup,
		WorkerEnvelope:      enum.WorkerEnvelope(meta.WorkerEnvelope),
		WorkerNotify:        meta.WorkerNotify,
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

package repoconversation

import (
	"context"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Load rebuilds meta + the active segment only — the live context the
// model sees. Sealed archives are reached via LoadAt.
func (r *ConversationRepository) Load(ctx context.Context, convID string) (*aggregate.Conversation, error) {
	r.historyMu.Lock()
	defer r.historyMu.Unlock()
	meta, lines, err := r.snapshotHistory(convID, false)
	if err != nil {
		return nil, err
	}
	if meta.SidekickDetachedAt != nil {
		return nil, apperror.New(410, "conversation detached", fmt.Errorf("sidekick room %s detached at %s", convID, meta.SidekickDetachedAt.UTC().Format(time.RFC3339)))
	}
	if meta.SidekickPrepared {
		return nil, apperror.New(409, "sidekick waits for its first handoff", fmt.Errorf("prepared sidekick room %s has no first handoff", convID))
	}
	c, err := aggregate.NewConversation(meta.ID)
	if err != nil {
		return nil, err
	}
	c.SetTitle(meta.Title)
	c.RestoreAgentTitle(meta.AgentTitle)
	// The agent bind comes first: on a fresh aggregate ""→the stored agent
	// satisfies BindAgent's "the agent changed" branch, whose clearing of
	// provider/model/effort/upstream is meant for real switches — run it
	// before those fields are restored, or hydration wipes the room's own
	// picks and the next Save writes the wipe back.
	if meta.AgentID != "" { // binding-constructor
		if err := c.BindAgent(meta.AgentID); err != nil {
			return nil, err
		}
		c.SetAgentSession(meta.AgentSession)
		if r := meta.AgentContext; r != nil {
			a, err := valueobject.NewAgentContext(r.Used, r.Size, r.CostAmount, r.CostCurrency)
			if err != nil {
				return nil, fmt.Errorf("conversation %s: agent context: %w", meta.ID, err)
			}
			c.ReportAgentContext(a)
		}
	}
	if meta.Studio != "" {
		if err := c.SetStudio(enum.ModelType(meta.Studio)); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
		if meta.StudioOptions != nil {
			o, err := valueobject.NewMediaOptions(meta.StudioOptions.Endpoint, meta.StudioOptions.Options, meta.StudioOptions.ProviderOptions)
			if err != nil {
				return nil, fmt.Errorf("conversation %s: studioOptions: %w", meta.ID, err)
			}
			if err := c.SetStudioOptions(o); err != nil {
				return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
			}
		}
		if meta.StudioParams != nil {
			p, err := valueobject.NewStudioParams(meta.StudioParams.AspectRatio, meta.StudioParams.Size, meta.StudioParams.Resolution,
				meta.StudioParams.Count, meta.StudioParams.Duration, meta.StudioParams.GenerateAudio)
			if err != nil {
				return nil, fmt.Errorf("conversation %s: studioParams: %w", meta.ID, err)
			}
			if err := c.SetStudioParams(p); err != nil {
				return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
			}
		}
	}
	c.SetProviderID(meta.ProviderID)
	c.SetModelID(meta.ModelID)
	if c.Runtime() == enum.RuntimeAgent && len(meta.AgentOptionsByModel) > 0 {
		c.RestoreAgentOptionsByModel(meta.AgentOptionsByModel)
	}
	effort, ok := enum.ParseEffort(meta.Effort)
	if !ok && meta.Effort != "" {
		return nil, fmt.Errorf("conversation %s: unknown effort %q", meta.ID, meta.Effort)
	}
	c.SetEffort(effort)
	c.SetUpstream(meta.Upstream)
	if err := c.SetPersona(meta.PersonaID); err != nil {
		return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
	}
	if meta.LastRetainedSidekick != nil {
		if err := c.SetRetainedSidekick(meta.LastRetainedSidekick.ID, meta.LastRetainedSidekick.ExpiresAt); err != nil {
			return nil, fmt.Errorf("conversation %s: lastRetainedSidekick: %w", meta.ID, err)
		}
	}
	if meta.SidekickOf != "" {
		if err := c.SetSidekickOf(meta.SidekickOf); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if meta.WatchOf != "" {
		if err := c.SetWatchOf(meta.WatchOf); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if meta.ReviewOf != "" {
		if err := c.SetReviewOf(meta.ReviewOf); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if meta.Build != nil {
		b, err := valueobject.NewSkillBuild(meta.Build.Source, meta.Build.Project)
		if err != nil {
			return nil, fmt.Errorf("conversation %s: build: %w", meta.ID, err)
		}
		if err := c.SetBuild(b); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if meta.WorkerOf != "" {
		if err := c.SetWorker(meta.WorkerOf, meta.WorkerGroup, enum.WorkerEnvelope(meta.WorkerEnvelope), meta.WorkerNotify); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if meta.FusionID != "" {
		if err := c.SetFusion(meta.FusionID); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	// The bound pair lands before the workspace: a changed environment or
	// target clears the stored cwd, and hydration restores it after.
	if err := c.SetEnvironment(enum.Environment(meta.Environment), meta.EnvironmentTargetID); err != nil {
		return nil, err
	}
	c.SetWorkspace(meta.Workspace)
	if err := c.SetProject(meta.ProjectID); err != nil {
		return nil, err
	}
	if meta.AutomationID != "" {
		if err := c.SetAutomationID(meta.AutomationID); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	c.SetPinned(meta.Pinned)
	c.SetResident(meta.Resident)
	c.SetMemoryOff(meta.MemoryOff)
	// The sandbox mark hydrates last of the binding markers: every guard
	// SetSandboxed checks — agent, fusion, worker, review, build — is
	// already settled, so a corrupt record fails here, not silently.
	if meta.Sandboxed {
		if err := c.SetSandboxed(); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	c.SetTerminal(meta.Terminal)
	if meta.Terminal == "failed" && meta.Failure != nil {
		c.Fail(valueobject.TurnFailure{Status: meta.Failure.Status, Code: meta.Failure.Code, Message: meta.Failure.Message, At: meta.Failure.At, AfterText: meta.Failure.AfterText})
	}
	switch {
	case meta.Terminal == "running":
		// A stored running with no live turn is a turn the process died
		// under without its teardown — a planned shutdown records its own
		// interrupted outcome, so the word left behind names the died
		// cause. Synthesized here so no boot-time write is needed.
		c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: meta.UpdatedAt})
	case meta.Terminal == "interrupted" && meta.Interruption != nil:
		cause, ok := enum.ParseInterruptCause(meta.Interruption.Cause)
		if !ok {
			return nil, fmt.Errorf("conversation %s: unknown interruption cause %q", meta.ID, meta.Interruption.Cause)
		}
		c.Interrupt(valueobject.TurnInterruption{Cause: cause, At: meta.Interruption.At, Attempted: meta.Interruption.Attempted})
	}
	// The stored chain restores after the outcome methods above: their
	// resets are live-transition semantics, hydration replays the record.
	c.SetContinueChain(meta.ContinueChain)
	if meta.AutoContinue != "" {
		ac, ok := enum.ParseAutoContinue(meta.AutoContinue)
		if !ok {
			return nil, fmt.Errorf("conversation %s: unknown autoContinue %q", meta.ID, meta.AutoContinue)
		}
		if err := c.SetAutoContinue(ac); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", meta.ID, err)
		}
	}
	if err := c.SetLabel(meta.Label); err != nil {
		return nil, err
	}
	if r := meta.Routing; r != nil {
		c.SetRouting(&valueobject.Routing{ReplyToOrigin: r.ReplyToOrigin, MirrorFinal: r.MirrorFinal, NotifyApprovals: r.NotifyApprovals})
	}
	// systemPrompt is not restored: it is code (embedded templates), and
	// older metas carrying a stamped copy are ignored so every room gets
	// the current template. The committed head is different — it is room
	// state the turn persists, restored with the texts of what the
	// model was already told.
	c.CommitHead(meta.Head, meta.Announced)
	u, err := decodeUsage(meta.Usage)
	if err != nil {
		return nil, err
	}
	c.AddUsage(u)
	var schemas []valueobject.ToolSchema
	for _, t := range meta.Tools {
		s, err := decodeToolSchema(t)
		if err != nil {
			return nil, err
		}
		schemas = append(schemas, s)
	}
	c.SetTools(schemas)
	// Activation rides ActivateToolFamilies so hydration normalizes the
	// stored set — sorted, deduplicated — the same way tool_load writes it.
	c.ActivateToolFamilies(meta.ToolFamilies...)
	if len(meta.RefusedInputs) > 0 {
		refused := make(map[string][]enum.Modality, len(meta.RefusedInputs))
		for key, mods := range meta.RefusedInputs {
			for _, mod := range mods {
				if _, ok := enum.ParseModality(mod.String()); !ok {
					return nil, fmt.Errorf("conversation %s: unknown refusedInputs modality %q", meta.ID, mod)
				}
			}
			refused[key] = mods
		}
		c.RestoreRefusedInputs(refused)
	}

	msgs, err := messagesFromLines(lines)
	if err != nil {
		return nil, err
	}
	// A tail file that still exists but holds no messages — truncated to
	// whitespace, or only orphan patches — is the same loss as a missing
	// file: metadata claims a live history the stream no longer has.
	if meta.ActiveCount > 0 && len(msgs) == 0 {
		return nil, fmt.Errorf("conversation %s: active.jsonl empty while metadata records %d tail messages; stop the app and restore from backup", convID, meta.ActiveCount)
	}
	for _, m := range msgs {
		c.Append(m)
	}
	return c, nil
}

// LoadAt slices the global logical history — sealed segments first, then
// active — with clamped indexes and negative-from-end semantics.
func (r *ConversationRepository) LoadAt(ctx context.Context, convID string, start, end int) ([]entity.Message, error) {
	r.historyMu.Lock()
	defer r.historyMu.Unlock()
	_, lines, err := r.snapshotHistory(convID, true)
	if err != nil {
		return nil, err
	}
	msgs, err := messagesFromLines(lines)
	if err != nil {
		return nil, err
	}
	n := len(msgs)
	if start < 0 {
		start += n
	}
	if end <= 0 {
		end = n
	}
	if start < 0 {
		start = 0
	}
	if end > n {
		end = n
	}
	if start >= end {
		return nil, nil
	}
	return msgs[start:end], nil
}

// snapshotHistory captures one committed view across metadata and the segments.
// Decoding the copied lines does not need either store lock.
func (r *ConversationRepository) snapshotHistory(convID string, includeSealed bool) (metaRecord, [][]byte, error) {
	if err := validID(convID); err != nil {
		return metaRecord{}, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return metaRecord{}, nil, err
	}
	defer unlock()

	meta, err := r.readMeta(convID)
	if err != nil {
		return metaRecord{}, nil, err
	}
	sealedCount := 0
	if includeSealed {
		sealedCount = meta.SealedSegments
	}
	lines, err := r.readMessageLines(convID, sealedCount)
	return meta, lines, err
}

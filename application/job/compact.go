package job

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	toolplan "github.com/jahrulnr/nusashell/infrastructure/service/tool/plan"
)

// compactAttempts bounds the checkpoint dialogue — a model that cannot
// produce the handoff in a few tries fails the compaction, not the turn
// forever.
const compactAttempts = 3

// compactInputShare is the part of the model's input allowance a refit
// handoff request may fill (percent); the rest absorbs the estimate's
// error. The first attempt is not sized by it — that request sends the
// turn's prefix whole so the provider can reuse its cache — this share
// sizes the ladder a provider refusal (or an estimate beyond the real
// allowance) falls back to.
const compactInputShare = 85

// compactOutputClips are the per-call output budgets (bytes) the handoff
// input steps down through when the history does not fit: the checkpoint
// needs what each tool call did and found, not every byte it printed.
var compactOutputClips = []int{8000, 2000, 500}

// fitCompactionInput returns the history the handoff call reads, made to
// fit by fits: whole when it fits; else with tool outputs clipped step by
// step; else, at the tightest clip, without its oldest messages — a
// leading checkpoint stays, since it carries everything before it — and
// a note saying how many were left out. Messages are whole units: a tool
// output rides inside its call's message, so no pair is split.
func fitCompactionInput(history []entity.Message, fits func([]entity.Message) bool) ([]entity.Message, error) {
	if fits(history) {
		return history, nil
	}
	var clipped []entity.Message
	for _, n := range compactOutputClips {
		clipped = make([]entity.Message, len(history))
		for i, m := range history {
			clipped[i] = m.WithToolOutputBudget(n)
		}
		if fits(clipped) {
			return clipped, nil
		}
	}
	head := 0
	if len(clipped) > 0 && clipped[0].Role() == enum.RoleUser && clipped[0].UserType().SystemPayload() {
		head = 1 // an earlier checkpoint
	}
	for drop := 1; head+drop < len(clipped); drop++ {
		note, err := entity.NewMessage(enum.RoleUser, fmt.Sprintf(
			"[%d earlier messages are left out of this request because the conversation no longer fits the context window. Write the checkpoint from what is shown.]", drop))
		if err != nil {
			return nil, err
		}
		note.SetUserType(enum.LLMUserTypeSystem)
		fitted := append(append(slices.Clone(clipped[:head]), note), clipped[head+drop:]...)
		if fits(fitted) {
			return fitted, nil
		}
	}
	// Nothing smaller is left to try: send the newest message alone and
	// let the provider decide.
	return clipped[len(clipped)-1:], nil
}

// compact folds the live history into a checkpoint: the model writes the
// handoff on a scratch conversation carrying the room's whole call surface
// (its own transcript, never persisted), then the sealed prefix drops and
// the continue template becomes the new head of the live tail.
// onEvent is the turn's stream when the fold runs inside a turn — the
// fold can take a whole provider call, so the owner is told it is
// happening. A manual compaction passes nil.
func (d Deps) compact(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, prov *aggregate.Provider, model entity.Model, svc dservice.TextModelService, keepTail int, onEvent event.TurnEventHandler) error {
	if d.Turns != nil {
		d.Turns.BeginFold(convID)
		defer d.Turns.EndFold(convID)
	}
	if onEvent != nil {
		onEvent(event.NewStatusEvent(enum.TurnStatusCompacting, 0))
	}
	summary := d.SummaryTool
	if summary == nil {
		return apperror.New(500, "compaction unavailable", fmt.Errorf("no summary tool injected"))
	}
	prefix := conv.Messages()
	// The handoff is a second provider request: a scoped turn's replay
	// filter applies here too, or memory and workspace records the primary
	// replay hid would be written into the checkpoint.
	if allow := contactReplayFilter(ctx, driver); allow != nil {
		prefix = slices.Clone(prefix)
		for i, message := range prefix {
			prefix[i] = message.WithoutToolCalls(allow)
		}
	}
	// Whole-message hiding applies on the same terms: a head reminder a
	// confined turn never saw must not be paraphrased into the checkpoint
	// the whole room later reads.
	if keep := contactMessageFilter(ctx); keep != nil {
		kept := make([]entity.Message, 0, len(prefix))
		for _, message := range prefix {
			if keep(message) {
				kept = append(kept, message)
			}
		}
		prefix = kept
	}
	instruction, err := entity.NewMessage(enum.RoleUser, prompt.UserPrompt("compaction"))
	if err != nil {
		return err
	}
	instruction.SetUserType(enum.LLMUserTypeSystem)
	// The handoff is a scratch conversation (its own transcript plus the
	// room's whole call surface — the same list the turn sends, so the
	// provider sees a byte-identical tools array and the first chunk
	// reuses the turn's cached prefix), sized to the model: a budget of
	// zero (no known window) sends the history whole. Only the summary
	// executor is the fold's; a turn's summary call is refused in
	// dispatch, and the fold's own loop refuses every other tool name.
	list := roomToolSchemas(ctx, conv, driver, summary, d.FusionHasCritic(ctx, conv)).wire
	// The fold encodes the room's history exactly as the turn does: the
	// catalog model plus what this room proved the provider refuses, so a
	// refused attachment folds to the same placeholder the turn sent.
	providerID := ""
	if prov != nil {
		providerID = prov.ID()
	}
	wire := conv.ModelInRoom(providerID, model.ApplyUnknownContextDefaults())
	allowance := wire.CompactionInputAllowance()
	budget := allowance * compactInputShare / 100
	scratchOf := func(history []entity.Message) (*aggregate.Conversation, error) {
		s, err := aggregate.NewConversation(convID)
		if err != nil {
			return nil, err
		}
		s.SetSystemPrompt(conv.SystemPrompt())
		// The bound pair lands before the workspace: a changed environment
		// or target clears the stored cwd, and the scratch keeps its source's.
		if err := s.SetEnvironment(conv.Environment(), conv.EnvironmentTargetID()); err != nil {
			return nil, err
		}
		s.SetWorkspace(conv.Workspace())
		for _, m := range history {
			s.Append(m)
		}
		s.Append(instruction)
		s.SetTools(list)
		return s, nil
	}
	sanitizer, canSanitize := svc.(dservice.CompactionSanitizer)
	fitted := func() (*aggregate.Conversation, error) {
		// A refit gives up the cached prefix, and reasoning signed over the
		// unedited history no longer verifies: it goes.
		input := prefix
		if canSanitize {
			input = sanitizer.SanitizeCompactedTail(prefix)
			if len(input) != len(prefix) {
				return nil, apperror.New(500, "compaction sanitizer changed history length",
					fmt.Errorf("got %d messages, want %d", len(input), len(prefix)))
			}
		}
		// The images go too. A provider counts them apart from tokens, and its
		// refusal does not always say which limit was hit; the checkpoint is
		// written from what the thread said about them.
		input = slices.Clone(input)
		for i, m := range input {
			input[i] = m.WithoutImages()
		}
		history, err := fitCompactionInput(input, func(h []entity.Message) bool {
			s, err := scratchOf(h)
			return err != nil || budget <= 0 || s.EstimatedTokens() <= budget
		})
		if err != nil {
			return nil, err
		}
		return scratchOf(history)
	}
	// The first attempt sends the prefix exactly as the turn sends it —
	// the same system prompt, the same messages whole with their reasoning,
	// the compaction instruction appended as a user message — so a provider that cached the turn's prefix
	// can reuse it instead of paying for the whole history again. Only a
	// prefix whose estimate exceeds the model's real input allowance at
	// all goes straight to the refit ladder: a request the provider must
	// refuse has no prefix worth caching, and compactInputShare stays the
	// refit/413 target rather than a reason to rewrite this request.
	scratch, err := scratchOf(prefix)
	if err != nil {
		return err
	}
	maxImages := wire.MaxImages()
	if (allowance > 0 && scratch.EstimatedTokens() > allowance) ||
		(maxImages > 0 && scratch.MediaCount(enum.ModalityImage) > maxImages) {
		if scratch, err = fitted(); err != nil {
			return err
		}
	}

	bearer, err := d.credential(ctx, prov)
	if err != nil {
		return err
	}
	// The scratch dialogue should answer with a single summary tool call,
	// but a plain-text answer is accepted — a model that ignores the
	// mandate still produced a checkpoint, which beats failing into a
	// 413 loop.
	checkpoint, err := func() (string, error) {
		stripped := false
		for range compactAttempts {
			if err := ctx.Err(); err != nil {
				return "", apperror.New(408, "compaction canceled", err)
			}
			before := len(scratch.Messages())
			reply, sendErr := svc.Send(valueobject.WithCallPurpose(ctx, enum.CallPurposeCompact), scratch, prov, bearer.Token, bearer.AccountID, wire, nil)
			scratch.ApplyReply(reply)
			if sendErr != nil {
				// The provider counts differently than the estimate:
				// believe it, and send a smaller handoff.
				if apperror.As(sendErr).StatusCode() == 413 && budget > 1 {
					budget /= 2
					if scratch, err = fitted(); err != nil {
						return "", err
					}
					continue
				}
				// A provider that refuses the replayed reasoning would refuse
				// every later turn as well, and this fold is what clears it:
				// ask once more without the reasoning.
				if apperror.As(sendErr).StatusCode() == 400 && canSanitize && !stripped {
					stripped = true
					if scratch, err = fitted(); err != nil {
						return "", err
					}
					continue
				}
				return "", sendErr
			}
			msgs := scratch.Messages()
			if len(msgs) == before {
				return "", apperror.New(500, "compaction adapter produced no message", fmt.Errorf("service appended 0 messages"))
			}
			last := &msgs[len(msgs)-1]
			pending := pendingCalls(*last)
			if len(pending) == 0 {
				if text := strings.TrimSpace(last.Content()); text != "" {
					return text, nil
				}
				continue // an empty message deserves another attempt, not a checkpoint
			}
			for _, call := range pending {
				if call.Name() != summary.Schema().Name() {
					_ = last.SetToolOutput(call.ID(), "error: only the summary tool is available")
					continue
				}
				if res, err := summary.Execute(ctx, call, nil); err == nil {
					return res.Text, nil
				}
				_ = last.SetToolOutput(call.ID(), "error: the text field must hold the checkpoint")
			}
		}
		return "", apperror.New(500, "compaction failed", fmt.Errorf("model produced no checkpoint in %d attempts", compactAttempts))
	}()
	if err != nil {
		return err
	}

	// Keep the most recent messages live; the checkpoint is written for
	// exactly this tail plus it. Tool outputs ride inside their call's
	// message in this domain, so a message boundary cannot split a
	// call/result pair. The boundary does not depend on the checkpoint
	// text, so it is computed before the checkpoint message: the anchor
	// reads what this fold seals.
	dropBefore := len(conv.Messages()) - keepTail
	if dropBefore <= 0 {
		// Callers guard foldability, but a checkpoint that seals nothing
		// is noise — refuse rather than write an empty segment.
		return apperror.New(500, "nothing to compact", fmt.Errorf("dropBefore %d over %d messages", dropBefore, len(conv.Messages())))
	}

	// The anchor the checkpoint carries forward by code, never through the
	// model's summary: the requests the room was given, read from what this
	// fold seals under the same message view the fold sends, and the newest
	// plan the fold's visible history recorded — the newest call whose
	// input parses wins; an unparseable one loses to an older valid call.
	var plan []valueobject.PlanStep
	planFound := false
	for i := len(prefix) - 1; i >= 0 && !planFound; i-- {
		calls := prefix[i].ToolCalls()
		for _, call := range slices.Backward(calls) {
			if call.Name() != toolplan.ToolName {
				continue
			}
			if steps, err := toolplan.ParseSteps(call.Input()); err == nil {
				plan, planFound = steps, true
				break
			}
		}
	}
	sealedVisible := conv.Messages()[:dropBefore]
	if keep := contactMessageFilter(ctx); keep != nil {
		kept := make([]entity.Message, 0, len(sealedVisible))
		for _, message := range sealedVisible {
			if keep(message) {
				kept = append(kept, message)
			}
		}
		sealedVisible = kept
	}
	anchor := entity.NextCheckpointAnchor(sealedVisible, plan, planFound)

	anchorText := ""
	if len(anchor.Requests) > 0 {
		anchorText += strings.Replace(prompt.UserPrompt("compacted-requests"), "{{requests}}", anchor.RequestsText(), 1)
	}
	if len(anchor.Plan) > 0 {
		anchorText += strings.Replace(prompt.UserPrompt("compacted-plan"), "{{plan}}", anchor.PlanText(), 1)
	}
	next, err := entity.NewMessage(enum.RoleUser,
		strings.NewReplacer("{{checkpoint_anchor}}", anchorText, "{{compacted_summaries}}", checkpoint).Replace(prompt.UserPrompt("compacted-continue")))
	if err != nil {
		return err
	}
	// The checkpoint is a system payload the UI draws as a boundary: it keeps
	// every system handling and gains its own provenance on the wire.
	next.SetUserType(enum.LLMUserTypeCompaction)
	if anchor.Set() {
		next.SetCheckpointAnchor(anchor)
	}

	tail := conv.Messages()[dropBefore:]
	if sanitizer, ok := svc.(dservice.CompactionSanitizer); ok {
		tail = sanitizer.SanitizeCompactedTail(tail)
	}
	if len(tail) != len(conv.Messages())-dropBefore {
		return apperror.New(500, "compaction sanitizer changed retained tail",
			fmt.Errorf("got %d messages, want %d", len(tail), len(conv.Messages())-dropBefore))
	}
	sealed := slices.Clone(conv.Messages()[:dropBefore])
	if err := d.Convs.Compact(ctx, convID, next, dropBefore, tail); err != nil {
		return err
	}
	conv.Compact(next, dropBefore, tail)
	d.Heads.Forget(convID)
	// Handoff spend merges only after the fold commits — a failed
	// Compact must not persist usage against an unchanged history.
	conv.AddUsage(scratch.Usage())
	if err := d.Convs.Save(ctx, conv); err != nil {
		return err
	}
	if d.OnCompacted != nil {
		d.OnCompacted(convID, sealed)
	}
	return nil
}

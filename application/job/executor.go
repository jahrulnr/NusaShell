package job

import (
	"cmp"
	"context"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ActiveBinding is the kind and identifiers a turn is using while it runs.
// A projection reads this instead of the binding a later turn will store.
type ActiveBinding struct {
	Kind       enum.Runtime
	AgentID    string
	ProviderID string
	ModelID    string
}

// resolvedRoute is a harness turn's provider call. An agent turn leaves it empty.
type resolvedRoute struct {
	prov                *aggregate.Provider
	model               entity.Model
	svc                 dservice.TextModelService
	providerID, modelID string
	// fallback is set when this turn runs on a configured role while the
	// room's stored binding stays untouched.
	fallback *valueobject.BindingFallbackNotice
}

// turnExecutor is one runtime's resolution, execution, and session rescue.
// Send, Edit, and Resume ask it. They do not switch on the kind.
type turnExecutor interface {
	refuse(effort *enum.Effort, upstream *string) error
	rejectEnvironment(conv *aggregate.Conversation) error
	resolve(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, providerID, modelID string, opts *SendOptions) (resolvedRoute, error)
	run(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, user entity.Message, rt resolvedRoute, onEvent event.TurnEventHandler, box *SteeringInput, origin valueobject.TurnOrigin, askedModel string) error
	commit(conv *aggregate.Conversation, rt resolvedRoute, opts SendOptions)
	// rememberFresh stores what a new room keeps from its first send, before
	// the first write: the resolved route, and the picks that ride it.
	rememberFresh(conv *aggregate.Conversation, rt resolvedRoute, opts SendOptions)
	retire(d Deps, convID, prevAgent, prevSession string, conv *aggregate.Conversation)
	retireUnconditionally() bool
	followUpRelay() bool
	snapshot(conv *aggregate.Conversation, askedProvider, askedModel string) ActiveBinding
	edit(ctx context.Context, d Deps, j *Edit, conv *aggregate.Conversation, driver EnvironmentDriver, sealed bool, prevAgent, prevSession string, onEvent event.TurnEventHandler) error
	resume(ctx context.Context, d Deps, j *Resume, conv *aggregate.Conversation, driver EnvironmentDriver, onEvent event.TurnEventHandler) error
	// replace runs the reply guard's replacement round — one more turn
	// prompted by the feedback line a withheld channel reply left in the
	// room. It resolves what the job's own turn would have resolved; it
	// does not save.
	replace(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, line entity.Message, opts *SendOptions, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin, askedModel string) error
}

func executorFor(kind enum.Runtime) (turnExecutor, error) {
	switch kind {
	case enum.RuntimeHarness:
		return harnessExec{}, nil
	case enum.RuntimeAgent:
		return agentExec{}, nil
	case enum.RuntimeStudio:
		return studioExec{}, nil
	default:
		return nil, apperror.New(500, "unknown runtime", fmt.Errorf("%s", kind))
	}
}

type harnessExec struct{}

func (harnessExec) refuse(effort *enum.Effort, upstream *string) error {
	return AgentPickRefusal(enum.RuntimeHarness, effort, upstream)
}

func (harnessExec) rejectEnvironment(*aggregate.Conversation) error { return nil }

func (harnessExec) resolve(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, providerID, modelID string, opts *SendOptions) (resolvedRoute, error) {
	prov, model, svc, fallback, err := d.resolveHarnessWithFallback(ctx, convID, conv, driver, providerID, modelID, opts)
	if err != nil {
		return resolvedRoute{}, err
	}
	if opts == nil {
		opts = &SendOptions{}
	}
	if len(conv.Messages()) == 0 && opts.Effort == "" && conv.Effort() == "" && !d.ThreadsEffort.IsUnset() {
		opts.Effort = d.ThreadsEffort
	}
	if err := d.applySelection(ctx, &model, conv, *opts); err != nil {
		return resolvedRoute{}, err
	}
	return resolvedRoute{prov: prov, model: model, svc: svc, providerID: prov.ID(), modelID: model.ID(), fallback: fallback}, nil
}

func (harnessExec) run(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, user entity.Message, rt resolvedRoute, onEvent event.TurnEventHandler, box *SteeringInput, origin valueobject.TurnOrigin, _ string) error {
	return d.runTurn(ctx, convID, conv, driver, rt.prov, rt.model, rt.svc, onEvent, box, origin)
}

func (harnessExec) commit(conv *aggregate.Conversation, rt resolvedRoute, opts SendOptions) {
	if rt.fallback == nil {
		conv.SetProviderID(rt.providerID)
		conv.SetModelID(rt.modelID)
	}
	rememberSelection(conv, opts)
}

func (harnessExec) rememberFresh(conv *aggregate.Conversation, rt resolvedRoute, opts SendOptions) {
	conv.SetProviderID(rt.providerID)
	conv.SetModelID(rt.modelID)
	rememberSelection(conv, opts)
}

func (harnessExec) retire(d Deps, convID, prevAgent, prevSession string, conv *aggregate.Conversation) {
	d.retireAgentSession(convID, prevAgent, prevSession, conv)
}

func (harnessExec) retireUnconditionally() bool { return false }

func (harnessExec) followUpRelay() bool { return false }

func (harnessExec) snapshot(conv *aggregate.Conversation, askedProvider, askedModel string) ActiveBinding {
	if askedProvider == "" {
		askedProvider = conv.ProviderID()
	}
	if askedModel == "" {
		askedModel = conv.ModelID()
	}
	return ActiveBinding{Kind: enum.RuntimeHarness, ProviderID: askedProvider, ModelID: askedModel}
}

func (h harnessExec) edit(ctx context.Context, d Deps, j *Edit, conv *aggregate.Conversation, driver EnvironmentDriver, sealed bool, _, _ string, onEvent event.TurnEventHandler) error {
	convID := j.ConvID()
	prov, model, svc, fallback, err := d.resolveHarnessWithFallback(ctx, convID, conv, driver, j.ProviderID, j.ModelID, &j.Opts)
	if err != nil {
		return err
	}
	if err := d.applySelection(ctx, &model, conv, j.Opts); err != nil {
		return err
	}
	workspace := ""
	if j.Opts.Workspace != "" {
		if driver.Workspace() == nil {
			return apperror.New(500, "environment workspace unavailable", nil)
		}
		root, err := driver.Workspace().CheckRoot(j.Opts.Workspace)
		if err != nil {
			return apperror.New(400, "invalid conversation workspace", err)
		}
		workspace = root
	}
	// The owner's UserPromptSubmit hooks judge an edited message like a sent
	// one, before the rewrite is stored (ADR-0023 §6): a block changes
	// nothing and ends the edit with the hook's reason. One snapshot then
	// serves the rest of the turn runTurn starts.
	ctx = d.bindHooks(ctx, convID, model.ID(), TurnWorkspace(conv, driver), driver.Machine())
	if ht := hookTurnFrom(ctx); ht != nil {
		if herr := ht.userPrompt(ctx, j.Input.Text, onEvent); herr != nil {
			return herr
		}
	}
	if err := d.Convs.RewriteFrom(ctx, convID, j.MsgID, j.Input); err != nil {
		return err
	}
	if sealed {
		conv, err = d.Convs.Load(ctx, convID)
		if err != nil {
			return err
		}
		if err := comboTurnFrom(ctx).rebind(conv); err != nil {
			return err
		}
	}
	if workspace != "" {
		conv.SetWorkspace(workspace)
	}
	extra, err := d.applyProject(ctx, conv)
	if err != nil {
		return err
	}
	ctx = dservice.WithExtraFolders(ctx, extra)
	j.room = conv
	user := *conv.Last()
	if err := comboTurnFrom(ctx).announce(ctx, conv, onEvent, false, false); err != nil {
		return err
	}
	if fallback != nil {
		if err := d.appendBindingFallbackNotice(ctx, convID, conv, *fallback); err != nil {
			return err
		}
	}
	j.fact.dispatched(prov.ID(), model.ID(), fallback != nil, prov.ServiceKind())
	rt := resolvedRoute{prov: prov, model: model, svc: svc, providerID: prov.ID(), modelID: model.ID(), fallback: fallback}
	err = d.runTurn(ctx, convID, conv, driver, prov, model, svc, onEvent, j.mailbox(), j.Opts.Origin)
	return d.settleTurn(ctx, comboRun{conv: conv, driver: driver, user: user, onEvent: onEvent, box: j.mailbox(), origin: j.Opts.Origin, fact: j.fact}, h, rt, j.Opts, err)
}

func (h harnessExec) resume(ctx context.Context, d Deps, j *Resume, conv *aggregate.Conversation, driver EnvironmentDriver, onEvent event.TurnEventHandler) error {
	convID := j.ConvID()
	prov, model, svc, fallback, err := d.resolveHarnessWithFallback(ctx, convID, conv, driver, j.ProviderID, j.ModelID, &j.Opts)
	if err != nil {
		return err
	}
	if err := d.applySelection(ctx, &model, conv, j.Opts); err != nil {
		return err
	}
	user := turnInput(conv)
	if err := comboTurnFrom(ctx).announce(ctx, conv, onEvent, false, false); err != nil {
		return err
	}
	if fallback != nil {
		if err := d.appendBindingFallbackNotice(ctx, convID, conv, *fallback); err != nil {
			return err
		}
	}
	j.fact.dispatched(prov.ID(), model.ID(), fallback != nil, prov.ServiceKind())
	rt := resolvedRoute{prov: prov, model: model, svc: svc, providerID: prov.ID(), modelID: model.ID(), fallback: fallback}
	err = d.runTurn(ctx, convID, conv, driver, prov, model, svc, onEvent, j.mailbox(), j.Opts.Origin)
	return d.settleTurn(ctx, comboRun{conv: conv, driver: driver, user: user, onEvent: onEvent, box: j.mailbox(), origin: j.Opts.Origin, fact: j.fact}, h, rt, j.Opts, err)
}

func (harnessExec) replace(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, _ entity.Message, opts *SendOptions, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin, _ string) error {
	prov, model, svc, _, err := d.resolveHarnessWithFallback(ctx, convID, conv, driver, "", "", opts)
	if err != nil {
		return err
	}
	if opts == nil {
		opts = &SendOptions{}
	}
	if err := d.applySelection(ctx, &model, conv, *opts); err != nil {
		return err
	}
	return d.runTurn(ctx, convID, conv, driver, prov, model, svc, onEvent, nil, origin)
}

type agentExec struct{}

func (agentExec) refuse(effort *enum.Effort, upstream *string) error {
	return AgentPickRefusal(enum.RuntimeAgent, effort, upstream)
}

func (agentExec) rejectEnvironment(conv *aggregate.Conversation) error {
	if !conv.Environment().RunsAgents() {
		return RoomMoveError(aggregate.ErrAgentNeedsLocal, "")
	}
	return nil
}

func (agentExec) resolve(context.Context, Deps, string, *aggregate.Conversation, EnvironmentDriver, string, string, *SendOptions) (resolvedRoute, error) {
	return resolvedRoute{}, nil
}

func (agentExec) run(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, user entity.Message, _ resolvedRoute, onEvent event.TurnEventHandler, box *SteeringInput, origin valueobject.TurnOrigin, askedModel string) error {
	return d.runAgentTurn(ctx, convID, conv, driver, user, onEvent, box, origin, askedModel)
}

func (agentExec) commit(*aggregate.Conversation, resolvedRoute, SendOptions) {}

// rememberFresh writes nothing: an agent turn resolves no route, and the
// room already holds its model — from the fusion's lead side or the
// owner's pick.
func (agentExec) rememberFresh(*aggregate.Conversation, resolvedRoute, SendOptions) {}

func (agentExec) retire(d Deps, convID, prevAgent, prevSession string, conv *aggregate.Conversation) {
	d.retireAgentSession(convID, prevAgent, prevSession, conv)
}

func (agentExec) retireUnconditionally() bool { return true }

func (agentExec) followUpRelay() bool { return true }

func (agentExec) snapshot(conv *aggregate.Conversation, _, askedModel string) ActiveBinding {
	if askedModel == "" {
		askedModel = conv.ModelID()
	}
	return ActiveBinding{Kind: enum.RuntimeAgent, AgentID: conv.AgentID(), ModelID: askedModel}
}

func (a agentExec) edit(ctx context.Context, d Deps, j *Edit, conv *aggregate.Conversation, driver EnvironmentDriver, sealed bool, prevAgent, prevSession string, onEvent event.TurnEventHandler) error {
	convID, ct := j.ConvID(), comboTurnFrom(ctx)
	// The owner's UserPromptSubmit hooks judge an edited message like a sent
	// one, before the rewrite is stored (ADR-0023 §6, §8): a block changes
	// nothing and ends the edit with the hook's reason.
	ctx = d.bindHooks(ctx, convID, cmp.Or(j.ModelID, conv.ModelID()), TurnWorkspace(conv, driver), driver.Machine())
	if ht := hookTurnFrom(ctx); ht != nil {
		if herr := ht.userPrompt(ctx, j.Input.Text, onEvent); herr != nil {
			return herr
		}
	}
	if err := d.Convs.RewriteFrom(ctx, convID, j.MsgID, j.Input); err != nil {
		return err
	}
	if sealed {
		var err error
		if conv, err = d.Convs.Load(ctx, convID); err != nil {
			return err
		}
		conv.ForgetAgentSession()
		if _, _, err := applyPendingSelection(ctx, d, conv, onEvent); err != nil {
			return err
		}
		if err := d.bindSide(ctx, conv, &j.ProviderID, &j.ModelID, &j.Opts); err != nil {
			return err
		}
		if err := ct.rebind(conv); err != nil {
			return err
		}
	}
	j.room = conv
	user := *conv.Last()
	if ct != nil {
		// A member that is no agent may have to go on with this turn, and its
		// file tools need the project's folders.
		extra, err := d.applyProject(ctx, conv)
		if err != nil {
			return err
		}
		ctx = dservice.WithExtraFolders(ctx, extra)
		if err := ct.announce(ctx, conv, onEvent, false, false); err != nil {
			return err
		}
	}
	j.fact.dispatched("", "", false, enum.ServiceUnknown)
	err := d.runAgentTurn(ctx, convID, conv, driver, user, onEvent, j.mailbox(), j.Opts.Origin, "")
	if ct == nil {
		d.retireAgentSession(convID, prevAgent, prevSession, conv)
	}
	return d.settleTurn(ctx, comboRun{conv: conv, driver: driver, user: user, onEvent: onEvent, box: j.mailbox(), origin: j.Opts.Origin, fact: j.fact}, a, resolvedRoute{}, j.Opts, err)
}

func (a agentExec) resume(ctx context.Context, d Deps, j *Resume, conv *aggregate.Conversation, driver EnvironmentDriver, onEvent event.TurnEventHandler) error {
	// Hook reminders stored after the owner's message are not the message,
	// and neither is the interrupted assistant output a failed attempt
	// left — a steer fold or a partial reply. Both are skipped to find
	// the line this resume re-answers; the reminders are sent again after
	// it (ADR-0023 §8). A completed answer is not skipped: its turn
	// already replied, and there is nothing to retry.
	msgs := conv.Messages()
	idx := len(msgs) - 1
	ct := comboTurnFrom(ctx)
	for idx >= 0 && ((msgs[idx].Role() == enum.RoleUser && msgs[idx].Reminder()) ||
		(msgs[idx].Role() == enum.RoleAssistant && msgs[idx].FinishReason() == enum.FinishReasonInterrupted) ||
		// On a combo another member may have done finished work in this turn.
		// The turn is still open: an answered one never reaches a resume.
		(ct != nil && (msgs[idx].Role() != enum.RoleUser || !msgs[idx].UserType().AnswersPrompt()))) {
		idx--
	}
	if idx < 0 {
		return apperror.New(409, "nothing to retry — send a new message to the agent", nil)
	}
	last := msgs[idx]
	if last.Role() != enum.RoleUser || !(last.Editable() || last.Chat().Set()) {
		return apperror.New(409, "nothing to retry — send a new message to the agent", nil)
	}
	var again []entity.Message
	for _, m := range msgs[idx+1:] {
		// A completion-only reminder already delivered its occurrences —
		// the receipt is the proof — so Resume does not send it again.
		if m.Role() == enum.RoleUser && m.Reminder() && !(m.CompletionOnly() && len(m.CompletionReceipts()) > 0) {
			again = append(again, m)
		}
	}
	if err := ct.announce(ctx, conv, onEvent, false, false); err != nil {
		return err
	}
	if err := ct.takeUp(ctx, conv, last.ID()); err != nil {
		return err
	}
	j.fact.dispatched("", "", false, enum.ServiceUnknown)
	ctx = withHookResend(releasePause(ctx), again)
	err := d.runAgentTurn(ctx, j.ConvID(), conv, driver, last, onEvent, j.mailbox(), j.Opts.Origin, "")
	return d.settleTurn(ctx, comboRun{conv: conv, driver: driver, user: last, onEvent: onEvent, box: j.mailbox(), origin: j.Opts.Origin, fact: j.fact}, a, resolvedRoute{}, j.Opts, err)
}

func (agentExec) replace(ctx context.Context, d Deps, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, line entity.Message, _ *SendOptions, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin, askedModel string) error {
	return d.runAgentTurn(releasePause(ctx), convID, conv, driver, line, onEvent, nil, origin, askedModel)
}

package appagent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// OneShotRequest is one throwaway agent turn: a single prompt answered in a
// session that belongs to no room. The session carries only the given
// instructions and input — never thread history, the owner profile, MCP
// servers, or project context — and every permission request is answered
// from the side-effect-free set alone: read, search, fetch, and think are
// allowed, everything else is rejected. The session and its command
// report are discarded before the call returns, on success or failure.
type OneShotRequest struct {
	// AgentID names the configured agent to run.
	AgentID string
	// Model is the explicit agent model for the turn; "" keeps the
	// session's own choice.
	Model string
	// Options are session-option selections applied over the agent's
	// defaults, in order — agent.SessionOptions merges them, so an
	// already-merged selection list passes through unchanged.
	Options valueobject.ConfigSelections
	// RestrictMode pins the most restrictive session mode the agent
	// offers when Options name none — the ceiling a throwaway session
	// should not exceed. A mode the options name is kept.
	RestrictMode bool
	// Workspace is the directory the agent works in.
	Workspace string
	// Instructions replace the standing session guidance for the call.
	Instructions string
	// User is the one user message the agent answers.
	User string
}

// OneShotResult is what the agent answered: the trimmed reply text, the
// agent that ran, the model the reply reports ("" when it reports none),
// the reply's finish reason, and the usage and cost the agent reported.
type OneShotResult struct {
	AgentID string
	Model   string
	Text    string
	Finish  enum.FinishReason
	// Usage is the tokens the agent reported for the turn; zero when it
	// reports none.
	Usage valueobject.Usage
	// CostUSD is the dollar cost the agent reported, nil when it reports
	// none.
	CostUSD *float64
	// Telemetry is what was measured beside the report: the timings, the
	// streamed amount, and the raw counters.
	Telemetry valueobject.AgentTurnTelemetry
}

// OneShot runs req against agents through runtime and returns the agent's
// answer. A missing runtime is a 503; a missing agent propagates the
// store's error; an agent that answers nothing usable is a 502. A failed
// prompt's result still carries the model, usage, and cost the agent
// reported: the tokens were spent.
func OneShot(ctx context.Context, agents drepo.Agent, runtime dservice.AgentRuntime, req OneShotRequest) (OneShotResult, error) {
	if agents == nil || runtime == nil {
		return OneShotResult{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	agent, err := agents.Load(ctx, req.AgentID)
	if err != nil {
		return OneShotResult{}, err
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		return OneShotResult{}, err
	}
	defer func() {
		if conv.AgentSession() != "" {
			runtime.Discard(context.WithoutCancel(ctx), agent, conv.ID(), conv.AgentSession())
		}
		// The runtime keeps each session's slash-command report on disk,
		// keyed by conversation; a one-shot's report would outlive it.
		runtime.DeleteCommands(context.WithoutCancel(ctx), conv.ID())
	}()

	options := agent.SessionOptions(req.Options)
	if req.RestrictMode {
		if _, picked := req.Options.Value("mode"); !picked {
			// The probe asks for the modes of the model the turn will run:
			// the explicit pick, else the merged options' model.
			model := req.Model
			if model == "" {
				model, _ = options.Value("model")
			}
			options = pinRestrictiveMode(ctx, runtime, agent, conv.ID(), model, options)
		}
	}

	input, err := entity.NewMessage(enum.RoleUser, req.User)
	if err != nil {
		return OneShotResult{}, err
	}
	conv.Append(input)
	// The finished event's telemetry names the model the agent says it
	// served with, and carries the usage and cost it reported; the reply
	// author's model stands in when it reports none.
	var served string
	var usage valueobject.Usage
	var costUSD *float64
	var telemetry valueobject.AgentTurnTelemetry
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventFinished {
			return
		}
		if ev.AgentTelemetry().Model != "" {
			served = ev.AgentTelemetry().Model
		}
		usage = ev.Usage()
		costUSD = ev.CostUSD()
		telemetry = ev.AgentTelemetry()
	}
	err = runtime.Prompt(ctx, dservice.AgentPrompt{
		Agent: agent, Conversation: conv, Workspace: req.Workspace, Inputs: []entity.Message{input},
		Model: req.Model, Options: options, Instructions: req.Instructions,
	}, onEvent, oneShotApprove)
	spent := OneShotResult{AgentID: agent.ID(), Model: served, Usage: usage, CostUSD: costUSD, Telemetry: telemetry}
	if err != nil {
		return spent, err
	}
	last := conv.Last()
	if last == nil || last.Role() != enum.RoleAssistant || strings.TrimSpace(last.Content()) == "" {
		return spent, apperror.New(502, "the agent gave no answer", nil)
	}
	model := last.Author().ModelID
	if served != "" {
		model = served
	}
	// The stored content runs the text around a tool call together. What the
	// agent wrote after a call is a new paragraph, so a heading there stays one.
	var text strings.Builder
	called := false
	for _, part := range last.Parts() {
		switch part.Kind {
		case entity.MessagePartToolCall:
			called = true
		case entity.MessagePartText:
			if called && text.Len() > 0 {
				text.WriteString("\n\n")
			}
			called = false
			text.WriteString(part.Text)
		}
	}
	if text.Len() == 0 {
		text.WriteString(last.Content())
	}
	return OneShotResult{AgentID: agent.ID(), Model: model, Text: strings.TrimSpace(text.String()), Finish: last.FinishReason(),
		Usage: usage, CostUSD: costUSD, Telemetry: telemetry}, nil
}

// oneShotApprove allows the side-effect-free actions and rejects every
// other request, whatever approval policy the agent was configured with.
func oneShotApprove(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
	var (
		answer valueobject.ApprovalOption
		ok     bool
	)
	if req.Action().SideEffectFree() {
		answer, ok = req.AllowAnswer()
		if !ok {
			return "", fmt.Errorf("the agent offered no allowing answer")
		}
	} else {
		answer, ok = req.RejectAnswer()
		if !ok {
			return "", fmt.Errorf("the agent offered no rejecting answer")
		}
	}
	return answer.ID, nil
}

// restrictiveModeOrder is the preference order for the session mode a
// throwaway call pins: the most read-only offering first.
var restrictiveModeOrder = []string{"read-only", "readonly", "ask", "plan"}

// pinRestrictiveMode rewrites options' "mode" pick to the most restrictive
// value the agent's session offers. A probe that fails leaves the options
// as configured — the approval callback still bounds what the session may
// do, and the prompt itself reports a dead agent.
func pinRestrictiveMode(ctx context.Context, runtime dservice.AgentRuntime, agent *aggregate.Agent, conversationID, model string, options valueobject.ConfigSelections) valueobject.ConfigSelections {
	offered, _, _, err := runtime.Options(ctx, agent, conversationID, model)
	if err != nil {
		return options
	}
	for _, opt := range offered {
		if opt.ID != "mode" {
			continue
		}
		for _, want := range restrictiveModeOrder {
			matched := ""
			for _, choice := range opt.Choices {
				if strings.EqualFold(choice.Value, want) {
					matched = choice.Value
					break
				}
			}
			if matched == "" {
				continue
			}
			if i := slices.IndexFunc(options, func(pick valueobject.ConfigSelection) bool { return pick.ID == "mode" }); i >= 0 {
				options[i].Value = matched
			} else {
				options = append(options, valueobject.ConfigSelection{ID: "mode", Value: matched})
			}
			return options
		}
		return options
	}
	return options
}

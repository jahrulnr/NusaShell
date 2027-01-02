package appconversation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	appcombo "github.com/jahrulnr/nusashell/application/combo"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// TextCall is one run of a one-shot text task (enum.TextTask): the task
// says which prompt, purpose, and time limit apply; the call adds only what
// differs per use.
type TextCall struct {
	Task enum.TextTask
	// Variant picks the task's prompt for this call — enhance's field kind,
	// memory's step; "" for a task with one prompt.
	Variant string
	// ConversationID names the room the call serves: it labels the usage
	// record and binds the local-models-only gate to the room's project.
	// "" for a call that serves no room.
	ConversationID string
	// User is the one user message the model answers.
	User string
	// Target names the runtime for a task that is not served by the utility
	// role; it must be nil for one that is.
	Target *TextTarget
}

// TextTarget is the runtime a task names itself: a provider and its model,
// or an agent with an optional model pick and session options.
type TextTarget struct {
	Provider string
	Agent    string
	// Model is the provider's model, or the agent's model pick ("" keeps
	// the agent's own choice).
	Model string
	// Effort is the reasoning effort of a provider's model; unset keeps the
	// model's own.
	Effort enum.Effort
	// AgentOptions are session-option selections applied over the agent's
	// defaults. A mode among them is kept; without one the runner pins the
	// most restrictive mode the agent offers.
	AgentOptions valueobject.ConfigSelections
	// Workspace is the directory an agent works in; "" uses the utility
	// workspace.
	Workspace string
}

// TextAnswer is what the task's model answered: the trimmed text, and for
// an agent the agent that ran and the model it reported.
type TextAnswer struct {
	Text    string
	AgentID string
	Model   string
}

// textTaskTimeout is the task's time limit — a variable so a test can prove
// the limit without waiting minutes. Production keeps the task's own.
var textTaskTimeout = enum.TextTask.Timeout

// ErrUtilityBusy is the cause of the 409 a utility-role call answers while
// another call holds the utility agent's slot. A caller that would rather
// skip than fail (a thread title) tests for it with errors.Is.
var ErrUtilityBusy = errors.New("the utility agent is busy")

// utilityAgentSlot is the process-wide one-slot gate on utility agent
// calls: a throwaway ACP session is expensive to start, so a second
// caller never queues behind the first. Only utility-role calls take it —
// a web search or a greeting names its own agent.
var utilityAgentSlot sync.Mutex

// RunText runs one text task and answers the model's text. It is the one
// place a one-shot feature reaches a model: it picks the runtime (the
// utility role, or the target the task names), holds the utility agent's
// slot, applies the task's time limit, refuses an answer cut at the output
// limit or withheld by the model's filter, records the call under the
// task's own purpose, and maps the failures.
//
// Errors: no utility model assigned is 409 utility_unassigned; a busy
// utility agent is 409 wrapping ErrUtilityBusy; a utility agent that cannot
// serve is a bounded 409 (never a fallback to another runtime); the task's
// time limit is a 504; a cut or withheld answer is a 502. A task that names
// its own runtime gets that runtime's own error, which is what the owner
// must read.
func (app *ConversationApp) RunText(ctx context.Context, call TextCall) (TextAnswer, error) {
	var target TextTarget
	if call.Task.ServedByUtility() {
		if call.Target != nil {
			return TextAnswer{}, apperror.New(500, fmt.Sprintf("the %s task runs on the utility role and names no runtime", call.Task), nil)
		}
		role := app.utilityRole()
		switch {
		case role.Agent != "":
			target = TextTarget{Agent: role.Agent, Model: role.AgentModel}
		case role.Provider != "" && role.Model != "":
			target = TextTarget{Provider: role.Provider, Model: role.Model}
		default:
			return TextAnswer{}, apperror.NewCoded(409, ErrCodeUtilityUnassigned, "no utility model is assigned — Settings → Models", nil)
		}
	} else {
		if call.Target == nil || (call.Target.Agent == "") == (call.Target.Provider == "") {
			return TextAnswer{}, apperror.New(500, fmt.Sprintf("the %s task must name a provider or an agent", call.Task), nil)
		}
		target = *call.Target
	}
	if combo := valueobject.ComboOf(target.Provider, target.Model); combo != "" {
		return app.comboText(ctx, call, combo)
	}
	answer, err := app.runTarget(ctx, call, target)
	if err != nil {
		return TextAnswer{}, utilityAgentError(call, target, err)
	}
	return answer, nil
}

// comboText runs a text task on a model combo (ADR-0028): each member gets
// the task's own time limit, and the next one is asked when it fails.
func (app *ConversationApp) comboText(ctx context.Context, call TextCall, comboID string) (TextAnswer, error) {
	deps := app.depsSnapshot()
	if deps.Combos == nil {
		return TextAnswer{}, apperror.New(503, "model combos unavailable", nil)
	}
	projectID := ""
	if call.ConversationID != "" {
		info, err := deps.Convs.Info(ctx, call.ConversationID)
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return TextAnswer{}, err
		}
		projectID = info.ProjectID
	}
	walk, err := deps.Combos.Start(ctx, comboID, deps.ComboPlace(ctx, enum.EnvironmentLocal, valueobject.RoomMarks{}, projectID), appcombo.Need{})
	if err != nil {
		return TextAnswer{}, err
	}
	for {
		m, ok := walk.Next()
		if !ok {
			return TextAnswer{}, walk.Exhausted(err)
		}
		b := m.Binding()
		target := TextTarget{Provider: b.ProviderID(), Model: b.ModelID(), Effort: m.Effort()}
		if b.Kind() == enum.RuntimeAgent {
			target = TextTarget{Agent: b.AgentID(), Model: b.AgentModel(), AgentOptions: m.Options()}
		}
		var answer TextAnswer
		if answer, err = app.runTarget(ctx, call, target); err == nil {
			return answer, nil
		}
		if ctx.Err() != nil {
			return TextAnswer{}, err
		}
		reason, ok := appjob.ComboReasonOf(err)
		switch {
		case errors.Is(err, ErrUtilityBusy), !ok && b.Kind() == enum.RuntimeAgent:
			// The one utility slot is taken, or the agent could not be run
			// at all: another member is no worse off.
			reason = enum.ComboFailed
		case !ok && apperror.As(err).StatusCode() < 500:
			// The provider or its model is gone, or its key does not resolve.
			reason = enum.ComboCredential
		case !ok:
			return TextAnswer{}, err
		}
		walk.Failed(m, reason)
	}
}

// runTarget runs a text task on one runtime and answers that runtime's own
// error.
func (app *ConversationApp) runTarget(ctx context.Context, call TextCall, target TextTarget) (TextAnswer, error) {
	if target.Agent != "" && call.Task.ServedByUtility() {
		if !utilityAgentSlot.TryLock() {
			return TextAnswer{}, apperror.New(409, "the utility agent is busy — retry", ErrUtilityBusy)
		}
		defer utilityAgentSlot.Unlock()
	}

	system := prompt.SystemPrompt(call.Task.Prompt(call.Variant))
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, textTaskTimeout(call.Task))
	defer cancel()
	ctx = valueobject.WithCallPurpose(ctx, call.Task.Purpose())

	var answer TextAnswer
	var err error
	if target.Agent != "" {
		answer, err = app.textAgent(ctx, parent, call, target, system)
	} else {
		out, genErr := app.depsSnapshot().GenerateText(ctx, call.ConversationID, target.Provider, target.Model, target.Effort, system, call.User)
		err = genErr
		if err == nil {
			err = unusableFinish(out.Finish)
		}
		if err != nil {
			err = deadlineError(ctx, parent, call.Task, err)
		}
		answer = TextAnswer{Text: out.Text, Model: target.Model}
	}
	if err != nil {
		return TextAnswer{}, err
	}
	return answer, nil
}

// textAgent runs one throwaway agent turn for a text task and records its
// model_calls row against the calling room. The provider path records its
// row in the text service, under the purpose ctx carries.
func (app *ConversationApp) textAgent(ctx, parent context.Context, call TextCall, target TextTarget, system string) (TextAnswer, error) {
	deps := app.depsSnapshot()
	attempted := target.Model
	if attempted == "" {
		attempted, _ = target.AgentOptions.Value("model")
	}
	if deps.Agents == nil || deps.AgentRuntime == nil {
		return TextAnswer{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	workspace := target.Workspace
	if workspace == "" {
		workspace = app.utilityWorkspace
	}
	start := time.Now()
	// The call serves the named room (its title, a commit message, a search
	// inside its turn): bind the id so the local-models-only gate reads the
	// room's project — an agent is refused only where the room's own
	// project switched on.
	if call.ConversationID != "" {
		ctx = dservice.WithConversationID(ctx, call.ConversationID)
	}
	res, err := appagent.OneShot(ctx, deps.Agents, deps.AgentRuntime, appagent.OneShotRequest{
		AgentID: target.Agent, Model: target.Model, Options: target.AgentOptions, RestrictMode: true,
		Workspace: workspace, Instructions: system, User: call.User,
	})
	if err == nil {
		err = unusableFinish(res.Finish)
	}
	if err != nil {
		err = deadlineError(ctx, parent, call.Task, err)
	}
	app.recordAgentCall(ctx, call.ConversationID, target.Agent, attempted, call.Task.Purpose(), start, res, err)
	if err != nil {
		return TextAnswer{}, err
	}
	return TextAnswer{Text: res.Text, AgentID: res.AgentID, Model: res.Model}, nil
}

// utilityAgentError is what the caller of a text task reads when its runtime
// failed.
func utilityAgentError(call TextCall, target TextTarget, err error) error {
	if target.Agent != "" {
		// A configured utility agent that cannot serve is a broken role, not
		// an upstream to retry around: the caller gets a bounded 409 and
		// nothing falls back to another runtime. Cancellation, the time
		// limit, an unusable answer, and a genuinely unavailable runtime
		// keep their own answers; the cause stays wrapped for logs and the
		// recorded row. A task that named its own agent passes the agent's
		// error through: that is what the owner must read.
		if !call.Task.ServedByUtility() || errors.Is(err, ErrUtilityBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, errUnusableAnswer) || apperror.As(err).StatusCode() == 503 {
			return err
		}
		return apperror.New(409, fmt.Sprintf("the utility agent %q cannot serve — check Settings → Models", target.Agent), err)
	}
	return err
}

// unusableFinish refuses an answer the model did not finish: one cut at
// its output limit, or one its filter withheld. Either is a failure, not
// text, on both runtimes.
func unusableFinish(finish enum.FinishReason) error {
	switch finish {
	case enum.FinishReasonLength:
		return apperror.New(502, "the model's answer was cut at its output limit", errUnusableAnswer)
	case enum.FinishReasonContentFilter:
		return apperror.New(502, "the model withheld its answer (content filter)", errUnusableAnswer)
	}
	return nil
}

// errUnusableAnswer marks the runner's own refusal of a finished call's
// answer, so the utility agent's cannot-serve 409 never swallows it.
var errUnusableAnswer = errors.New("unusable answer")

// deadlineError turns the task's own time limit into the 504 every task
// answers; a caller's shorter deadline or cancel passes through unchanged.
func deadlineError(ctx, parent context.Context, task enum.TextTask, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
		return apperror.New(504, fmt.Sprintf("the model did not answer within %s", textTaskTimeout(task)), err)
	}
	return err
}

// recordAgentCall writes an agent one-shot's telemetry row. Recording never
// breaks the caller — a failed insert is dropped, and the row rides
// WithoutCancel so a canceled call still lands. res is what the agent
// reported and what was measured beside it, on a failed call too.
func (app *ConversationApp) recordAgentCall(ctx context.Context, convID, agentID, attempted string, purpose enum.CallPurpose, start time.Time, res appagent.OneShotResult, callErr error) {
	deps := app.depsSnapshot()
	if deps.Calls == nil {
		return
	}
	model := res.Model
	if model == "" {
		model = attempted
	}
	row := valueobject.ModelCall{
		At:             start,
		ConversationID: convID,
		Runtime:        enum.RuntimeAgent,
		RuntimeID:      agentID,
		Model:          model,
		// An agent call has no provider endpoint to classify.
		Service: enum.ServiceUnknown,
		Purpose: purpose,
		CostUSD: res.CostUSD,
		// Agent rows keep the catalog estimate: when the agent reports
		// no cost, a public price list may fill it.
		EstimateEligible: true,
		DurationMS:       time.Since(start).Milliseconds(),
	}
	row.CountAgentPrompt(res.Usage, res.Telemetry)
	if callErr != nil {
		appErr := apperror.As(callErr)
		row.Failed = true
		row.StatusCode = appErr.StatusCode()
		row.ErrorKind = apperror.TelemetryKind(callErr)
		row.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	_ = deps.Calls.Record(context.WithoutCancel(ctx), row)
}

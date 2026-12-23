package appconversation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// GenerateUsage asks an explicitly named provider model for one
// plain-text answer and answers the tokens it reported — the caller
// (the guard, ADR-0015 §4) names the model itself; no role lookup
// happens here.
func (app *ConversationApp) GenerateUsage(ctx context.Context, convID, providerID, modelID, system, user string) (string, valueobject.Usage, error) {
	return app.depsSnapshot().GenerateUsage(ctx, convID, providerID, modelID, system, user)
}

// titleInputRunes bounds the owner's line the utility model reads; the
// start of a message says what it is about.
const titleInputRunes = 2000

// titleMaxRunes bounds a generated title.
const titleMaxRunes = 80

// titleMaxWords is the most words a title can have. A longer answer is the
// model replying to the message instead of naming it.
const titleMaxWords = 12

// UtilityRole is what the utility source resolves to on each use: an
// agent (with an optional model pick) or a provider and model. Exactly
// one runtime is named; an empty role turns utility tasks off.
type UtilityRole struct {
	// Agent names the configured agent the one-shot runs on; "" selects
	// the provider pair below.
	Agent string
	// AgentModel is the explicit model the agent runs the one-shot on;
	// "" keeps the agent's own choice.
	AgentModel string
	Provider   string
	Model      string
}

// utilityAgentSlot is the process-wide one-slot gate on utility agent
// calls: a throwaway ACP session is expensive to start, so a second
// caller never queues behind the first.
var utilityAgentSlot sync.Mutex

// UseUtility sets where the utility model comes from. fn is read on each
// use, so a change in Settings applies at once; nil or an empty role
// turns utility tasks off.
func (app *ConversationApp) UseUtility(fn func() UtilityRole) {
	app.mu.Lock()
	app.utility = fn
	app.mu.Unlock()
}

func (app *ConversationApp) utilityRole() UtilityRole {
	app.mu.Lock()
	utility := app.utility
	app.mu.Unlock()
	role := UtilityRole{}
	if utility != nil {
		role = utility()
	}
	return role
}

// Utility asks the utility model for one plain-text answer: no tools, no
// history, nothing kept. Without a utility model it is a 409; a busy
// utility agent is a bounded 409 too — Git and memory inherit it through
// here rather than blocking behind another call's session.
func (app *ConversationApp) Utility(ctx context.Context, convID, system, user string) (string, error) {
	role := app.utilityRole()
	if role.Agent != "" {
		if !utilityAgentSlot.TryLock() {
			return "", apperror.New(409, "the utility agent is busy — retry", nil)
		}
		defer utilityAgentSlot.Unlock()
		return app.utilityAgent(ctx, convID, role, enum.CallPurposeUtility, system, user)
	}
	if role.Provider == "" || role.Model == "" {
		return "", apperror.New(409, "no utility model is assigned — Settings → Models", nil)
	}
	return app.depsSnapshot().Generate(ctx, convID, role.Provider, role.Model, system, user)
}

// utilityAgent runs one throwaway agent turn for a utility task and
// records its model_calls row against the calling room. The slot is the
// caller's: Utility holds it and answers busy, AutoTitle holds it and
// skips.
func (app *ConversationApp) utilityAgent(ctx context.Context, convID string, role UtilityRole, purpose enum.CallPurpose, system, user string) (string, error) {
	deps := app.depsSnapshot()
	if deps.Agents == nil || deps.AgentRuntime == nil {
		return "", apperror.New(503, "agent runtime unavailable", nil)
	}
	start := time.Now()
	res, err := appagent.OneShot(ctx, deps.Agents, deps.AgentRuntime, appagent.OneShotRequest{
		AgentID: role.Agent, Model: role.AgentModel, RestrictMode: true,
		Workspace: app.utilityWorkspace, Instructions: system, User: user,
	})
	app.recordUtilityCall(ctx, convID, role.Agent, res.Model, role.AgentModel, purpose, start, err)
	if err != nil {
		// A configured utility agent that cannot serve is a broken role,
		// not an upstream to retry around: the caller gets a bounded 409
		// and nothing falls back to another runtime. Cancellation and a
		// genuinely unavailable runtime keep their own answers; the cause
		// stays wrapped for logs and the recorded row.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			apperror.As(err).StatusCode() == 503 {
			return "", err
		}
		return "", apperror.New(409, fmt.Sprintf("the utility agent %q cannot serve — check Settings → Models", role.Agent), err)
	}
	return res.Text, nil
}

// recordUtilityCall writes the one-shot's telemetry row. Recording never
// breaks the caller — a failed insert is dropped, and the row rides
// WithoutCancel so a canceled turn still lands.
func (app *ConversationApp) recordUtilityCall(ctx context.Context, convID, agentID, reported, attempted string, purpose enum.CallPurpose, start time.Time, callErr error) {
	deps := app.depsSnapshot()
	if deps.Calls == nil {
		return
	}
	model := reported
	if model == "" {
		model = attempted
	}
	call := valueobject.ModelCall{
		At:             start,
		ConversationID: convID,
		Runtime:        enum.RuntimeAgent,
		RuntimeID:      agentID,
		Model:          model,
		Purpose:        purpose,
		DurationMS:     time.Since(start).Milliseconds(),
	}
	if callErr != nil {
		appErr := apperror.As(callErr)
		call.Failed = true
		call.StatusCode = appErr.StatusCode()
		call.ErrorKind = apperror.TelemetryKind(callErr)
		call.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	_ = deps.Calls.Record(context.WithoutCancel(ctx), call)
}

// UtilityWindow answers the assigned utility model's window and max output in
// tokens: the owner's usable window when set, else the catalog maximum; 0
// means the catalog does not know, so the caller applies its own fallback.
// 409 like Utility when none is assigned; an agent has no catalog window, so
// it answers unknown. Callers sizing a request to the model read this instead
// of assuming a window.
func (app *ConversationApp) UtilityWindow(ctx context.Context) (window, maxOutput int, err error) {
	role := app.utilityRole()
	if role.Agent != "" {
		return 0, 0, nil
	}
	if role.Provider == "" || role.Model == "" {
		return 0, 0, apperror.New(409, "no utility model is assigned — Settings → Models", nil)
	}
	prov, err := app.depsSnapshot().Providers.Load(ctx, role.Provider)
	if err != nil {
		return 0, 0, err
	}
	model, ok := prov.Model(role.Model)
	if !ok {
		return 0, 0, nil
	}
	if out := model.MaxOutputTokens(); out != nil {
		maxOutput = *out
	}
	window = model.ContextWindow()
	if usable, ok := model.UsableContextWindow(); ok {
		window = usable
	}
	return window, maxOutput, nil
}

// AutoTitle names a thread after the owner's first line, using the
// utility model. It does nothing (and answers nil) when no utility model
// is set, when the thread is past its first turn, or when its title is
// no longer the one taken from the first message — the owner renamed
// it, and that stays. A title is never worth failing anything over:
// callers log the error and keep the default title.
func (app *ConversationApp) AutoTitle(ctx context.Context, convID string) error {
	role := app.utilityRole()
	if role.Agent == "" && (role.Provider == "" || role.Model == "") {
		return nil
	}
	deps := app.depsSnapshot()
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil {
		return err
	}
	var asked string
	users := 0
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType().OwnerInput() {
			users++
			if users == 1 {
				asked = m.Content()
			}
		}
	}
	// The default title is the first message's head, normalized by
	// SetTitle (see the send job and the aggregate's title rule). An
	// agent-provided title already adopted on the room is not default, so
	// the fallback call never runs twice for one thread.
	if users != 1 || !conv.TitleIsDefault() {
		return nil
	}
	// The title names the owner's task, so the model reads the owner's
	// line alone: the assistant's reply can carry harness or profile
	// vocabulary the owner never wrote, and a title quotes owner words
	// only. An empty line keeps the default title rather than asking the
	// model to invent one.
	line := clip(asked, titleInputRunes)
	if line == "" {
		return nil
	}
	// The line travels quoted inside an instruction: sent bare as the user
	// turn, a small model answers it instead of naming it.
	input := strings.Replace(prompt.UserPrompt("title"), "{{message}}", line, 1)
	var raw string
	if role.Agent != "" {
		// A title is never worth queueing behind another utility call:
		// a busy agent leaves the default title standing.
		if !utilityAgentSlot.TryLock() {
			return nil
		}
		defer utilityAgentSlot.Unlock()
		text, err := app.utilityAgent(ctx, convID, role, enum.CallPurposeTitle, prompt.SystemPrompt("title"), input)
		if err != nil {
			return err
		}
		raw = text
	} else {
		var err error
		raw, err = deps.Generate(valueobject.WithCallPurpose(ctx, enum.CallPurposeTitle), convID, role.Provider, role.Model, prompt.SystemPrompt("title"), input)
		if err != nil {
			return err
		}
	}
	title := cleanTitle(raw)
	if title == "" {
		return nil
	}
	from := conv.Title()
	// Annotate announces the changed room itself — the notice belongs to the
	// mutation, not to each caller of it.
	_, err = app.Annotate(ctx, convID, Annotation{Title: &title, IfTitle: &from})
	return err
}

// cleanTitle keeps the first line of a model's answer, without the
// quotes, Markdown, or closing period models add despite being asked not
// to, and bounds its length. A sentence-long answer is no title and comes
// back empty, so the thread keeps its default one.
func cleanTitle(raw string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(raw), "\n")
	line = strings.TrimLeft(line, "#*-> ")
	line = strings.TrimPrefix(line, "Title:")
	line = strings.TrimFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'`*_“”‘’.", r)
	})
	if len(strings.Fields(line)) > titleMaxWords {
		return ""
	}
	return clip(line, titleMaxRunes)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

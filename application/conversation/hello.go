package appconversation

import (
	"context"
	"regexp"
	"strings"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// helloTimeout is the agent probe's budget: the wizard's proof call must
// never outlive it, and an abandoned request cancels it sooner through
// the request context.
const helloTimeout = 90 * time.Second

// helloMaxRunes bounds the greeting the wizard shows.
const helloMaxRunes = 280

// helloLanguage admits a BCP 47 tag's shape; anything else greets in
// English — a malformed tag must never reach the model as an instruction.
var helloLanguage = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{1,8}){0,3}$`)

// HelloInput names who to greet: a provider with its model, or an agent
// (ModelID "" keeps the agent's own default).
type HelloInput struct {
	ProviderID string
	AgentID    string
	ModelID    string
	Language   string // BCP 47 tag; absent or malformed means "en"
}

// HelloResult is the model's own greeting and how long it took.
type HelloResult struct {
	Reply   string
	Latency time.Duration
}

// Hello asks one connected model or agent for its first words — the
// wizard's proof that it really answers, which a model list is not. One
// billed call, recorded as utility; no conversation is stored.
func (app *ConversationApp) Hello(ctx context.Context, in HelloInput) (HelloResult, error) {
	providerID := strings.TrimSpace(in.ProviderID)
	agentID := strings.TrimSpace(in.AgentID)
	modelID := strings.TrimSpace(in.ModelID)
	language := strings.TrimSpace(in.Language)
	if !helloLanguage.MatchString(language) {
		language = "en"
	}
	if providerID != "" && agentID != "" {
		return HelloResult{}, apperror.New(400, "name a provider or an agent, not both", nil)
	}
	if providerID == "" && agentID == "" {
		return HelloResult{}, apperror.New(400, "name a provider or an agent", nil)
	}
	if providerID != "" && modelID == "" {
		return HelloResult{}, apperror.New(400, "name a model of the provider", nil)
	}

	parent := ctx
	ctx, cancel := context.WithTimeout(parent, helloTimeout)
	defer cancel()
	// A greeting is owner-typed text with no room and no project behind
	// it: it declares no project content for the local-models-only gate.
	ctx = dservice.WithoutProjectContent(ctx)

	start := time.Now()
	user := "Language: " + language
	var raw string
	var err error
	if providerID != "" {
		raw, err = app.depsSnapshot().Generate(ctx, "", providerID, modelID, prompt.SystemPrompt("hello"), user)
	} else {
		deps := app.depsSnapshot()
		// Not utilityAgent: its failure rewrite points at Settings →
		// Models, and here the owner must read the agent's own error.
		res, oneErr := appagent.OneShot(ctx, deps.Agents, deps.AgentRuntime, appagent.OneShotRequest{
			AgentID: agentID, Model: modelID, RestrictMode: true,
			Workspace: app.utilityWorkspace, Instructions: prompt.SystemPrompt("hello"), User: user,
		})
		app.recordUtilityCall(ctx, "", agentID, res.Model, modelID, enum.CallPurposeUtility, start, res.Usage, res.CostUSD, oneErr)
		raw, err = res.Text, oneErr
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			return HelloResult{}, apperror.New(408, "no answer within 90 seconds", err)
		}
		return HelloResult{}, err
	}

	reply := strings.Join(strings.Fields(raw), " ")
	if reply == "" {
		return HelloResult{}, apperror.New(502, "the model answered with nothing", nil)
	}
	if r := []rune(reply); len(r) > helloMaxRunes {
		reply = string(r[:helloMaxRunes-1]) + "…"
	}
	return HelloResult{Reply: reply, Latency: time.Since(start)}, nil
}

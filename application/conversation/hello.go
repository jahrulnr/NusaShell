package appconversation

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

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
// billed call, recorded as hello; no conversation is stored. The task's
// time limit (enum.TextTaskHello) answers 504; an abandoned request
// cancels the call sooner.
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

	// A greeting is owner-typed text with no room and no project behind
	// it: it declares no project content for the local-models-only gate.
	ctx = dservice.WithoutProjectContent(ctx)
	target := &TextTarget{Provider: providerID, Model: modelID}
	if agentID != "" {
		target = &TextTarget{Agent: agentID, Model: modelID}
	}
	start := time.Now()
	answer, err := app.RunText(ctx, TextCall{Task: enum.TextTaskHello, User: "Language: " + language, Target: target})
	if err != nil {
		return HelloResult{}, err
	}
	raw := answer.Text

	reply := strings.Join(strings.Fields(raw), " ")
	if reply == "" {
		return HelloResult{}, apperror.New(502, "the model answered with nothing", nil)
	}
	if r := []rune(reply); len(r) > helloMaxRunes {
		reply = string(r[:helloMaxRunes-1]) + "…"
	}
	return HelloResult{Reply: reply, Latency: time.Since(start)}, nil
}

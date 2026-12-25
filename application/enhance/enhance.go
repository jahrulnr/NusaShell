// Package appenhance rewrites one of the owner's instruction texts — a
// persona, a project's instructions, the guard's instructions, a contact
// brief, an automation prompt — with the utility model. It stores nothing:
// the owner reads the rewrite in the form and saves it there.
package appenhance

import (
	"context"
	"strings"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// Text asks the utility model for one plain answer — the seam thread
// titles and Git's commit message use — *appconversation.ConversationApp
// satisfies it.
type Text interface {
	Utility(ctx context.Context, convID, system, user string) (string, error)
}

// App is the instruction-rewrite use case.
type App struct {
	text Text
}

// New builds the use case over the utility model.
func New(text Text) *App {
	return &App{text: text}
}

const (
	// enhanceTimeout bounds one rewrite waiting on the utility model.
	enhanceTimeout = 2 * time.Minute
	// enhanceNameRunes bounds the name the model reads as context.
	enhanceNameRunes = 200
)

// Enhance answers a rewrite of text for the field kind names. name is what
// the text belongs to, as context for the model only. projectID names the
// project the text belongs to when it has one — a project's instructions or
// an automation prompt inside it — so the local-models-only gate can refuse
// a cloud utility model for that content; "" declares owner-typed text.
func (a *App) Enhance(ctx context.Context, kind enum.EnhanceKind, text, name, projectID string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", apperror.New(400, "there is no text to enhance", nil)
	}
	limit := aggregate.InstructionLimitOf(kind)
	if !limit.Fits(text) {
		return "", apperror.New(400, "the text is longer than this field allows ("+limit.String()+"); shorten it first", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, enhanceTimeout)
	defer cancel()
	system := prompt.SystemPrompt("enhance-" + kind.String())

	var user strings.Builder
	if name = strings.Join(strings.Fields(name), " "); name != "" {
		if r := []rune(name); len(r) > enhanceNameRunes {
			name = string(r[:enhanceNameRunes])
		}
		user.WriteString("Name: " + name + "\n")
	}
	user.WriteString("Length limit: " + limit.String() + "\n\nDraft:\n" + text)

	if projectID != "" {
		ctx = dservice.WithContentOf(ctx, projectID)
	} else {
		ctx = dservice.WithoutProjectContent(ctx)
	}
	answer, err := a.text.Utility(ctx, "", system, user.String())
	if err != nil {
		return "", appconversation.UtilityError(err)
	}
	// A draft that is itself fenced or quoted keeps its marks: the model's
	// matching marks are content, not wrapping. Anything else unwraps.
	if appconversation.UnwrapAnswer(text) == text {
		answer = appconversation.UnwrapAnswer(answer)
	} else {
		answer = strings.TrimSpace(answer)
	}
	if answer == "" {
		return "", apperror.New(502, "the utility model gave no text", nil)
	}
	if !limit.Fits(answer) {
		return "", apperror.New(502, "the enhanced text is longer than this field allows ("+limit.String()+"); try again, or shorten your text", nil)
	}
	return answer, nil
}

package appconversation

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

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

// ErrCodeUtilityUnassigned is the stable code of the 409 a utility call
// answers when no utility model is assigned, so a client can point to
// Settings → Models without reading the message.
const ErrCodeUtilityUnassigned = "utility_unassigned"

// UtilityError maps a failed utility call for a caller that answers a
// request: the deadline is a 504 and a cancel a 408; every other error
// passes through unchanged.
func UtilityError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return apperror.New(504, "the utility model did not answer in time", err)
	case errors.Is(err, context.Canceled):
		return apperror.New(408, "the request was canceled", err)
	}
	return err
}

// UnwrapAnswer strips the code fence or quotation marks a model wrapped
// around a plain-text answer.
func UnwrapAnswer(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 6 && strings.HasPrefix(s, "```") && strings.HasSuffix(s, "```") {
		inner := s[3 : len(s)-3]
		if first, rest, found := strings.Cut(inner, "\n"); found && languageWord(first) {
			inner = rest
		}
		s = strings.TrimSpace(inner)
	}
	if first, size := utf8.DecodeRuneInString(s); isQuote(first) {
		if last, lsize := utf8.DecodeLastRuneInString(s); isQuote(last) && len(s) > size+lsize {
			// The marks are the answer's wrapper only when the same mark
			// does not appear inside: `"a" and "b"` keeps its quotes.
			inner := s[size : len(s)-lsize]
			if !strings.ContainsRune(inner, first) && !strings.ContainsRune(inner, last) {
				s = strings.TrimSpace(inner)
			}
		}
	}
	return s
}

// languageWord reports whether a fence's first line only names a language, or
// names none.
func languageWord(line string) bool {
	for _, r := range strings.TrimSpace(line) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+-._", r) {
			return false
		}
	}
	return true
}

func isQuote(r rune) bool {
	return strings.ContainsRune(`"'“”‘’`, r)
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
		return 0, 0, apperror.NewCoded(409, ErrCodeUtilityUnassigned, "no utility model is assigned — Settings → Models", nil)
	}
	deps := app.depsSnapshot()
	if combo := valueobject.ComboOf(role.Provider, role.Model); combo != "" {
		// Any member may answer, so a request has to fit the smallest one.
		if deps.Combos == nil {
			return 0, 0, nil
		}
		_, members, err := deps.Combos.Usable(ctx, combo, dservice.ComboPlace{Agents: true})
		if err != nil {
			return 0, 0, err
		}
		for _, m := range members {
			if m.Binding().Kind() == enum.RuntimeAgent {
				continue
			}
			w, out := modelWindow(m.Model)
			window, maxOutput = smallest(window, w), smallest(maxOutput, out)
		}
		return window, maxOutput, nil
	}
	prov, err := deps.Providers.Load(ctx, role.Provider)
	if err != nil {
		return 0, 0, err
	}
	model, ok := prov.Model(role.Model)
	if !ok {
		return 0, 0, nil
	}
	window, maxOutput = modelWindow(model)
	return window, maxOutput, nil
}

// smallest is the smaller of two sizes, where 0 is unknown.
func smallest(a, b int) int {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// modelWindow is a model's usable window and its output limit, 0 where the
// catalog does not know.
func modelWindow(model entity.Model) (window, maxOutput int) {
	if out := model.MaxOutputTokens(); out != nil {
		maxOutput = *out
	}
	window = model.ContextWindow()
	if usable, ok := model.UsableContextWindow(); ok {
		window = usable
	}
	return window, maxOutput
}

// AutoTitle names a thread after the owner's first line, using the
// utility model. It does nothing (and answers nil) when no utility model
// is set, when the thread is past its first turn, or when its title is
// no longer the one taken from the first message — the owner renamed
// it, and that stays. A title is never worth failing anything over:
// callers log the error and keep the default title.
func (app *ConversationApp) AutoTitle(ctx context.Context, convID string) error {
	if role := app.utilityRole(); role.Agent == "" && (role.Provider == "" || role.Model == "") {
		return nil
	}
	conv, err := app.depsSnapshot().Convs.Load(ctx, convID)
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
	answer, err := app.RunText(ctx, TextCall{Task: enum.TextTaskTitle, ConversationID: convID, User: input})
	if errors.Is(err, ErrUtilityBusy) {
		// A title is never worth queueing behind another utility call: a
		// busy agent leaves the default title standing.
		return nil
	}
	if err != nil {
		return err
	}
	raw := answer.Text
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

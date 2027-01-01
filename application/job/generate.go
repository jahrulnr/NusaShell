package job

import (
	"context"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Generate asks a provider's model for one plain-text answer to a single
// instruction: no tools, no history, nothing persisted. Utility tasks
// such as naming a thread use it; convID only labels the call.
func (d Deps) Generate(ctx context.Context, convID, providerID, modelID, system, user string) (string, error) {
	text, _, err := d.GenerateUsage(ctx, convID, providerID, modelID, system, user)
	return text, err
}

// GenerateUsage is Generate that also answers the tokens the provider
// reported for the call.
func (d Deps) GenerateUsage(ctx context.Context, convID, providerID, modelID, system, user string) (string, valueobject.Usage, error) {
	if convID == "" {
		// A call with no room of its own records no conversation: the
		// scratch aggregate's generated id would read as a deleted thread.
		// It declares no project content only when the caller said so —
		// the gate refuses an undeclared call while a project is on.
		ctx = valueobject.WithCallRoom(ctx, "")
	} else {
		// The call may carry the named room's content (its title, a
		// utility prompt built from it): bind the id so the gate reads
		// the room's project, as runTurn does for a turn.
		ctx = dservice.WithConversationID(ctx, convID)
	}
	scratch, err := aggregate.NewConversation(convID)
	if err != nil {
		return "", valueobject.Usage{}, err
	}
	driver, err := d.environment(ctx, scratch)
	if err != nil {
		return "", valueobject.Usage{}, err
	}
	prov, model, svc, err := d.resolveProvider(ctx, convID, scratch, driver, providerID, modelID)
	if err != nil {
		return "", valueobject.Usage{}, err
	}
	scratch.SetSystemPrompt(system)
	msg, err := entity.NewMessage(enum.RoleUser, user)
	if err != nil {
		return "", valueobject.Usage{}, err
	}
	scratch.Append(msg)
	bearer, err := d.credential(ctx, prov)
	if err != nil {
		return "", scratch.Usage(), err
	}
	reply, sendErr := svc.Send(ctx, scratch, prov, bearer.Token, bearer.AccountID, model.ApplyUnknownContextDefaults(), nil)
	scratch.ApplyReply(reply)
	if sendErr != nil {
		return "", scratch.Usage(), sendErr
	}
	msgs := scratch.Messages()
	if len(msgs) < 2 {
		return "", scratch.Usage(), apperror.New(502, "the model gave no answer", fmt.Errorf("provider %s model %s appended nothing", providerID, modelID))
	}
	last := msgs[len(msgs)-1]
	if last.FinishReason() == enum.FinishReasonLength {
		return "", scratch.Usage(), apperror.New(502, "the model's answer was cut at its output limit", nil)
	}
	return strings.TrimSpace(last.Content()), scratch.Usage(), nil
}

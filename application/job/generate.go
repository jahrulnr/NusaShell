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

// GeneratedText is a provider's one plain-text answer: its text, why the
// model stopped, and the tokens the provider reported. Whether the finish
// makes the text usable is the caller's decision (the one-shot runner).
type GeneratedText struct {
	Text   string
	Finish enum.FinishReason
	Usage  valueobject.Usage
}

// GenerateText asks a provider's model for one plain-text answer to a
// single instruction: no tools, no history, nothing persisted. The one-shot
// runner (appconversation.RunText) is its only caller; convID only labels
// the call.
func (d Deps) GenerateText(ctx context.Context, convID, providerID, modelID string, effort enum.Effort, system, user string) (GeneratedText, error) {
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
		return GeneratedText{}, err
	}
	driver, err := d.environment(ctx, scratch)
	if err != nil {
		return GeneratedText{}, err
	}
	prov, model, svc, err := d.resolveProvider(ctx, convID, scratch, driver, providerID, modelID)
	if err != nil {
		return GeneratedText{}, err
	}
	if !effort.IsUnset() {
		model.SetEffort(effort)
	}
	// A single answer from a model this app runs on this computer goes
	// without the thinking a small model spends minutes on, unless the owner
	// set a level on the model.
	if prov.ID() == dservice.LlamaProviderID && model.Effort().IsUnset() {
		model.SetEffort(enum.EffortNone)
	}
	scratch.SetSystemPrompt(system)
	msg, err := entity.NewMessage(enum.RoleUser, user)
	if err != nil {
		return GeneratedText{}, err
	}
	scratch.Append(msg)
	bearer, err := d.credential(ctx, prov)
	if err != nil {
		return GeneratedText{Usage: scratch.Usage()}, err
	}
	reply, sendErr := svc.Send(ctx, scratch, prov, bearer.Token, bearer.AccountID, model.ApplyUnknownContextDefaults(), nil)
	scratch.ApplyReply(reply)
	if sendErr != nil {
		return GeneratedText{Usage: scratch.Usage()}, sendErr
	}
	msgs := scratch.Messages()
	if len(msgs) < 2 {
		return GeneratedText{Usage: scratch.Usage()}, apperror.New(502, "the model gave no answer", fmt.Errorf("provider %s model %s appended nothing", providerID, modelID))
	}
	last := msgs[len(msgs)-1]
	return GeneratedText{Text: strings.TrimSpace(last.Content()), Finish: last.FinishReason(), Usage: scratch.Usage()}, nil
}

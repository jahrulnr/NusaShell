// Package description adapts a text completion service to media description.
package description

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type Adapter struct {
	services map[enum.Style]dservice.TextModelService
}

func New(services map[enum.Style]dservice.TextModelService) *Adapter {
	return &Adapter{services: services}
}

func (a *Adapter) Describe(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, input dservice.Media, prompt string) (string, error) {
	style := model.WireStyle(prov.Style())
	if strings.HasPrefix(strings.ToLower(input.MediaType), "video/") && style != enum.StyleCompletion && style != enum.StyleGenerateContent {
		return "", apperror.New(409, "provider family "+style.String()+" does not support video attachments for descriptions", nil)
	}
	text := a.services[style]
	if text == nil {
		return "", errors.New("no text adapter for the media model's wire style")
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		return "", err
	}
	attachment, err := valueobject.NewAttachment("data:"+input.MediaType+";base64,"+encode(input.Data), input.MediaType)
	if err != nil {
		return "", err
	}
	if name := filepath.Base(input.Name); name != "" && name != "." && name != "/" {
		attachment.SetName(name)
	}
	user, err := entity.NewUserMessage(valueobject.UserInput{Text: prompt, Attachments: []valueobject.Attachment{attachment}})
	if err != nil {
		return "", err
	}
	conv.Append(user)
	// The conversation above exists for this one send; the call belongs to
	// the thread that asked.
	ctx = valueobject.WithCallRoom(ctx, dservice.ConversationID(ctx))
	reply, err := text.Send(ctx, conv, prov, key, accountID, model.ApplyUnknownContextDefaults(), nil)
	conv.ApplyReply(reply)
	if err != nil {
		return "", err
	}
	last := conv.Last()
	if last == nil || strings.TrimSpace(last.Content()) == "" {
		return "", errors.New("the vision model returned no description")
	}
	return strings.TrimSpace(last.Content()), nil
}

func encode(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}

var _ dservice.DescriptionModelService = (*Adapter)(nil)

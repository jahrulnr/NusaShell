package job

import (
	"context"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fallbackRole names the configured cover for an interactive owner send.
// Automation, machine follow-ups, and cross-thread/agentic work are excluded:
// a silent model substitution where no person is present is worse than failure.
func fallbackRole(models config.ModelsConfig, origin valueobject.TurnOrigin) (string, config.ModelRole, bool) {
	o, ok := origin.Normalized()
	if !ok {
		// A zero origin is the WebUI's older/direct application path: it is an
		// interactive send and takes the thread role.
		return "threads", models.Threads, true
	}
	switch o.Kind {
	case enum.TurnOriginWeb:
		return "threads", models.Threads, true
	case enum.TurnOriginChannel:
		return "chat", models.Chat, true
	}
	return "", config.ModelRole{}, false
}

// missingBinding classifies the stored harness binding after its ordinary
// resolution failed. Only provider/model absence is fallbackable; adapter or
// credential failures are not.
func (d Deps) missingBinding(ctx context.Context, providerID, modelID string) (enum.BindingStatus, bool) {
	if d.Providers == nil || providerID == "" || modelID == "" {
		return "", false
	}
	snap, err := d.Providers.Inspect(ctx, providerID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return enum.BindingMissingProvider, true
		}
		return "", false
	}
	if snap.Provider == nil {
		return "", false
	}
	if _, ok := snap.Provider.Model(modelID); !ok {
		return enum.BindingMissingModel, true
	}
	return "", false
}

// resolveHarnessWithFallback tries the room/effective binding first. Only a
// missing provider/model, an interactive web/channel origin, and an assigned
// provider+model role earn exactly one fallback attempt — an agent or fusion
// role is the other runtime kind, not a cover, and an incomplete role is
// never read as "reuse the room". Every other failure — including a fallback
// role that does not resolve — returns the original error.
func (d Deps) resolveHarnessWithFallback(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, providerID, modelID string, opts *SendOptions) (
	prov *aggregate.Provider, model entity.Model, svc dservice.TextModelService, notice *valueobject.BindingFallbackNotice, err error,
) {
	prov, model, svc, err = d.resolveProvider(ctx, convID, conv, driver, providerID, modelID)
	if err == nil {
		return prov, model, svc, nil, nil
	}
	if opts == nil || comboTurnFrom(ctx) != nil {
		// A combo brings its own stand-ins.
		return nil, model, nil, nil, err
	}
	// WebUI sends the picker values on every turn, so the room's stored ids
	// often arrive as explicit fields. That is still the room binding. A pick
	// that differs from it is a deliberate override and never falls back onto
	// a role the owner did not choose.
	if providerID != "" && providerID != conv.ProviderID() {
		return nil, model, nil, nil, err
	}
	if modelID != "" && modelID != conv.ModelID() {
		return nil, model, nil, nil, err
	}
	storedProvider, storedModel := conv.ProviderID(), conv.ModelID()
	reason, fallbackable := d.missingBinding(ctx, storedProvider, storedModel)
	if !fallbackable {
		return nil, model, nil, nil, err
	}
	roleName, role, interactive := fallbackRole(d.Models, opts.Origin)
	if !interactive || !role.Assigned() || role.Agent != "" || role.Fusion != "" || role.Provider == "" || role.Model == "" {
		return nil, model, nil, nil, err
	}
	fp, fm, fsvc, ferr := d.resolveRole(ctx, convID, conv, driver, role)
	if ferr != nil {
		return nil, model, nil, nil, err
	}
	record := &valueobject.BindingFallbackNotice{
		Reason: reason,
		Role:   roleName,
		From:   valueobject.BindingEndpoint{ProviderID: storedProvider, ModelID: storedModel},
		To:     valueobject.BindingEndpoint{ProviderID: fp.ID(), ModelID: fm.ID()},
	}
	return fp, fm, fsvc, record, nil
}

// resolveRole resolves the provider model a role stands in with. A role on a
// model combo stands in with the first of its models that can be called.
func (d Deps) resolveRole(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, role config.ModelRole) (*aggregate.Provider, entity.Model, dservice.TextModelService, error) {
	combo := valueobject.ComboOf(role.Provider, role.Model)
	if combo == "" {
		return d.resolveProvider(ctx, convID, conv, driver, role.Provider, role.Model)
	}
	if d.Combos == nil {
		return nil, entity.Model{}, nil, apperror.New(503, "model combos unavailable", nil)
	}
	place := d.ComboPlace(ctx, conv.Environment(), conv.Marks(), conv.ProjectID())
	place.Agents = false
	_, members, err := d.Combos.Usable(ctx, combo, place)
	if err != nil {
		return nil, entity.Model{}, nil, err
	}
	for _, m := range members {
		prov, model, svc, rerr := d.resolveProvider(ctx, convID, conv, driver, m.Binding().ProviderID(), m.Binding().ModelID())
		if rerr == nil {
			return prov, model, svc, nil
		}
		err = rerr
	}
	return nil, entity.Model{}, nil, err
}

// appendBindingFallbackNotice persists the one system line a fallback turn
// carries, before the assistant answer. The room binding is not touched.
func (d Deps) appendBindingFallbackNotice(ctx context.Context, convID string, conv *aggregate.Conversation, notice valueobject.BindingFallbackNotice) error {
	missing := notice.From.ProviderID + "/" + notice.From.ModelID
	running := notice.To.ProviderID + "/" + notice.To.ModelID
	content := fmt.Sprintf("This turn ran on %s from your %s setting. %s is no longer available; this room still points at it.", running, notice.Role, missing)
	_, err := d.appendFallbackLine(ctx, convID, conv, content, notice)
	return err
}

// appendFallbackLine stores the system line of a turn that does not run on
// the runtime it would have, with the record behind it.
func (d Deps) appendFallbackLine(ctx context.Context, convID string, conv *aggregate.Conversation, content string, notice valueobject.BindingFallbackNotice) (entity.Message, error) {
	msg, err := entity.NewMessage(enum.RoleUser, content)
	if err != nil {
		return entity.Message{}, err
	}
	msg.SetUserType(enum.LLMUserTypeSystem)
	msg.SetBindingFallback(notice)
	conv.Append(msg)
	_, err = d.Convs.AppendMessage(ctx, convID, msg)
	return msg, err
}

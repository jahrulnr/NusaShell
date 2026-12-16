// Package owner provides the owner profile hydration record: before each
// provider call the harness renders what the owner wrote in soul.md and
// user.md, and the turn re-records it only when it changed. The schema is
// ToolPermissionSystem — the model never calls it and cannot change it.
package owner

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Tool renders the profile record.
type Tool struct {
	profile  drepo.OwnerProfile
	timezone func() string
	// learned renders the learned about block that follows the record;
	// nil or an empty answer sends the record alone.
	learned func(ctx context.Context) (about, style string, err error)
	schema  valueobject.ToolSchema
}

// NewTool reads the profile from store; timezone names the owner's zone.
// learned supplies the learned-lines delivery blocks; nil delivers none.
func NewTool(store drepo.OwnerProfile, timezone func() string, learned func(ctx context.Context) (about, style string, err error)) (dservice.Tool, error) {
	if store == nil || timezone == nil {
		return nil, errors.New("owner profile store and time zone are required")
	}
	schema, err := valueobject.NewToolSchema("owner",
		"What the owner wrote: soul.md (the assistant they want) and user.md (who they are). Written by the harness before provider calls; never callable by the agent.",
		json.RawMessage(`{"type":"object","properties":{}}`), true, enum.ToolPermissionSystem)
	if err != nil {
		return nil, err
	}
	return &Tool{profile: store, timezone: timezone, learned: learned, schema: schema}, nil
}

func (t *Tool) Schema() valueobject.ToolSchema { return t.schema }

func (t *Tool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	user, soul, err := t.profile.Read(ctx)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	text := valueobject.ClipOwnerProfile(user, soul).Record(t.timezone())
	if t.learned != nil {
		about, _, err := t.learned(ctx)
		if err != nil {
			return dservice.ToolResult{}, err
		}
		if about != "" {
			text += "\n\n" + about
		}
	}
	return dservice.ToolResult{Text: text}, nil
}

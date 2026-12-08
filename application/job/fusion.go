package job

import (
	"context"
	"fmt"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// FusionTools are the lead's tools for its sidekick, as the model runtime
// names them. Only a room that leads a fusion is offered them.
var FusionTools = []string{dservice.ToolSidekick, dservice.ToolSidekickWait, dservice.ToolSidekickStop, dservice.ToolSidekickAnswer}

// conversationDeleteTool is the wire name the conversation server's delete
// tool reaches the model under ("conversation" prefix + "delete"). Only the
// resident room is offered it; the control gate stays the authority, so a
// stale schema still cannot delete.
const conversationDeleteTool = "conversation_delete"

// ResetSidekickForFusionChange ends the sidekick a fusion change leaves
// behind. The sidekick's context belongs to the fusion that opened it, not
// to whatever fusion the room picks next; keeping it would silently answer
// as the new fusion while running the old one. Re-picking the same fusion
// is not a change and keeps the context.
func ResetSidekickForFusionChange(ctx context.Context, d Deps, convID, before, after string) error {
	if before == after {
		return nil
	}
	if d.Sidekicks == nil {
		return fmt.Errorf("fusion sidekick lifecycle is unavailable")
	}
	return d.Sidekicks.ResetSidekick(ctx, convID)
}

// RoomTools is the call surface a harness room is offered: the driver's
// tools, without the fusion tools unless the room leads a fusion, plus the
// harness-owned ask_owner schema — which replaces any same-name external
// schema because the turn intercepts the call before an executor could
// run. A turn and the context meter read it here, so they agree on what
// the model sees.
func RoomTools(conv *aggregate.Conversation, driver EnvironmentDriver) []valueobject.ToolSchema {
	all := driver.ToolSchemas()
	if conv.FusionID() == "" {
		all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return slices.Contains(FusionTools, s.Name()) })
	}
	all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return s.Name() == dservice.ToolAskOwner })
	if !conv.Resident() {
		all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return s.Name() == conversationDeleteTool })
	}
	return append(all, askOwnerSchema)
}

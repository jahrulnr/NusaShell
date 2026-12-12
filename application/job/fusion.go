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

// Built-in conversation writes offered only to the resident room. The
// control use cases recheck residency at execution.
const (
	conversationDeleteTool        = "conversation_delete"
	conversationEditProjectTool   = "conversation_edit_project"
	conversationDeleteProjectTool = "conversation_delete_project"
)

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
		all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool {
			return s.Name() == conversationDeleteTool || s.Name() == conversationEditProjectTool ||
				s.Name() == conversationDeleteProjectTool
		})
	}
	return append(all, askOwnerSchema)
}

// roomToolSchemas is the exact call surface a room's request carries: the
// driver catalog with the fusion/ask-owner rules, the compaction summary
// schema last, and the per-room allowlist applied. The turn and the fold
// build their request from this one function, so the provider sees the same
// tool array in both and the fold's first chunk shares the turn's prefix
// instead of paying it cold. The summary schema replaces any same-name
// external one for the same reason ask_owner does — execution is
// intercepted: only the fold runs it, and a turn's call is refused in
// dispatch.
func roomToolSchemas(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver, summary dservice.Tool) []valueobject.ToolSchema {
	all := RoomTools(conv, driver)
	if summary != nil {
		name := summary.Schema().Name()
		all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return s.Name() == name })
		all = append(all, summary.Schema())
	}
	return slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool {
		return !restrictedToolAllowed(ctx, s)
	})
}

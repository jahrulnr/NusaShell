package job

import (
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// FusionTools are the lead's tools for its sidekick, as the model runtime
// names them. Only a room that leads a fusion is offered them.
var FusionTools = []string{dservice.ToolSidekick, dservice.ToolSidekickWait, dservice.ToolSidekickStop}

// RoomTools is the call surface a harness room is offered: the driver's
// tools, without the fusion tools unless the room leads a fusion. A turn
// and the context meter read it here, so they agree on what the model sees.
func RoomTools(conv *aggregate.Conversation, driver EnvironmentDriver) []valueobject.ToolSchema {
	all := driver.ToolSchemas()
	if conv.FusionID() != "" {
		return all
	}
	return slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return slices.Contains(FusionTools, s.Name()) })
}

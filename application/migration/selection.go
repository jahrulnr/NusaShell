package migration

import (
	"fmt"
	"runtime"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

var effectiveOrder = []domain.SurfaceID{
	domain.SurfaceAgents, domain.SurfaceMCP, domain.SurfaceSecrets, domain.SurfaceSettings,
	domain.SurfaceProjects, domain.SurfaceWorkspace, domain.SurfaceConversations,
	domain.SurfaceLabels, domain.SurfaceUploads, domain.SurfaceBrowserRecordings,
	domain.SurfaceMessages, domain.SurfaceAutomations, domain.SurfaceAutomationRuns,
	domain.SurfaceApprovalRules, domain.SurfaceChannelLinks, domain.SurfaceChannelHistory,
	domain.SurfaceBrowserHistory, domain.SurfaceBrowserLogins, domain.SurfaceWhatsAppDevice,
}

var dependencies = map[domain.SurfaceID][]domain.SurfaceID{
	domain.SurfaceSettings:          {domain.SurfaceAgents, domain.SurfaceSecrets},
	domain.SurfaceAgents:            {domain.SurfaceSecrets},
	domain.SurfaceMCP:               {domain.SurfaceSecrets},
	domain.SurfaceConversations:     {domain.SurfaceAgents, domain.SurfaceProjects, domain.SurfaceWorkspace, domain.SurfaceSecrets},
	domain.SurfaceMessages:          {domain.SurfaceConversations, domain.SurfaceUploads, domain.SurfaceBrowserRecordings},
	domain.SurfaceLabels:            {domain.SurfaceConversations},
	domain.SurfaceAutomations:       {domain.SurfaceAgents, domain.SurfaceProjects, domain.SurfaceConversations, domain.SurfaceChannelLinks},
	domain.SurfaceAutomationRuns:    {domain.SurfaceAutomations, domain.SurfaceConversations},
	domain.SurfaceApprovalRules:     {domain.SurfaceConversations, domain.SurfaceAgents},
	domain.SurfaceChannelLinks:      {domain.SurfaceConversations, domain.SurfaceSettings},
	domain.SurfaceBrowserLogins:     {domain.SurfaceSecrets},
	domain.SurfaceBrowserRecordings: {domain.SurfaceConversations},
}

// ResolveSelection validates --only and computes its transitive dependency
// closure. Requested order is preserved; effective order is canonical.
func ResolveSelection(only string, onlySet bool) (domain.Selection, error) {
	requested := []domain.SurfaceID{}
	if !onlySet {
		for _, surface := range effectiveOrder {
			if surface != domain.SurfaceWhatsAppDevice {
				requested = append(requested, surface)
			}
		}
	} else {
		parts := strings.Split(only, ",")
		seen := map[domain.SurfaceID]bool{}
		for _, part := range parts {
			if part == "" || strings.TrimSpace(part) != part {
				return domain.Selection{}, Usage("--only must be one comma-separated list without empty or whitespace-padded items.")
			}
			surface := domain.SurfaceID(part)
			if !domain.IsSelectable(surface) {
				return domain.Selection{}, Usage(fmt.Sprintf("--only surface %q is unknown or policy-excluded.", part))
			}
			if seen[surface] {
				return domain.Selection{}, Usage(fmt.Sprintf("--only surface %q is duplicated.", part))
			}
			seen[surface] = true
			requested = append(requested, surface)
		}
	}
	selected := map[domain.SurfaceID]bool{}
	var expand func(domain.SurfaceID)
	expand = func(surface domain.SurfaceID) {
		if selected[surface] {
			return
		}
		selected[surface] = true
		for _, dependency := range dependencies[surface] {
			expand(dependency)
		}
	}
	for _, surface := range requested {
		expand(surface)
	}
	if selected[domain.SurfaceSecrets] {
		owner := false
		for _, surface := range []domain.SurfaceID{domain.SurfaceAgents, domain.SurfaceMCP, domain.SurfaceBrowserLogins, domain.SurfaceSettings} {
			if selected[surface] {
				owner = true
				break
			}
		}
		if !owner {
			return domain.Selection{}, Usage("--only secrets requires an owner surface: agents, mcp, browser-logins, or settings.")
		}
	}
	if selected[domain.SurfaceWhatsAppDevice] {
		if runtime.GOOS != "windows" {
			return domain.Selection{}, withMessage(domain.ErrWhatsAppTransferUnproven, "whatsapp-device transfer is Windows-only and still requires accepted win11 evidence. No target data was changed.")
		}
		return domain.Selection{}, withMessage(domain.ErrWhatsAppTransferUnproven, "whatsapp-device transfer still requires accepted win11 evidence. No target data was changed.")
	}
	// Messages and labels have no import step of their own — they are written
	// inside the conversation objects — so they ride along whenever rooms are
	// imported, whether or not the requester names them. Their own dependency
	// edges are deliberately not followed here: browser-recordings is not
	// required to write a room's messages.
	if selected[domain.SurfaceConversations] {
		selected[domain.SurfaceMessages] = true
		selected[domain.SurfaceLabels] = true
	}
	effective := make([]domain.SurfaceID, 0, len(selected))
	for _, surface := range effectiveOrder {
		if selected[surface] {
			effective = append(effective, surface)
		}
	}
	return domain.Selection{Requested: requested, Effective: effective}, nil
}

func DefaultSelection() (domain.Selection, error) { return ResolveSelection("", false) }

// SurfaceOrder returns the stable human-report and writer-order catalog.
func SurfaceOrder() []domain.SurfaceID {
	return append([]domain.SurfaceID(nil), effectiveOrder...)
}

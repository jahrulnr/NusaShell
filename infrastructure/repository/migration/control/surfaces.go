package control

import "strings"

// SurfaceID includes selectable and policy-excluded receipt surfaces.
type SurfaceID string

const (
	SurfaceSettings          SurfaceID = "settings"
	SurfaceAgents            SurfaceID = "agents"
	SurfaceMCP               SurfaceID = "mcp"
	SurfaceSecrets           SurfaceID = "secrets"
	SurfaceProjects          SurfaceID = "projects"
	SurfaceWorkspace         SurfaceID = "workspace"
	SurfaceConversations     SurfaceID = "conversations"
	SurfaceMessages          SurfaceID = "messages"
	SurfaceLabels            SurfaceID = "labels"
	SurfaceUploads           SurfaceID = "uploads"
	SurfaceAutomations       SurfaceID = "automations"
	SurfaceAutomationRuns    SurfaceID = "automation-runs"
	SurfaceApprovalRules     SurfaceID = "approval-rules"
	SurfaceChannelLinks      SurfaceID = "channel-links"
	SurfaceChannelHistory    SurfaceID = "channel-history"
	SurfaceBrowserHistory    SurfaceID = "browser-history"
	SurfaceBrowserLogins     SurfaceID = "browser-logins"
	SurfaceBrowserRecordings SurfaceID = "browser-recordings"
	SurfaceWhatsAppDevice    SurfaceID = "whatsapp-device"

	SurfaceWebSessions      SurfaceID = "web-sessions"
	SurfaceLiveRuntime      SurfaceID = "live-runtime"
	SurfacePendingApprovals SurfaceID = "pending-approvals"
	SurfaceBrowserProfiles  SurfaceID = "browser-profiles"
	SurfaceBrowserGrants    SurfaceID = "browser-grants"
	SurfacePicks            SurfaceID = "picks"
	SurfaceExecutablesCache SurfaceID = "executables-cache"
)

var selectableSurfaces = []SurfaceID{
	SurfaceSettings, SurfaceAgents, SurfaceMCP, SurfaceSecrets,
	SurfaceProjects, SurfaceWorkspace, SurfaceConversations, SurfaceMessages,
	SurfaceLabels, SurfaceUploads, SurfaceAutomations, SurfaceAutomationRuns,
	SurfaceApprovalRules, SurfaceChannelLinks, SurfaceChannelHistory,
	SurfaceBrowserHistory, SurfaceBrowserLogins, SurfaceBrowserRecordings,
	SurfaceWhatsAppDevice,
}

var excludedSurfaces = []SurfaceID{
	SurfaceWebSessions, SurfaceLiveRuntime, SurfacePendingApprovals,
	SurfaceBrowserProfiles, SurfaceBrowserGrants, SurfacePicks,
	SurfaceExecutablesCache,
}

// SelectableSurfaces returns the canonical catalog in contract order.
func SelectableSurfaces() []SurfaceID {
	return append([]SurfaceID(nil), selectableSurfaces...)
}

// ExcludedSurfaces returns policy exclusions, which cannot be requested.
func ExcludedSurfaces() []SurfaceID {
	return append([]SurfaceID(nil), excludedSurfaces...)
}

// AllSurfaces returns every receipt surface in stable order.
func AllSurfaces() []SurfaceID {
	out := make([]SurfaceID, 0, len(selectableSurfaces)+len(excludedSurfaces))
	out = append(out, selectableSurfaces...)
	out = append(out, excludedSurfaces...)
	return out
}

func IsSelectable(surface SurfaceID) bool {
	for _, candidate := range selectableSurfaces {
		if candidate == surface {
			return true
		}
	}
	return false
}

func IsKnownSurface(surface SurfaceID) bool {
	return IsSelectable(surface) || isExcluded(surface)
}

func isExcluded(surface SurfaceID) bool {
	for _, candidate := range excludedSurfaces {
		if candidate == surface {
			return true
		}
	}
	return false
}

func ParseSurfaceID(value string) (SurfaceID, bool) {
	surface := SurfaceID(value)
	return surface, IsKnownSurface(surface)
}

func JoinSurfaces(surfaces []SurfaceID) string {
	parts := make([]string, len(surfaces))
	for i, surface := range surfaces {
		parts[i] = string(surface)
	}
	return strings.Join(parts, ", ")
}

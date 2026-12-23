// Package migration owns provider-independent migration semantics and ports.
// It performs no I/O and defines no JSON or filesystem format.
package migration

import "slices"

import "strings"

type SurfaceID string

const (
	SurfaceSettings       SurfaceID = "settings"
	SurfaceAgents         SurfaceID = "agents"
	SurfaceMCP            SurfaceID = "mcp"
	SurfaceSecrets        SurfaceID = "secrets"
	SurfaceProjects       SurfaceID = "projects"
	SurfaceWorkspace      SurfaceID = "workspace"
	SurfaceConversations  SurfaceID = "conversations"
	SurfaceMessages       SurfaceID = "messages"
	SurfaceLabels         SurfaceID = "labels"
	SurfaceUploads        SurfaceID = "uploads"
	SurfaceAutomations    SurfaceID = "automations"
	SurfaceAutomationRuns SurfaceID = "automation-runs"
	SurfaceApprovalRules  SurfaceID = "approval-rules"
	SurfaceChannelLinks   SurfaceID = "channel-links"
	SurfaceChannelHistory SurfaceID = "channel-history"
	SurfaceBrowserHistory SurfaceID = "browser-history"
	SurfaceBrowserLogins  SurfaceID = "browser-logins"
	SurfaceWhatsAppDevice SurfaceID = "whatsapp-device"

	SurfaceWebSessions       SurfaceID = "web-sessions"
	SurfaceLiveRuntime       SurfaceID = "live-runtime"
	SurfacePendingApprovals  SurfaceID = "pending-approvals"
	SurfaceBrowserProfiles   SurfaceID = "browser-profiles"
	SurfaceBrowserGrants     SurfaceID = "browser-grants"
	SurfacePicks             SurfaceID = "picks"
	SurfaceExecutablesCache  SurfaceID = "executables-cache"
	SurfaceBrowserRecordings SurfaceID = "browser-recordings"
)

var selectableSurfaces = []SurfaceID{
	SurfaceSettings, SurfaceAgents, SurfaceMCP, SurfaceSecrets,
	SurfaceProjects, SurfaceWorkspace, SurfaceConversations, SurfaceMessages,
	SurfaceLabels, SurfaceUploads, SurfaceAutomations, SurfaceAutomationRuns,
	SurfaceApprovalRules, SurfaceChannelLinks, SurfaceChannelHistory,
	SurfaceBrowserHistory, SurfaceBrowserLogins,
	SurfaceWhatsAppDevice,
}

var excludedSurfaces = []SurfaceID{
	SurfaceWebSessions, SurfaceLiveRuntime, SurfacePendingApprovals,
	SurfaceBrowserProfiles, SurfaceBrowserGrants, SurfacePicks,
	SurfaceExecutablesCache, SurfaceBrowserRecordings,
}

func SelectableSurfaces() []SurfaceID { return append([]SurfaceID(nil), selectableSurfaces...) }
func ExcludedSurfaces() []SurfaceID   { return append([]SurfaceID(nil), excludedSurfaces...) }

func AllSurfaces() []SurfaceID {
	out := make([]SurfaceID, 0, len(selectableSurfaces)+len(excludedSurfaces))
	out = append(out, selectableSurfaces...)
	out = append(out, excludedSurfaces...)
	return out
}

func IsSelectable(surface SurfaceID) bool {
	return slices.Contains(selectableSurfaces, surface)
}

// IsKnownSurface accepts selectable and policy-excluded stored surfaces.
func IsKnownSurface(surface SurfaceID) bool {
	return slices.Contains(selectableSurfaces, surface) || slices.Contains(excludedSurfaces, surface)
}

func JoinSurfaces(surfaces []SurfaceID) string {
	parts := make([]string, len(surfaces))
	for i, surface := range surfaces {
		parts[i] = string(surface)
	}
	return strings.Join(parts, ", ")
}

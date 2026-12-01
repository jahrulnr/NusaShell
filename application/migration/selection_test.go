package migration

import (
	"reflect"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func TestResolveSelectionExpandsTransitiveDependencies(t *testing.T) {
	selection, err := ResolveSelection("messages", true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(selection.Requested, []domain.SurfaceID{domain.SurfaceMessages}) {
		t.Fatalf("requested = %v", selection.Requested)
	}
	want := []domain.SurfaceID{
		domain.SurfaceAgents, domain.SurfaceSecrets, domain.SurfaceProjects,
		domain.SurfaceWorkspace, domain.SurfaceConversations, domain.SurfaceLabels, domain.SurfaceUploads,
		domain.SurfaceBrowserRecordings, domain.SurfaceMessages,
	}
	if !reflect.DeepEqual(selection.Effective, want) {
		t.Fatalf("effective = %v, want %v", selection.Effective, want)
	}
}

func TestResolveSelectionRejectsInvalidOnlyLists(t *testing.T) {
	cases := []struct {
		only string
		code string
	}{
		{"", "MIGRATION_USAGE"},
		{"secrets", "MIGRATION_USAGE"},
		{"agents,agents", "MIGRATION_USAGE"},
		{"agents, mcp", "MIGRATION_USAGE"},
		{"agents,,mcp", "MIGRATION_USAGE"},
		{"web-sessions", "MIGRATION_USAGE"},
		{"unknown", "MIGRATION_USAGE"},
		{"whatsapp-device", "WHATSAPP_TRANSFER_UNPROVEN"},
	}
	for _, tc := range cases {
		_, err := ResolveSelection(tc.only, true)
		if ErrorCode(err) != tc.code {
			t.Fatalf("only=%q error=%v, want %s", tc.only, err, tc.code)
		}
	}
}

func TestDefaultSelectionExcludesWhatsAppDevice(t *testing.T) {
	selection, err := DefaultSelection()
	if err != nil {
		t.Fatal(err)
	}
	for _, surface := range selection.Effective {
		if surface == domain.SurfaceWhatsAppDevice {
			t.Fatal("default selection included whatsapp-device")
		}
	}
	if len(selection.Effective) != len(domain.SelectableSurfaces())-1 {
		t.Fatalf("default effective = %v", selection.Effective)
	}
}

package migration

import (
	"reflect"
	"strings"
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
		domain.SurfaceMessages,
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
	}
	for _, tc := range cases {
		_, err := ResolveSelection(tc.only, true)
		if ErrorCode(err) != tc.code {
			t.Fatalf("only=%q error=%v, want %s", tc.only, err, tc.code)
		}
	}
}

func TestBrowserRecordingsAreExcludedFromNewSelections(t *testing.T) {
	if _, err := ResolveSelection("browser-recordings", true); ErrorCode(err) != "MIGRATION_SELECTION_CONFLICT" {
		t.Fatalf("browser-recordings selection error = %v, want MIGRATION_SELECTION_CONFLICT", err)
	}
	selection, err := DefaultSelection()
	if err != nil {
		t.Fatal(err)
	}
	for _, surface := range selection.Effective {
		if surface == domain.SurfaceBrowserRecordings {
			t.Fatalf("default selection includes retired surface: %v", selection.Effective)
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

func TestWhatsAppDeviceSelectionWindowsOnly(t *testing.T) {
	old := runtimeIsWindows
	t.Cleanup(func() { runtimeIsWindows = old })
	runtimeIsWindows = false
	_, err := ResolveSelection("whatsapp-device", true)
	if ErrorCode(err) != "WHATSAPP_TRANSFER_UNPROVEN" || !strings.Contains(err.Error(), "Windows-only") {
		t.Fatalf("linux refusal = %v", err)
	}
	runtimeIsWindows = true
	selection, err := ResolveSelection("whatsapp-device", true)
	if err != nil {
		t.Fatalf("windows selection: %v", err)
	}
	if len(selection.Requested) != 1 || len(selection.Effective) != 1 || selection.Effective[0] != domain.SurfaceWhatsAppDevice {
		t.Fatalf("selection = %+v", selection)
	}
}

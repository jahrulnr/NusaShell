package job

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// A project-less automation's marker and prepared workspace commit before
// the model runs. A provider failure must not roll that adopted binding
// back as if it were a per-send workspace override.
func TestAutomationRoomMarkerAndWorkspacePersistAcrossRuntimeFailure(t *testing.T) {
	spy := &selectionSpy{fail: apperror.New(502, "upstream is down", nil)}
	d := hydrationDeps(t, spy)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.WorkspaceStore = repoworkspace.NewLocal()
	d.Environments[enum.EnvironmentLocal] = bundle

	workspace := filepath.Join(t.TempDir(), "au-one")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	conv := seedRoom(t, d.Convs, "room", "earlier")
	if conv.Workspace() != "" {
		t.Fatalf("test premise: seeded room workspace = %q", conv.Workspace())
	}
	dispatch := valueobject.NewAutomationDispatch("au_1", "Daily")
	err := sendInRoom(t, d, "room", SendOptions{
		AutomationWorkspace: workspace,
		Dispatch:            &dispatch,
		Origin:              valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Daily"},
	})
	if err == nil || !strings.Contains(err.Error(), "upstream is down") {
		t.Fatalf("err = %v, want the scripted runtime failure", err)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AutomationID() != "au_1" || !stored.IsAutomationRoom() {
		t.Fatalf("stored automation marker = %q / room %v", stored.AutomationID(), stored.IsAutomationRoom())
	}
	if stored.Workspace() != workspace {
		t.Fatalf("stored workspace = %q, want the adopted %q", stored.Workspace(), workspace)
	}
	if len(spy.prompts) == 0 || !strings.Contains(spy.prompts[len(spy.prompts)-1], workspace) {
		t.Fatalf("provider prompt did not use the automation cwd %q; prompts = %#v", workspace, spy.prompts)
	}
}

func TestAutomationWorkspaceRequiredAndLocalOnly(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.WorkspaceStore = repoworkspace.NewLocal()
	d.Environments[enum.EnvironmentLocal] = bundle
	d.SSH = func(context.Context, string) (EnvironmentDriver, error) { return bundle, nil }
	seedRoom(t, d.Convs, "room", "earlier")
	dispatch := valueobject.NewAutomationDispatch("au_1", "Daily")
	opts := SendOptions{Dispatch: &dispatch, Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Daily"}}
	err := sendInRoom(t, d, "room", opts)
	if err == nil || !strings.Contains(err.Error(), "automation workspace is unavailable") {
		t.Fatalf("missing workspace err = %v, want unavailable", err)
	}

	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	opts.AutomationWorkspace = workspace
	err = sendInRoom(t, d, "room", opts)
	if err == nil || !strings.Contains(err.Error(), "automation workspace is unavailable") {
		t.Fatalf("remote unbound room err = %v, want unavailable", err)
	}
}

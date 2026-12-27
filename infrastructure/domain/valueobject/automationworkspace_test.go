package valueobject_test

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestAutomationWorkspaceDirKeepsGeneratedAutomationIDs(t *testing.T) {
	au, err := aggregate.NewAutomation("", "Daily", "prompt", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(au.ID()) <= 3 || !strings.HasPrefix(au.ID(), "au_") || strings.Trim(au.ID()[3:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		t.Fatalf("test premise: generated automation id %q is not the generated shape", au.ID())
	}
	root := t.TempDir()
	dir, err := valueobject.AutomationWorkspaceDir(root, au.ID())
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, au.ID()); dir != want {
		t.Fatalf("generated dir = %q, want %q", dir, want)
	}
}

func TestAutomationWorkspaceDirEncodesNonGeneratedIDs(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"CON", "au_not-generated", "owner chosen"} {
		dir, err := valueobject.AutomationWorkspaceDir(root, id)
		if err != nil {
			t.Fatalf("%q: %v", id, err)
		}
		if want := filepath.Join(root, "id-"+hex.EncodeToString([]byte(id))); dir != want {
			t.Errorf("%q dir = %q, want %q", id, dir, want)
		}
	}
}

func TestAutomationWorkspaceDirRejectsMissingOrNonabsoluteRoot(t *testing.T) {
	au, err := aggregate.NewAutomation("", "Daily", "prompt", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"", "relative/automation", "./automation"} {
		if _, err := valueobject.AutomationWorkspaceDir(root, au.ID()); err == nil {
			t.Errorf("root %q accepted", root)
		}
	}
	if _, err := valueobject.AutomationWorkspaceDir(t.TempDir(), ""); err == nil {
		t.Error("an empty automation id was accepted")
	}
}

func TestAutomationRoomProjectPrecedence(t *testing.T) {
	if !valueobject.AutomationRoom("au_1", "") {
		t.Fatal("a project-less automation room was not reported")
	}
	if valueobject.AutomationRoom("au_1", "p_1") || valueobject.AutomationRoom("", "") {
		t.Fatal("project membership or a missing marker must not report an automation room")
	}
}

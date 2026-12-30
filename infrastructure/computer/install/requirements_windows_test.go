//go:build windows

package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func withSystemDir(t *testing.T, dir string) {
	t.Helper()
	oldDir, oldStat := systemDirectory, statFile
	systemDirectory = func() (string, error) { return dir, nil }
	statFile = os.Stat
	t.Cleanup(func() { systemDirectory, statFile = oldDir, oldStat })
}

func wantVCRedist(t *testing.T, err error) {
	t.Helper()
	req, ok := errors.AsType[*dservice.ComputerInstallRequirement](err)
	if !ok {
		t.Fatalf("err = %v (%T), want *ComputerInstallRequirement", err, err)
	}
	if req.Name != "Microsoft Visual C++ Redistributable (x64)" {
		t.Fatalf("requirement name = %q", req.Name)
	}
	wantGuidance := "On the Windows computer running NusaShell, run Microsoft's x64 installer and approve the administrator prompt. On a managed computer, ask your IT administrator to install it."
	if req.Guidance != wantGuidance {
		t.Fatalf("requirement guidance = %q", req.Guidance)
	}
	if req.URL != "https://aka.ms/vc14/vc_redist.x64.exe" {
		t.Fatalf("requirement url = %q", req.URL)
	}
}

func TestHostRequirementsVCRedist(t *testing.T) {
	dir := t.TempDir()
	withSystemDir(t, dir)

	wantVCRedist(t, hostRequirements(context.Background()))

	if err := os.WriteFile(filepath.Join(dir, "VCRUNTIME140.dll"), []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := hostRequirements(context.Background()); err != nil {
		t.Fatalf("ready case returned %v", err)
	}
}

// A directory named like the DLL is not the runtime, and a stat failure
// other than missing is an internal check failure — not a manual step.
func TestHostRequirementsWindowsFailures(t *testing.T) {
	dir := t.TempDir()
	withSystemDir(t, dir)

	if err := os.Mkdir(filepath.Join(dir, "VCRUNTIME140.dll"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantVCRedist(t, hostRequirements(context.Background()))
	if err := os.RemoveAll(filepath.Join(dir, "VCRUNTIME140.dll")); err != nil {
		t.Fatal(err)
	}

	statFile = func(string) (os.FileInfo, error) { return nil, errors.New("access denied") }
	err := hostRequirements(context.Background())
	if err == nil {
		t.Fatal("hostRequirements succeeded on a stat failure")
	}
	if _, ok := errors.AsType[*dservice.ComputerInstallRequirement](err); ok {
		t.Fatalf("stat failure must not be a requirement blocker: %v", err)
	}
}

package service

import (
	"regexp"
	"testing"
)

func TestComputerAssetFor(t *testing.T) {
	sha := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64", "windows/amd64"} {
		var goos, goarch string
		for i, r := range platform {
			if r == '/' {
				goos, goarch = platform[:i], platform[i+1:]
			}
		}
		a, ok := ComputerAssetFor(goos, goarch)
		if !ok {
			t.Fatalf("ComputerAssetFor(%s) not found", platform)
		}
		if !sha.MatchString(a.SHA256) {
			t.Fatalf("ComputerAssetFor(%s) SHA256 %q is not 64 hex chars", platform, a.SHA256)
		}
		if a.Name == "" || a.Command == "" {
			t.Fatalf("ComputerAssetFor(%s) missing name or command", platform)
		}
	}
	if _, ok := ComputerAssetFor("plan9/mips", ""); ok {
		t.Fatal("ComputerAssetFor accepted an unknown platform")
	}
}

func TestComputerToolHidden(t *testing.T) {
	if !ComputerToolHidden("listen") {
		t.Fatal("listen must be hidden")
	}
	for _, tool := range []string{"look", "act", "act_consequential", "open", "windows", "permissions"} {
		if ComputerToolHidden(tool) {
			t.Fatalf("%s must not be hidden", tool)
		}
	}
}

func TestComputerToolNeedsApproval(t *testing.T) {
	for _, tool := range []string{"act", "act_consequential"} {
		if !ComputerToolNeedsApproval(tool) {
			t.Fatalf("%s must need the owner's approval", tool)
		}
	}
	for _, tool := range []string{"look", "windows", "open", "permissions"} {
		if ComputerToolNeedsApproval(tool) {
			t.Fatalf("%s must not need the owner's approval", tool)
		}
	}
}

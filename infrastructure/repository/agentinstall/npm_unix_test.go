//go:build !windows

package agentinstall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// packageJSON writes <pkgDir>/package.json. A nil version or bin omits the
// key entirely.
func packageJSON(t *testing.T, pkgDir, name string, version, bin any) {
	t.Helper()
	doc := map[string]any{"name": name}
	if version != nil {
		doc["version"] = version
	}
	if bin != nil {
		doc["bin"] = bin
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pkgDir, "package.json"), string(raw))
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// goodInstall builds the npm global shape for exe under a fresh temp
// prefix — <root>/bin/<exe> symlinked to the package's dist/index.js, with
// package.json declaring name @agentclientprotocol/<exe> — and returns the
// command path, the prefix root, and the package directory.
func goodInstall(t *testing.T, exe string, version, bin any) (command, root, pkgDir string) {
	t.Helper()
	root = t.TempDir()
	pkgDir = filepath.Join(root, "lib", "node_modules", "@agentclientprotocol", exe)
	packageJSON(t, pkgDir, "@agentclientprotocol/"+exe, version, bin)
	writeFile(t, filepath.Join(pkgDir, "dist", "index.js"), "#!/usr/bin/env node\n")
	symlink(t, "../lib/node_modules/@agentclientprotocol/"+exe+"/dist/index.js",
		filepath.Join(root, "bin", exe))
	return filepath.Join(root, "bin", exe), root, pkgDir
}

func TestInspectNPMRecognized(t *testing.T) {
	for _, exe := range []string{"claude-agent-acp", "codex-acp"} {
		t.Run(exe, func(t *testing.T) {
			command, root, pkgDir := goodInstall(t, exe, "1.2.3",
				map[string]string{exe: "dist/index.js"})
			got, found, err := NPM{}.Inspect(command)
			if err != nil {
				t.Fatal(err)
			}
			if !found {
				t.Fatal("recognized npm global layout reported unknown")
			}
			wantExe, err := filepath.EvalSymlinks(filepath.Join(pkgDir, "dist", "index.js"))
			if err != nil {
				t.Fatal(err)
			}
			want := drepo.AgentInstallation{
				Package:    "@agentclientprotocol/" + exe,
				Version:    "1.2.3",
				Prefix:     root,
				Executable: wantExe,
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

// npm also accepts "bin" as a bare string, meaning the package's unscoped
// name — and real packages write entries like "./dist/index.js".
func TestInspectNPMBinForms(t *testing.T) {
	for _, bin := range []any{
		"dist/index.js",
		map[string]string{"claude-agent-acp": "./dist/index.js"},
		map[string]string{"claude-agent-acp": "dist/../dist/index.js"},
	} {
		command, _, _ := goodInstall(t, "claude-agent-acp", "0.40.0", bin)
		got, found, err := NPM{}.Inspect(command)
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatalf("bin form %v reported unknown", bin)
		}
		if got.Version != "0.40.0" || got.Package != "@agentclientprotocol/claude-agent-acp" {
			t.Fatalf("unexpected installation %+v", got)
		}
	}
}

// An absolute link target into the same package is the same install.
func TestInspectNPMAbsoluteLinkTarget(t *testing.T) {
	command, root, pkgDir := goodInstall(t, "codex-acp", "2.0.0",
		map[string]string{"codex-acp": "dist/index.js"})
	link := filepath.Join(root, "bin", "codex-acp")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(pkgDir, "dist", "index.js"), link)
	if _, found, err := (NPM{}).Inspect(command); err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

func TestInspectNPMRejects(t *testing.T) {
	tests := []struct {
		name    string
		command func(t *testing.T) string
	}{
		{"relative path", func(t *testing.T) string {
			return filepath.Join("bin", "claude-agent-acp")
		}},
		{"bare name", func(t *testing.T) string {
			return "claude-agent-acp"
		}},
		{"unknown executable", func(t *testing.T) string {
			_, root, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return filepath.Join(root, "bin", "not-an-agent")
		}},
		{"outside a bin directory", func(t *testing.T) string {
			_, root, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			link := filepath.Join(root, "sbin", "claude-agent-acp")
			symlink(t, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js", link)
			return link
		}},
		{"nested below bin", func(t *testing.T) string {
			_, root, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return filepath.Join(root, "bin", "sub", "claude-agent-acp")
		}},
		{"direct binary", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			if err := os.Remove(command); err != nil {
				t.Fatal(err)
			}
			writeFile(t, command, "#!/bin/sh\n")
			return command
		}},
		{"nonexistent command", func(t *testing.T) string {
			root := t.TempDir()
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"broken symlink", func(t *testing.T) string {
			root := t.TempDir()
			pkgDir := filepath.Join(root, "lib", "node_modules", "@agentclientprotocol", "claude-agent-acp")
			packageJSON(t, pkgDir, "@agentclientprotocol/claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			symlink(t, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js",
				filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"escaping symlink", func(t *testing.T) string {
			root := t.TempDir()
			outside := filepath.Join(root, "evil.js")
			writeFile(t, outside, "not npm\n")
			symlink(t, "../evil.js", filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"absolute escaping symlink", func(t *testing.T) string {
			outside := filepath.Join(t.TempDir(), "evil.js")
			writeFile(t, outside, "not npm\n")
			root := t.TempDir()
			symlink(t, outside, filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"project-local node_modules", func(t *testing.T) string {
			root := t.TempDir()
			pkgDir := filepath.Join(root, "node_modules", "@agentclientprotocol", "claude-agent-acp")
			packageJSON(t, pkgDir, "@agentclientprotocol/claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			writeFile(t, filepath.Join(pkgDir, "dist", "index.js"), "x\n")
			symlink(t, "../node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js",
				filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"symlink to a directory", func(t *testing.T) string {
			_, root, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			link := filepath.Join(root, "bin", "claude-agent-acp")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			symlink(t, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist", link)
			return link
		}},
		{"package name mismatch", func(t *testing.T) string {
			command, _, pkgDir := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			packageJSON(t, pkgDir, "evil-package", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return command
		}},
		{"other agent's package", func(t *testing.T) string {
			command, _, pkgDir := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			packageJSON(t, pkgDir, "@agentclientprotocol/codex-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return command
		}},
		{"unscoped package name", func(t *testing.T) string {
			command, _, pkgDir := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			packageJSON(t, pkgDir, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return command
		}},
		{"empty version", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return command
		}},
		{"missing version", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", nil,
				map[string]string{"claude-agent-acp": "dist/index.js"})
			return command
		}},
		{"bin declares another file", func(t *testing.T) string {
			command, _, pkgDir := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/other.js"})
			writeFile(t, filepath.Join(pkgDir, "dist", "other.js"), "x\n")
			return command
		}},
		{"bin entry missing for executable", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"other-cli": "dist/index.js"})
			return command
		}},
		{"bin absent", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "1.0.0", nil)
			return command
		}},
		{"bin wrong type", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "1.0.0", 42)
			return command
		}},
		{"bin map value not a string", func(t *testing.T) string {
			command, _, _ := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]any{"claude-agent-acp": 1})
			return command
		}},
		{"malformed package.json", func(t *testing.T) string {
			root := t.TempDir()
			pkgDir := filepath.Join(root, "lib", "node_modules", "@agentclientprotocol", "claude-agent-acp")
			writeFile(t, filepath.Join(pkgDir, "package.json"), "{not json")
			writeFile(t, filepath.Join(pkgDir, "dist", "index.js"), "x\n")
			symlink(t, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js",
				filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"missing package.json", func(t *testing.T) string {
			root := t.TempDir()
			pkgDir := filepath.Join(root, "lib", "node_modules", "@agentclientprotocol", "claude-agent-acp")
			writeFile(t, filepath.Join(pkgDir, "dist", "index.js"), "x\n")
			symlink(t, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js",
				filepath.Join(root, "bin", "claude-agent-acp"))
			return filepath.Join(root, "bin", "claude-agent-acp")
		}},
		{"bin file symlink escapes package", func(t *testing.T) string {
			command, root, pkgDir := goodInstall(t, "claude-agent-acp", "1.0.0",
				map[string]string{"claude-agent-acp": "dist/index.js"})
			outside := filepath.Join(root, "outside.js")
			writeFile(t, outside, "escaped\n")
			binFile := filepath.Join(pkgDir, "dist", "index.js")
			if err := os.Remove(binFile); err != nil {
				t.Fatal(err)
			}
			symlink(t, outside, binFile)
			return command
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, found, err := NPM{}.Inspect(tc.command(t))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if found {
				t.Fatalf("reported %+v for a rejected layout", got)
			}
			if got != (drepo.AgentInstallation{}) {
				t.Fatalf("nonzero result on reject: %+v", got)
			}
		})
	}
}

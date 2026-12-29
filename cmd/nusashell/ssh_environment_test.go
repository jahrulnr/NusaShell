//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

// The composed engine's SSH environment does its file work and commands on
// the target and keeps everything else, and no call lands on this machine
// when the target is gone.
func TestSSHEnvironmentTools(t *testing.T) {
	server := sshtest.Start(t)
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("SSH_AUTH_SOCK", "")
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	eng := composeTest(t, cfg, secrets, "", t.TempDir(), testCredentials{})
	t.Cleanup(func() {
		eng.conversations.Shutdown(t.Context())
		eng.ssh.pool.Close()
		eng.logger.Close()
		eng.db.Close()
	})

	app := appsshtarget.New(eng.ssh.targets, eng.ssh.pool, eng.ssh.secrets, eng.forgetSSHMachine)
	target, err := app.Create(t.Context(), appsshtarget.Input{Name: "box", Host: "127.0.0.1", Port: server.Port, Username: "me", IdentityFile: server.IdentityFile})
	if err != nil {
		t.Fatal(err)
	}
	found, err := app.Check(t.Context(), target.ID)
	if err != nil || found.State != dservice.SSHUnknownHost || found.HostKey == nil {
		t.Fatalf("first check = %+v, %v", found, err)
	}
	if _, err := app.Trust(t.Context(), target.ID, "SHA256:other"); apperror.As(err).Code() != "host_key_not_accepted" {
		t.Fatalf("trusting another key = %v", err)
	}
	if found, err = app.Trust(t.Context(), target.ID, found.HostKey.Fingerprint); err != nil || found.State != dservice.SSHReady {
		t.Fatalf("after trusting = %+v, %v", found, err)
	}

	room, err := aggregate.NewConversation("c_room")
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.convs.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	driver, err := eng.ssh.driver(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if driver.Machine() != "box" || driver.FallbackRoot() != "~" {
		t.Fatalf("machine = %q, root = %q", driver.Machine(), driver.FallbackRoot())
	}
	// Every tool the local room has is still there.
	for name := range eng.tools {
		if _, ok := driver.Tool(name); !ok {
			t.Errorf("tool %s is missing", name)
		}
	}
	ctx := dservice.WithMachine(dservice.WithWorkspaceDir(dservice.WithConversationID(t.Context(), "c_room"), driver.FallbackRoot()), driver.Machine())
	call := func(name string, in map[string]any) dservice.ToolResult {
		t.Helper()
		tool, ok := driver.Tool(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		raw, _ := json.Marshal(in)
		c, err := entity.NewToolCall("call_"+name, name, string(raw), enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tool.Execute(ctx, c, func(string) {})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	if got := driver.MachineSystem(); !strings.HasPrefix(got, "Linux ") {
		t.Fatalf("system = %q", got)
	}
	call("write_file", map[string]any{"path": "notes/a.txt", "content": "one\ntwo\n"})
	call("apply_patch", map[string]any{"path": "~/notes/a.txt", "old_string": "two", "new_string": "three"})
	raw, err := os.ReadFile(filepath.Join(server.Home, "notes", "a.txt"))
	if err != nil || string(raw) != "one\nthree\n" {
		t.Fatalf("file on the target = %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(hostHome, "notes")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("this machine's home was written: %v", err)
	}
	if got := call("read_file", map[string]any{"path": "notes/a.txt"}); !strings.Contains(got.Text, "three") {
		t.Fatalf("read_file = %q", got.Text)
	}
	if got := call("search", map[string]any{"pattern": "thr.e"}); !strings.Contains(got.Text, "a.txt") {
		t.Fatalf("search = %q", got.Text)
	}
	if got := call("exec", map[string]any{"command": "pwd; cat notes/a.txt"}); !strings.Contains(got.Text, server.Home+"\none\nthree") {
		t.Fatalf("exec = %q", got.Text)
	}

	// An image on the target is copied here before the model gets it.
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(server.Home, "p.png"), picture.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := call("read_media", map[string]any{"path": "p.png"})
	if len(loaded.Attachments) != 1 {
		t.Fatalf("read_media = %+v", loaded)
	}
	att := loaded.Attachments[0]
	if !strings.HasPrefix(att.URI(), "file://") || filepath.Base(filepath.Dir(att.URI())) != "tool-output" || att.Name() != "p.png" || att.SHA256() == "" {
		t.Fatalf("attachment = %s %q, want the thread's own copy", att.URI(), att.Name())
	}
	// The copy is readable by its path in the same room, though the target
	// has no such file.
	stored := strings.TrimPrefix(att.URI(), "file://")
	if again := call("read_media", map[string]any{"path": stored}); len(again.Attachments) != 1 || again.Attachments[0].SHA256() != att.SHA256() {
		t.Fatalf("reading the stored copy = %+v", again)
	}

	if err := app.Delete(t.Context(), target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ssh.driver(t.Context(), target.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a removed target answered %v", err)
	}
}

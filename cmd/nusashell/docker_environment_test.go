package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appdocker "github.com/jahrulnr/nusashell/application/docker"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// The composed engine's Docker environment does a thread's work inside its
// container, offers nothing that reaches this computer, and serves the
// owner's Files, Git, and terminal tabs from the same place.
func TestDockerEnvironment(t *testing.T) {
	hostHome := t.TempDir()
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	eng := composeTest(t, cfg, secrets, "", t.TempDir(), testCredentials{})
	app := eng.docker.app
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		app.Shutdown()
		eng.logger.Close()
		eng.db.Close()
	})
	ctx := t.Context()
	st, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != dservice.DockerReady {
		if os.Getenv("NUSASHELL_DOCKER_TEST") != "" {
			t.Fatalf("Docker is %s: %s", st.State, st.Message)
		}
		t.Skipf("Docker is %s: %s", st.State, st.Message)
	}
	t.Setenv("HOME", hostHome)

	settings := appdocker.DefaultSettings()
	settings.Internet = false
	tpl, err := app.CreateTemplate(ctx, appdocker.TemplateInput{Name: "Box", Dockerfile: "FROM alpine/git:latest\n", Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.DeleteTemplate(context.Background(), tpl.ID) })
	if _, err := app.CreateContainer(ctx, tpl.ID, ""); apperror.As(err).Code() != "docker_not_built" {
		t.Fatalf("a container of an unbuilt template = %v", err)
	}
	if _, err := app.Build(ctx, tpl.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		list, err := app.Templates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if list[0].State == appdocker.TemplateReady {
			break
		}
		if list[0].Job != nil && list[0].Job.Phase == appdocker.PhaseFailed || time.Now().After(deadline) {
			t.Fatalf("build = %+v", list[0].Job)
		}
	}
	box, err := app.CreateContainer(ctx, tpl.ID, "")
	if err != nil || box.Name != "Box 1" || box.State != appdocker.ContainerNew {
		t.Fatalf("container = %+v, %v", box, err)
	}
	t.Cleanup(func() { _ = app.DeleteContainer(context.Background(), box.ID, false) })

	// A project's room in a container works in the container's folder.
	project, err := aggregate.NewProject("p_docker", "Shop", []string{hostHome}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.projectRepo.Create(ctx, project); err != nil {
		t.Fatal(err)
	}
	room, err := aggregate.NewConversation("c_room")
	if err == nil {
		err = errors.Join(room.SetEnvironment(enum.EnvironmentDocker, box.ID), room.SetProject(project.ID()))
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.convs.Save(ctx, room); err != nil {
		t.Fatal(err)
	}
	place := appconversation.Place{ConversationID: "c_room"}
	at, err := eng.conversations.OwnerPlace(ctx, place)
	if err != nil || at.Container != box.ID || !slices.Equal(at.Folders, []string{"/workspace"}) || at.ProjectID != project.ID() {
		t.Fatalf("place = %+v, %v", at, err)
	}

	driver, err := eng.docker.driver(ctx, box.ID)
	if err != nil {
		t.Fatal(err)
	}
	if driver.Machine() != "Box 1" || !driver.Contained() {
		t.Fatalf("machine = %q, contained = %v", driver.Machine(), driver.Contained())
	}
	for name := range eng.tools {
		_, offered := driver.Tool(name)
		allowed := slices.Contains(dockerTools.names, name) || slices.ContainsFunc(dockerTools.prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
		if offered != allowed {
			t.Errorf("tool %s is offered: %v", name, offered)
		}
	}
	inRoom := dservice.WithMachine(dservice.WithWorkspaceDir(dservice.WithConversationID(ctx, "c_room"), driver.FallbackRoot()), driver.Machine())
	call := func(name string, in map[string]any) string {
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
		res, err := tool.Execute(inRoom, c, func(string) {})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Text
	}
	call("write_file", map[string]any{"path": "src/a.txt", "content": "one\ntwo\n"})
	call("apply_patch", map[string]any{"path": "src/a.txt", "old_string": "two", "new_string": "three"})
	if got := call("exec", map[string]any{"command": "pwd; cat src/a.txt; ls " + hostHome + " 2>&1"}); !strings.Contains(got, "/workspace\none\nthree") || !strings.Contains(got, "No such file") {
		t.Fatalf("exec = %q", got)
	}
	if got := call("search", map[string]any{"pattern": "thr.e"}); !strings.Contains(got, "a.txt") {
		t.Fatalf("search = %q", got)
	}
	if got := driver.MachineSystem(); !strings.Contains(got, "Alpine") {
		t.Fatalf("system = %q", got)
	}

	// The Files tab.
	files, tree, err := eng.docker.files(ctx, box.ID)
	if err != nil {
		t.Fatal(err)
	}
	if home, err := tree.HomeDir(); err != nil || home != "/root" {
		t.Fatalf("home = %q, %v", home, err)
	}
	list, err := files.List(ctx, "/workspace/src", "", false, 0, 10)
	if err != nil || list.Total != 1 || list.Entries[0].Name != "a.txt" || *list.Entries[0].Size != 10 || list.Parent != "/workspace" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := files.Rename(ctx, "/workspace/src/a.txt", "b'1.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Upload(ctx, "/workspace/src", "b'1.txt", "", strings.NewReader("x")); apperror.As(err).Code() != "name_exists" {
		t.Fatalf("upload over a file = %v", err)
	}
	if _, err := files.Upload(ctx, "/workspace/src", "c.txt", "", strings.NewReader("sent")); err != nil {
		t.Fatal(err)
	}
	if res, err := files.Transfer(ctx, "copy", []string{"/workspace/src"}, "/workspace", "keep_both"); err != nil || res.Failed != nil || res.Done[0].Name != "src (2)" {
		t.Fatalf("copy = %+v, %v", res, err)
	}
	text, err := files.ReadText(ctx, "/workspace/src (2)/c.txt")
	if err != nil || text.Text != "sent" {
		t.Fatalf("text = %+v, %v", text, err)
	}
	if _, err := files.WriteText(ctx, text.Path, "edited", text.Digest); err != nil {
		t.Fatal(err)
	}
	if res, err := files.Delete(ctx, []string{"/workspace/src (2)"}, false); err != nil || res.Failed == nil || res.Failed.Code != "trash_unavailable" {
		t.Fatalf("trash = %+v, %v", res, err)
	}
	if res, err := files.Delete(ctx, []string{"/workspace/src (2)"}, true); err != nil || res.Failed != nil {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	if _, err := files.Delete(ctx, []string{"/workspace"}, true); err == nil {
		t.Fatal("the working folder can be deleted")
	}

	// The Git tab.
	call("exec", map[string]any{"command": "git init -q -b main . && git config user.email a@b.c && git config user.name A && git add -A && git commit -qm first && git init -q nested && printf 'ignored/\\n' > .gitignore && git init -q ignored/repo && echo more >> src/c.txt"})
	git, err := eng.docker.git(ctx, box.ID)
	if err != nil {
		t.Fatal(err)
	}
	if repo, err := git.Locate(ctx, "/workspace/src"); err != nil || repo.Root != "/workspace" {
		t.Fatalf("locate = %+v, %v", repo, err)
	}
	if found, err := git.Discover(ctx, "/workspace"); err != nil || !slices.Equal(found.Repos, []string{"/workspace", "/workspace/nested"}) {
		t.Fatalf("discover = %+v, %v", found, err)
	}
	status, err := git.Status(ctx, "/workspace")
	if err != nil || status.Branch != "main" || len(status.Changes) != 2 {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if f, err := git.Content(ctx, "/workspace", "src/c.txt", dservice.GitWorktree, 100); err != nil || f.Text != "sentmore\n" {
		t.Fatalf("content = %+v, %v", f, err)
	}
	if err := git.Delete(ctx, "/workspace", []string{".gitignore"}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(git.Stage(ctx, "/workspace", []string{"src/c.txt"})); err != nil {
		t.Fatal(err)
	}
	if made, err := git.Commit(ctx, "/workspace", "second"); err != nil || made.Subject != "second" {
		t.Fatalf("commit = %+v, %v", made, err)
	}
	var unavailable *dservice.GitUnavailable
	if _, err := git.Locate(ctx, "/etc"); !errors.As(err, &unavailable) || unavailable.Reason != dservice.GitNotRepo {
		t.Fatalf("a folder without git = %v", err)
	}

	// The owner's terminal.
	sh, err := containerShells{eng.docker, box.ID}.Open(ctx, dservice.ShellCommand{Dir: "/workspace/src"}, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	var seen strings.Builder
	read := func(want string) {
		t.Helper()
		buf := make([]byte, 4096)
		for !strings.Contains(seen.String(), want) {
			n, err := sh.Read(buf)
			seen.Write(buf[:n])
			if err != nil {
				t.Fatalf("terminal ended on %q", seen.String())
			}
		}
	}
	_, _ = sh.Write([]byte("stty size; echo in $((40+2)) $PWD\n"))
	read("in 42 /workspace/src")
	if !strings.Contains(seen.String(), "30 100") {
		t.Fatalf("terminal = %q", seen.String())
	}
	if v, err := app.Container(ctx, box.ID); err != nil || !v.Busy || v.State != appdocker.ContainerRunning || len(v.Threads) != 1 {
		t.Fatalf("with a terminal open = %+v, %v", v, err)
	}
	if err := sh.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(hostHome)
	entries = slices.DeleteFunc(entries, func(e fs.DirEntry) bool { return e.Name() == ".docker" }) // the docker command's own
	if err != nil || len(entries) != 0 {
		t.Fatalf("this computer was written: %v, %v", entries, err)
	}
	if _, err := os.Stat("/workspace"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the container's folder exists on this computer")
	}

	// Without its container the room runs nowhere.
	if err := app.DeleteContainer(ctx, box.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.conversations.OwnerPlace(ctx, place); apperror.As(err).Code() != "docker_container_missing" {
		t.Fatalf("a room without its container = %v", err)
	}
}

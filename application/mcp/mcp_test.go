package appmcp

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

type fakeRuntime struct {
	mu     sync.Mutex
	loaded [][]string
	status map[string]Status // nil answers the one server most tests add
	tools  []dservice.Tool
}

func (f *fakeRuntime) Load(_ context.Context, list []aggregate.MCPServer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for _, s := range list {
		names = append(names, s.Name())
	}
	f.loaded = append(f.loaded, names)
}

func (f *fakeRuntime) Tools() []dservice.Tool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.tools)
}

func (f *fakeRuntime) Status() map[string]Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != nil {
		return maps.Clone(f.status)
	}
	return map[string]Status{"gh": {Connected: true, Tools: 3}}
}

func (f *fakeRuntime) last() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loaded[len(f.loaded)-1]
}

func setup(t *testing.T) (*App, *fakeRuntime, *repomcpserver.Repository) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	rt := &fakeRuntime{}
	repo := repomcpserver.New(db, secrets)
	return New(repo, rt, nil, nil), rt, repo
}

func TestServers(t *testing.T) {
	app, rt, repo := setup(t)
	ctx := context.Background()
	on := true

	for _, name := range []string{"conversation", "browser", "memory", "chat", "board", "skill", "media", "fusion", "computer", "owner_mcp"} {
		if _, err := app.Create(ctx, Input{Name: name, Command: "x"}); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("built-in name %q = %v", name, err)
		}
	}
	if _, err := app.Create(ctx, Input{Name: "gh"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("stdio without a command = %v", err)
	}
	gh, err := app.Create(ctx, Input{Name: "gh", Command: "npx", Args: []string{"-y", "server"},
		Env: []Pair{{Name: "TOKEN", Value: "s3cret"}}, Enabled: &on})
	if err != nil {
		t.Fatal(err)
	}
	if gh.Status == nil || !gh.Status.Connected || len(gh.Env) != 1 || gh.Env[0] != "TOKEN" {
		t.Fatalf("created view = %+v", gh)
	}
	if _, err := app.Create(ctx, Input{Name: "gh", Command: "y"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("a duplicate name = %v", err)
	}
	remote, err := app.Create(ctx, Input{Name: "docs", Transport: "http", URL: "https://example.com/mcp",
		Headers: []Pair{{Name: "Authorization", Value: "Bearer k"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.last(); len(got) != 2 {
		t.Fatalf("runtime loaded %v", got)
	}

	// An edit that leaves a value empty keeps the stored one.
	readAt, _ := time.Parse(time.RFC3339Nano, gh.UpdatedAt)
	gh, err = app.Update(ctx, gh.ID, Input{Name: "gh", Command: "npx", Env: []Pair{{Name: "TOKEN"}, {Name: "MORE", Value: "m"}}}, readAt)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := repo.Get(ctx, gh.ID)
	if env := stored.Env(); env["TOKEN"] != "s3cret" || env["MORE"] != "m" {
		t.Fatalf("stored env = %v", env)
	}
	if _, err := app.Update(ctx, gh.ID, Input{Name: "gh", Command: "npx"}, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("a stale edit = %v", err)
	}

	if _, err := app.SetEnabled(ctx, remote.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := rt.last(); len(got) != 1 || got[0] != "gh" {
		t.Fatalf("runtime after disabling docs = %v", got)
	}
	agents := app.ForAgents(ctx)
	if len(agents) != 1 || agents[0].Env["TOKEN"] != "s3cret" || agents[0].Transport != enum.MCPStdio {
		t.Fatalf("agents get %+v", agents)
	}

	if err := app.Delete(ctx, gh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, gh.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleted server = %v", err)
	}
	if list, _ := app.List(ctx); len(list) != 1 || list[0].Name != "docs" || list[0].Headers[0] != "Authorization" {
		t.Fatalf("list = %+v", list)
	}
}

// Watch picks up a change made by another process.
func TestWatch(t *testing.T) {
	app, rt, repo := setup(t)
	ctx := t.Context()
	go app.Watch(ctx, 20*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	s, _ := aggregate.NewMCPServer("", "cli", time.Now())
	_ = s.SetStdio("x", nil, nil)
	if err := repo.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		rt.mu.Lock()
		n := len(rt.loaded)
		rt.mu.Unlock()
		if n > 0 && rt.last()[0] == "cli" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("watch did not reload")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func contributedServer(t *testing.T, id, name, command string, updated time.Time) aggregate.MCPServer {
	t.Helper()
	s, err := aggregate.NewMCPServer(id, name, updated)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStdio(command, []string{"--expanded"}, map[string]string{"ROOT": "/expanded/root"}); err != nil {
		t.Fatal(err)
	}
	return *s
}

func TestContributedServersJoinRuntimeAndAgentsButOwnerNameWins(t *testing.T) {
	app, rt, _ := setup(t)
	ctx := context.Background()
	_, err := app.Create(ctx, Input{Name: "shared", Command: "owner-command"})
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(2000, 0)
	app.contributed = func(context.Context) ([]aggregate.MCPServer, error) {
		return []aggregate.MCPServer{
			contributedServer(t, "mcp_plgshared", "shared", "plugin-command", stamp),
			contributedServer(t, "mcp_plgother", "plugin_only", "/expanded/plugin", stamp),
		}, nil
	}
	app.Reload(ctx)
	got := rt.last()
	if len(got) != 2 || got[0] != "shared" || got[1] != "plugin_only" {
		t.Fatalf("runtime names = %+v", got)
	}
	agents := app.ForAgents(ctx)
	if len(agents) != 2 || agents[0].Name != "shared" || agents[0].Command != "owner-command" {
		t.Fatalf("agent servers = %+v", agents)
	}
	if agents[1].Name != "plugin_only" || agents[1].Command != "/expanded/plugin" || agents[1].Args[0] != "--expanded" || agents[1].Env["ROOT"] != "/expanded/root" {
		t.Fatalf("plugin agent server = %+v", agents[1])
	}
	if list, err := app.List(ctx); err != nil || len(list) != 1 || list[0].Name != "shared" {
		t.Fatalf("management list includes contributed servers: %+v, %v", list, err)
	}
}

func TestContributedFailureStillLoadsOwnerServers(t *testing.T) {
	app, rt, _ := setup(t)
	ctx := context.Background()
	if _, err := app.Create(ctx, Input{Name: "owner", Command: "owner-command"}); err != nil {
		t.Fatal(err)
	}
	app.contributed = func(context.Context) ([]aggregate.MCPServer, error) {
		return nil, errors.New("plugin store glitch")
	}
	app.Reload(ctx)
	if got := rt.last(); len(got) != 1 || got[0] != "owner" {
		t.Fatalf("runtime names after contributed failure = %+v", got)
	}
	agents := app.ForAgents(ctx)
	if len(agents) != 1 || agents[0].Name != "owner" || agents[0].Command != "owner-command" {
		t.Fatalf("agent servers after contributed failure = %+v", agents)
	}
}

func TestSignatureIncludesContributedProjection(t *testing.T) {
	app, _, _ := setup(t)
	ctx := context.Background()
	enabled := false
	stamp := time.Unix(2000, 0)
	app.contributed = func(context.Context) ([]aggregate.MCPServer, error) {
		if !enabled {
			return nil, nil
		}
		return []aggregate.MCPServer{contributedServer(t, "mcp_plgone", "plugin_one", "run", stamp)}, nil
	}
	before := app.signature(ctx)
	enabled = true
	after := app.signature(ctx)
	if before == after {
		t.Fatalf("signature did not change when contributed server appeared: %q", before)
	}
	if !strings.Contains(after, "mcp_plgone") || !strings.Contains(after, "plugin_one") {
		t.Fatalf("signature misses contributed identity/name: %q", after)
	}
}

package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
	"github.com/jahrulnr/nusashell/migration"
)

// engineForConfig builds the smallest engine resolveBuilderModel needs:
// the live-config pair, pointed at the given file.
func engineForConfig(t *testing.T, cfg config.Config) *engine {
	t.Helper()
	return &engine{
		configStore: repoconfig.NewLocal(),
		configPath:  writeConfigForTest(t, cfg),
	}
}

func TestResolveBuilderModel(t *testing.T) {
	base := config.NewConfig()

	// skills.builder.model wins over models.chat.
	cfg := base
	cfg.Skills.Builder.Model = config.ModelRole{Provider: "bp", Model: "bm"}
	cfg.Models.Chat = config.ModelRole{Provider: "cp", Model: "cm"}
	eng := engineForConfig(t, cfg)
	p, m, err := eng.resolveBuilderModel(t.Context())
	if err != nil || p != "bp" || m != "bm" {
		t.Fatalf("builder model = %q/%q, %v", p, m, err)
	}

	// Empty builder model falls back to models.chat.
	cfg = base
	cfg.Models.Chat = config.ModelRole{Provider: "cp", Model: "cm"}
	eng = engineForConfig(t, cfg)
	p, m, err = eng.resolveBuilderModel(t.Context())
	if err != nil || p != "cp" || m != "cm" {
		t.Fatalf("fallback model = %q/%q, %v", p, m, err)
	}

	// An agent in either seat is refused with the key named.
	cfg = base
	cfg.Skills.Builder.Model = config.ModelRole{Agent: "builder-agent"}
	eng = engineForConfig(t, cfg)
	if _, _, err = eng.resolveBuilderModel(t.Context()); err == nil || !strings.Contains(err.Error(), "skills.builder.model") {
		t.Fatalf("agent builder model err = %v", err)
	}
	cfg = base
	cfg.Models.Chat = config.ModelRole{Agent: "chat-agent"}
	eng = engineForConfig(t, cfg)
	if _, _, err = eng.resolveBuilderModel(t.Context()); err == nil || !strings.Contains(err.Error(), "models.chat") {
		t.Fatalf("agent chat model err = %v", err)
	}

	// Both empty is the stated error.
	eng = engineForConfig(t, base)
	_, _, err = eng.resolveBuilderModel(t.Context())
	if err == nil || err.Error() != "no model for the skill builder: set skills.builder.model or models.chat" {
		t.Fatalf("empty model err = %v", err)
	}
}

func TestBuilderExecProbe(t *testing.T) {
	unavailable := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: false, Reason: "no landlock"}
	}
	noNet := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: true, NetworkConfined: false}
	}
	net := func() sandbox.Capabilities {
		return sandbox.Capabilities{Available: true, NetworkConfined: true}
	}

	// Not available: the probe's reason rides through.
	got := builderExecProbe(unavailable, func() bool { return true })
	if got.Available || got.Reason != "no landlock" {
		t.Fatalf("unavailable exec = %+v", got)
	}
	// Available, network not confined, no owner password: refused with
	// the API-reach reason.
	got = builderExecProbe(noNet, func() bool { return false })
	if got.Available || !strings.Contains(got.Reason, "owner password") {
		t.Fatalf("unconfined-network exec = %+v", got)
	}
	// Same host with an owner password: exec is offered, network open.
	got = builderExecProbe(noNet, func() bool { return true })
	if !got.Available || got.NetworkConfined {
		t.Fatalf("passworded exec = %+v", got)
	}
	// Network confined: offered with or without a password.
	for _, required := range []bool{false, true} {
		got = builderExecProbe(net, func() bool { return required })
		if !got.Available || !got.NetworkConfined {
			t.Fatalf("confined-network exec (required=%v) = %+v", required, got)
		}
	}
}

func TestRoomToolAllowlister(t *testing.T) {
	builder, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	b, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.SetBuild(b); err != nil {
		t.Fatal(err)
	}
	reviewer, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := reviewer.SetReviewOf("p_x"); err != nil {
		t.Fatal(err)
	}
	plain, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}

	execOK := func() bool { return true }
	list := roomToolAllowlister(execOK)

	tools, ok := list(builder)
	if !ok || !slices.Equal(tools, dservice.BuilderRoomTools) {
		t.Fatalf("builder tools = %v, %v", tools, ok)
	}
	tools, ok = list(reviewer)
	if !ok || !slices.Equal(tools, dservice.ReviewRoomTools) {
		t.Fatalf("review tools = %v, %v", tools, ok)
	}
	if _, ok = list(plain); ok {
		t.Fatal("an ordinary room must stay unbound")
	}
	if _, ok = list(nil); ok {
		t.Fatal("a nil room must stay unbound")
	}

	// No sandbox on the host: exec leaves the builder's list.
	list = roomToolAllowlister(func() bool { return false })
	tools, ok = list(builder)
	if !ok || slices.Contains(tools, "exec") {
		t.Fatalf("builder tools without exec = %v", tools)
	}
	if len(tools) != len(dservice.BuilderRoomTools)-1 {
		t.Fatalf("builder tools lost more than exec: %v", tools)
	}
}

// scopeProjects is the smallest drepo.Project roomScope needs: one
// seeded project behind Get.
type scopeProjects struct{ p *aggregate.Project }

func (f scopeProjects) Create(context.Context, *aggregate.Project) error { return nil }
func (f scopeProjects) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (f scopeProjects) Get(context.Context, string) (*aggregate.Project, error) { return f.p, nil }
func (f scopeProjects) List(context.Context) ([]aggregate.Project, error)       { return nil, nil }
func (f scopeProjects) Delete(context.Context, string) error                    { return nil }

// A builder room's sandbox scope grants the scanned runtimes read-only —
// Root then Exe after the project folders — and puts their Bin directories
// ahead of PATH (ADR-0019 §7). Gated on a host that can confine exec, the
// same way the runner tests gate theirs.
func TestRoomScopeGrantsRuntimes(t *testing.T) {
	if caps := sandbox.Probe(); !caps.Available {
		t.Skipf("sandbox unavailable on this host: %s", caps.Reason)
	}
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	auth, err := appauth.New(repoauth.New(db), password.Bcrypt{Cost: 4}, enum.AuthModeOn, false)
	if err != nil {
		t.Fatal(err)
	}
	project, err := aggregate.NewProject("p_ref", "Reference", []string{"/ref/a", "/ref/b"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	eng := &engine{
		auth:        auth,
		projectRepo: scopeProjects{p: project},
		storageDir:  t.TempDir(),
	}
	old := scanRuntimes
	t.Cleanup(func() { scanRuntimes = old })
	scanRuntimes = func(string) []toolchain.Runtime {
		return []toolchain.Runtime{{
			Name: "python", Command: "python3",
			Exe: "/r/bin/python3", Bin: "/r/bin", Root: "/r",
		}}
	}

	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	b, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "p_ref")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetBuild(b); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace("/stage/room")

	scope, ok, err := eng.roomScope(conv)
	if err != nil || !ok || scope.Sandbox == nil {
		t.Fatalf("room scope = %+v, %v, %v; want a sandbox scope", scope, ok, err)
	}
	wantRO := []string{"/ref/a", "/ref/b", "/r", "/r/bin/python3"}
	if !slices.Equal(scope.Sandbox.ReadOnly, wantRO) {
		t.Fatalf("ReadOnly = %v, want %v", scope.Sandbox.ReadOnly, wantRO)
	}
	if !slices.Equal(scope.Sandbox.Path, []string{"/r/bin"}) {
		t.Fatalf("Path = %v, want [/r/bin]", scope.Sandbox.Path)
	}
	if !slices.Equal(scope.Sandbox.ReadWrite, []string{"/stage/room"}) {
		t.Fatalf("ReadWrite = %v", scope.Sandbox.ReadWrite)
	}
}

// The nomination window counts only review-nominated builder rooms —
// Build.Source naming a c_ room — created at or after the cutoff. Owner
// builds, older rooms, and non-build rooms do not spend the day's
// nominations.
func TestRecentNominations(t *testing.T) {
	since := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	mk := func(source string, created time.Time, build bool) drepo.ConversationInfo {
		info := drepo.ConversationInfo{ID: "c_x", CreatedAt: created}
		if build {
			b, err := valueobject.NewSkillBuild(source, "")
			if err != nil {
				t.Fatal(err)
			}
			info.Build = b
		}
		return info
	}
	infos := []drepo.ConversationInfo{
		mk("c_review1", since.Add(time.Hour), true),  // inside, nominated
		mk("c_review2", since, true),                 // at the cutoff, counts
		mk("owner", since.Add(2*time.Hour), true),    // owner build: no
		mk("c_review3", since.Add(-time.Hour), true), // before the window: no
		mk("", since.Add(time.Hour), false),          // not a build room: no
	}
	if got := recentNominations(infos, since); got != 2 {
		t.Fatalf("recent nominations = %d, want 2", got)
	}
	if got := recentNominations(nil, since); got != 0 {
		t.Fatalf("empty list = %d, want 0", got)
	}
}

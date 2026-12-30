package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// learnedProjects answers Get with one canned project or error; the
// learned-skills gate reads nothing else.
type learnedProjects struct {
	project *aggregate.Project
	err     error
}

func (p learnedProjects) Create(context.Context, *aggregate.Project) error { return nil }
func (p learnedProjects) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (p learnedProjects) Get(context.Context, string) (*aggregate.Project, error) {
	return p.project, p.err
}
func (p learnedProjects) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (p learnedProjects) Delete(context.Context, string) error              { return nil }

func localProject(t *testing.T, only bool) *aggregate.Project {
	t.Helper()
	p, err := aggregate.NewProject("p1", "P", []string{"/tmp"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocalModelsOnly(only)
	return p
}

// The rule reaches exactly the rooms whose turns may write learned
// skills: the owner's thread, the resident, and a sidekick on either
// machine; never a watch room, a sandboxed one, a confined contact turn,
// a project that keeps model calls local or cannot be read, or a room
// with no folder to name.
func TestLearnedSkillsGate(t *testing.T) {
	local := EnvironmentBundle{DefaultRoot: "/ws"}
	ssh := EnvironmentBundle{DefaultRoot: "~", MachineName: "box", WorkspaceStore: repoworkspace.NewLocal()}
	sshRootless := EnvironmentBundle{MachineName: "box", WorkspaceStore: repoworkspace.NewLocal()}

	for _, tc := range []struct {
		name       string
		prepare    func(*aggregate.Conversation) error
		ctx        func(context.Context) context.Context
		driver     EnvironmentDriver
		projects   drepo.Project
		learned    string
		wantDir    string
		wantRemote bool
	}{
		{name: "owner room", driver: local, learned: "/learned", wantDir: "/learned"},
		{name: "resident room", prepare: func(c *aggregate.Conversation) error { c.SetResident(true); return nil },
			driver: local, learned: "/learned", wantDir: "/learned"},
		{name: "sidekick room", prepare: func(c *aggregate.Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") },
			driver: local, learned: "/learned", wantDir: "/learned"},
		{name: "watch room", prepare: func(c *aggregate.Conversation) error { return c.SetWatchOf("c_resident") },
			driver: local, learned: "/learned"},
		{name: "sandboxed room", prepare: func(c *aggregate.Conversation) error { return c.SetSandboxed() },
			driver: local, learned: "/learned"},
		{name: "confined contact turn",
			ctx: func(ctx context.Context) context.Context {
				return dservice.WithContactAccess(ctx, valueobject.AccessRules{})
			},
			driver: local, learned: "/learned"},
		{name: "local-only project",
			prepare:  func(c *aggregate.Conversation) error { return c.SetProject("p1") },
			projects: learnedProjects{project: localProject(t, true)},
			driver:   local, learned: "/learned"},
		{name: "unreadable project",
			prepare:  func(c *aggregate.Conversation) error { return c.SetProject("p1") },
			projects: learnedProjects{err: errors.New("project store is gone")},
			driver:   local, learned: "/learned"},
		{name: "SSH room with workspace",
			prepare: func(c *aggregate.Conversation) error { c.SetWorkspace("/remote/ws"); return nil },
			driver:  ssh, learned: "/learned", wantDir: "/remote/ws/.agents/skills", wantRemote: true},
		{name: "SSH room without workspace", driver: sshRootless, learned: "/learned"},
		{name: "no learned dir configured", driver: local},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv, err := aggregate.NewConversation("")
			if err != nil {
				t.Fatal(err)
			}
			if tc.prepare != nil {
				if err := tc.prepare(conv); err != nil {
					t.Fatal(err)
				}
			}
			d := Deps{LearnedSkillsDir: tc.learned, Projects: tc.projects}
			ctx := t.Context()
			if tc.ctx != nil {
				ctx = tc.ctx(ctx)
			}
			got, err := d.learnedSkills(ctx, conv, tc.driver)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantDir == "" {
				if got.Dir != "" || got.Rule != "" {
					t.Fatalf("learned = %+v, want none", got)
				}
				return
			}
			if got.Dir != tc.wantDir {
				t.Fatalf("dir = %q, want %q", got.Dir, tc.wantDir)
			}
			if strings.Contains(got.Rule, "{{") {
				t.Fatalf("rule kept a placeholder: %q", got.Rule)
			}
			if !strings.Contains(got.Rule, tc.wantDir) {
				t.Fatalf("rule does not name %q:\n%s", tc.wantDir, got.Rule)
			}
			if tc.wantRemote && !strings.Contains(got.Rule, "another machine") {
				t.Fatalf("remote rule missing its machine wording:\n%s", got.Rule)
			}
			if !tc.wantRemote && strings.Contains(got.Rule, "another machine") {
				t.Fatalf("local rule carries the remote wording:\n%s", got.Rule)
			}
		})
	}
}

// A room committed before the section existed keeps its head
// byte-identical: the rule reaches the model as exactly one appended
// reminder at the next step, goes quiet after, and leaves a "was
// removed" line when the room stops qualifying.
func TestLearnedSkillsHeadLifecycle(t *testing.T) {
	d, projects := projectDeps(t)
	d.LearnedSkillsDir = "" // no rule yet — the room commits without it
	driver := EnvironmentBundle{DefaultRoot: "/ws"}
	seedRoom(t, d.Convs, "learned-room", "go")

	conv := turnPass(t, d, "learned-room", driver)
	head := conv.Head()
	if strings.Contains(head, "# Learned skills") {
		t.Fatal("head carries a learned-skills section it was not configured for")
	}

	// The install learns the folder: one reminder lands, the head stays.
	d.LearnedSkillsDir = "/learned"
	conv = turnPass(t, d, "learned-room", driver)
	if conv.Head() != head {
		t.Fatal("the committed head moved — it must stay byte-identical")
	}
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("reminders = %d, want exactly 1", len(reminders))
	}
	if !strings.Contains(reminders[0], "/learned") || strings.Contains(reminders[0], "{{") {
		t.Fatalf("reminder = %q", reminders[0])
	}

	// Quiet while nothing changes.
	conv = turnPass(t, d, "learned-room", driver)
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("unchanged pass reminders = %d, want still 1", got)
	}

	// Moving into a local-only project removes the section.
	p := projectWith(t, projects, "Owner-only project text.")
	p.SetLocalModelsOnly(true)
	if err := projects.Update(t.Context(), p, p.UpdatedAt()); err != nil {
		t.Fatal(err)
	}
	fresh, err := d.Convs.Load(t.Context(), "learned-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetProject(p.ID()); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), fresh); err != nil {
		t.Fatal(err)
	}
	conv = turnPass(t, d, "learned-room", driver)
	reminders = headReminders(conv)
	if len(reminders) != 2 {
		t.Fatalf("removal pass reminders = %d, want 2", len(reminders))
	}
	if !strings.Contains(reminders[1], `Head section "learned_skills" was removed.`) {
		t.Fatalf("removal reminder = %q", reminders[1])
	}
}

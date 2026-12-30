package job

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func sshRoom(t *testing.T, targetID string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("c_remote")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetEnvironment(enum.EnvironmentSSH, targetID); err != nil {
		t.Fatal(err)
	}
	return conv
}

// A room bound to a machine gets that machine or an error the owner can act
// on — never this one.
func TestSSHRoomNeverRunsHere(t *testing.T) {
	d := Deps{Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: EnvironmentBundle{DefaultRoot: "/here"}}}
	if _, err := d.environment(t.Context(), sshRoom(t, "ssh_1")); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("a build with no SSH answered %v", err)
	}
	d.SSH = func(_ context.Context, id string) (EnvironmentDriver, error) {
		if id != "ssh_1" {
			return nil, apperror.NewNotFoundError("ssh target "+id, nil)
		}
		return EnvironmentBundle{DefaultRoot: "~", MachineName: "box"}, nil
	}
	driver, err := d.environment(t.Context(), sshRoom(t, "ssh_1"))
	if err != nil || driver.Machine() != "box" {
		t.Fatalf("driver = %v, %v", driver, err)
	}
	for _, target := range []string{"", "ssh_removed"} {
		if driver, err := d.environment(t.Context(), sshRoom(t, target)); driver != nil || apperror.As(err).Code() != "ssh_target_missing" {
			t.Errorf("target %q = %v, %v", target, driver, err)
		}
	}
}

// The model is told which machine its tools work on.
func TestHeadNamesTheMachine(t *testing.T) {
	conv := sshRoom(t, "ssh_1")
	conv.SetWorkspace("/srv/app")
	driver := EnvironmentBundle{DefaultRoot: "~", MachineName: "box"}
	ctx := Deps{}.headCanonCtx(t.Context(), conv, driver)
	sections, _, err := Deps{}.headSections(ctx, conv, driver)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sections {
		if s.name == headWorkspace {
			if !strings.HasPrefix(s.text, "workspace changed to /srv/app on the SSH machine \"box\".") {
				t.Fatalf("workspace section = %q", s.text)
			}
			return
		}
	}
	t.Fatal("no workspace section")
}

// The machine is known only once something connects, and the context
// records are what connects: the first head already names its shell.
func TestHeadNamesTheMachinesShell(t *testing.T) {
	for system, want := range map[string]string{
		"Windows AMD64": "It runs Windows AMD64: commands run in cmd.exe",
		"Linux x86_64":  "It runs Linux x86_64: commands run in /bin/sh.",
		"Darwin arm64":  "It runs Darwin arm64: commands run in /bin/sh.",
		"":              "The remote OS and command shell are not known yet",
	} {
		learned := ""
		driver := &connectingDriver{
			EnvironmentBundle: EnvironmentBundle{DefaultRoot: "~", MachineName: "box", System: func() string { return learned }},
			connect:           func() { learned = system },
		}
		conv := sshRoom(t, "ssh_1")
		sections, _, err := Deps{}.headSections(Deps{}.headCanonCtx(t.Context(), conv, driver), conv, driver)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(sections, func(s headSection) bool { return s.name == headWorkspace })
		if i < 0 {
			t.Fatalf("%q: no workspace section", system)
		}
		text := sections[i].text
		if !strings.Contains(text, want) {
			t.Errorf("%q: workspace section = %q, want %q", system, text, want)
		}
		if system == "" && (strings.Contains(text, "cmd.exe") || strings.Contains(text, "/bin/sh")) {
			t.Errorf("unknown OS: workspace section guesses a shell: %q", text)
		}
	}
}

// connectingDriver learns its machine when its context records render, as
// the project_context record does over SSH.
type connectingDriver struct {
	EnvironmentBundle
	connect func()
}

func (d *connectingDriver) ToolContexts(context.Context, map[string]bool) ([]ToolContext, error) {
	d.connect()
	return nil, nil
}

// sshSendDeps is hydrationDeps plus an SSH driver that serves the same
// scripted model, so a remote room's turn runs end to end.
func sshSendDeps(t *testing.T, spy *selectionSpy) Deps {
	t.Helper()
	d := hydrationDeps(t, spy)
	d.SSH = func(context.Context, string) (EnvironmentDriver, error) {
		return EnvironmentBundle{
			DefaultRoot: t.TempDir(),
			Services:    map[enum.Style]dservice.TextModelService{enum.StyleCompletion: spy},
		}, nil
	}
	return d
}

// A project is this machine's folders: a fresh room cannot open inside
// one on another machine, and the refusal stores nothing.
func TestFreshRemoteRoomRefusesAProject(t *testing.T) {
	spy := &selectionSpy{}
	d := sshSendDeps(t, spy)
	project, err := aggregate.NewProject("p_x", "", []string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d.Projects = workspaceProjects{project: project}
	err = sendFresh(t, d, "room", "gw1", "m1", SendOptions{
		Environment:         enum.EnvironmentSSH,
		EnvironmentTargetID: "ssh_1",
		Project:             project.ID(),
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 400 || ae.Code() != "project_local_only" {
		t.Fatalf("err = %v, want 400 project_local_only", err)
	}
	if _, err := d.Convs.Load(t.Context(), "room"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("room stored despite the refusal: %v", err)
	}
}

// A fusion with an agent on either side cannot run on another machine —
// agents live here. The send refuses before the room exists, whichever end
// leads; a provider pair is fine there.
func TestFreshRemoteRoomRefusesAgentFusion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lead     valueobject.FusionSide
		sidekick valueobject.FusionSide
		wantCode string
	}{
		{"provider pair", providerSide(t, enum.Effort("")), providerSide(t, enum.Effort("")), ""},
		{"agent lead", agentSide(t, "claude", "", nil), providerSide(t, enum.Effort("")), "fusion_local_only"},
		{"agent sidekick", providerSide(t, enum.Effort("")), agentSide(t, "claude", "", nil), "fusion_local_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &selectionSpy{}
			d := sshSendDeps(t, spy)
			fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
			d.Fusions = fusions
			fusionWith(t, fusions, tc.lead, tc.sidekick)
			err := sendFresh(t, d, "room", "", "", SendOptions{
				Environment:         enum.EnvironmentSSH,
				EnvironmentTargetID: "ssh_1",
				Fusion:              "fusion_t",
			})
			if tc.wantCode == "" {
				if err != nil {
					t.Fatal(err)
				}
				info, err := d.Convs.Info(t.Context(), "room")
				if err != nil {
					t.Fatal(err)
				}
				if info.FusionID != "fusion_t" || info.Environment != enum.EnvironmentSSH {
					t.Fatalf("room = %+v, want fusion_t on ssh", info)
				}
				return
			}
			ae := apperror.As(err)
			if ae == nil || ae.StatusCode() != 400 || ae.Code() != tc.wantCode {
				t.Fatalf("err = %v, want 400 %s", err, tc.wantCode)
			}
			if _, err := d.Convs.Load(t.Context(), "room"); apperror.As(err).StatusCode() != 404 {
				t.Fatalf("room stored despite the refusal: %v", err)
			}
		})
	}
}

// A plain agent pick is local-only too: the room refuses the bind before
// it exists, with its own code.
func TestFreshRemoteRoomRefusesPlainAgent(t *testing.T) {
	spy := &selectionSpy{}
	d := sshSendDeps(t, spy)
	err := sendFresh(t, d, "room", "", "", SendOptions{
		Environment:         enum.EnvironmentSSH,
		EnvironmentTargetID: "ssh_1",
		Agent:               "claude",
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 400 || ae.Code() != "agent_local_only" {
		t.Fatalf("err = %v, want 400 agent_local_only", err)
	}
	if _, err := d.Convs.Load(t.Context(), "room"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("room stored despite the refusal: %v", err)
	}
}

// A contact's folder grants name folders on this machine, so a restricted
// contact is refused in a room that works on another.
func TestRestrictedContactRefusedOnAnotherMachine(t *testing.T) {
	contact, err := aggregate.NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	adm := aggregate.AdmitSender("telegram", contact, false, nil, enum.UnknownSenderRefuse)
	adm.Access = guardRules("/srv/app", valueobject.GuardCheckpoints{})
	d := Deps{Contacts: &fakeContactAccess{adm: adm}}
	conv := sshRoom(t, "ssh_1")
	conv.SetWorkspace("/srv/app")
	_, _, err = d.bindContactAccess(t.Context(), conv, EnvironmentBundle{MachineName: "box"}, channelChatSource(), nil)
	if apperror.As(err).Code() != "channel_access" || !strings.Contains(apperror.As(err).Error(), "another machine") {
		t.Fatalf("err = %v", err)
	}
}

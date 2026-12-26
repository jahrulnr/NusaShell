package job

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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

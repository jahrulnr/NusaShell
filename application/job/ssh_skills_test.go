package job

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
)

// sshSkillDriver builds the environment an SSH room gets for the skills
// catalog: the overlay of the base catalog and the workspace port over
// the "remote" tree, with the skills tool bound to it — the way
// cmd/nusashell wires it.
func sshSkillDriver(t *testing.T, base *scriptedSkillsStore) EnvironmentBundle {
	t.Helper()
	overlay := reposkill.NewRemote(base, repoworkspace.NewLocal())
	tool, err := toolskill.NewSkillsTool(overlay)
	if err != nil {
		t.Fatal(err)
	}
	return EnvironmentBundle{
		DefaultRoot:    "~",
		MachineName:    "box",
		WorkspaceStore: repoworkspace.NewLocal(),
		SkillCatalog:   overlay,
		Tools:          map[string]dservice.Tool{"skills": tool},
	}
}

func writeRemoteSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, ".agents", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A room on another machine sees that workspace's own skills in its head:
// the catalog section lists them as workspace skills, and a later change
// lands as the usual skills reminder.
func TestSSHRoomHeadListsRemoteWorkspaceSkills(t *testing.T) {
	remote := t.TempDir()
	writeRemoteSkill(t, remote, "remotex", "a skill that lives on the box")
	base := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	driver := sshSkillDriver(t, base)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:  repoconversation.NewConversationRepository(t.TempDir()),
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	seedRoom(t, d.Convs, "ssh-skills-room", "go")
	fresh, err := d.Convs.Load(t.Context(), "ssh-skills-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	fresh.SetWorkspace(remote)
	if err := d.Convs.Save(t.Context(), fresh); err != nil {
		t.Fatal(err)
	}

	conv := turnPass(t, d, "ssh-skills-room", driver)
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	announced := conv.Announced()[headSkills]
	if !strings.Contains(announced, "- remotex [workspace]: a skill that lives on the box") {
		t.Fatalf("announced catalog lacks the remote skill:\n%s", announced)
	}
	if !strings.Contains(conv.Head(), "- remotex [workspace]") {
		t.Fatalf("head lacks the remote skill:\n%s", conv.Head())
	}

	// A skill that appears on the machine later lands as a skills change —
	// a fresh overlay stands in for the TTL cache expiring.
	writeRemoteSkill(t, remote, "remotey", "added on the box later")
	driver = sshSkillDriver(t, base)
	conv = turnPass(t, d, "ssh-skills-room", driver)
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("reminders = %d, want the one skills change", len(reminders))
	}
	added, _, _ := skillsNotice(t, conv)
	if !slices.Equal(added, []string{"remotey"}) {
		t.Fatalf("added = %v, want [remotey]", added)
	}
}

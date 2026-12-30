package job

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// learnedSkills answers where this room's turns may write skills and the
// rule that says so; both empty when the room gets none.
func (d Deps) learnedSkills(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) (dservice.LearnedSkills, error) {
	if !conv.Marks().LearnsSkills() {
		return dservice.LearnedSkills{}, nil
	}
	if rules, scoped := dservice.ContactAccessFrom(ctx); scoped && !rules.Unrestricted() {
		return dservice.LearnedSkills{}, nil
	}
	if roomUnderLocalRule(ctx, d.Projects, conv.ProjectID()) {
		return dservice.LearnedSkills{}, nil
	}
	var dir, name string
	machine := ""
	if driver != nil {
		machine = driver.Machine()
	}
	if machine != "" {
		// Another machine keeps what it learns beside that workspace's
		// own skills; a room with no workspace has no folder to name.
		workspace := TurnWorkspace(conv, driver)
		if workspace == "" || driver.Workspace() == nil {
			return dservice.LearnedSkills{}, nil
		}
		dir = driver.Workspace().Paths().Join(workspace, ".agents", "skills")
		name = "learned-skills-remote"
	} else {
		dir, name = d.LearnedSkillsDir, "learned-skills"
	}
	if dir == "" {
		return dservice.LearnedSkills{}, nil
	}
	rule := strings.TrimRight(strings.ReplaceAll(prompt.SystemPrompt(name), "{{SKILLS_DIR}}", dir), "\n")
	return dservice.LearnedSkills{Dir: dir, Rule: rule}, nil
}

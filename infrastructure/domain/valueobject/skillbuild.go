package valueobject

import (
	"errors"
	"strings"
)

// SkillBuild marks a room as a skill builder room (#318): who started the
// build and which project's folders the builder may read as references.
type SkillBuild struct {
	Source  string // "owner", or the id of the review room that nominated it
	Project string // the reference project's id; "" = none
}

// SkillBuildOwner is the Source of a build the owner started.
const SkillBuildOwner = "owner"

// NewSkillBuild validates a marker: the source is "owner" or a review
// room's id (c_…), and the project, when set, is a project id (p_…).
func NewSkillBuild(source, project string) (SkillBuild, error) {
	if source != SkillBuildOwner && !strings.HasPrefix(source, "c_") {
		return SkillBuild{}, errors.New(`a skill build's source is "owner" or the nominating review room's id`)
	}
	if project != "" && !strings.HasPrefix(project, "p_") {
		return SkillBuild{}, errors.New("a skill build's reference project is a project id")
	}
	return SkillBuild{Source: source, Project: project}, nil
}

// IsZero reports an ordinary room.
func (b SkillBuild) IsZero() bool { return b.Source == "" }

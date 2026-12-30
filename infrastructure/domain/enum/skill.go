package enum

// SkillRoot names where a skill lives. Learned skills are written only to the
// nusashell root; the other roots are read-only sources.
type SkillRoot string

const (
	SkillRootBuiltin   SkillRoot = "builtin"
	SkillRootPlugin    SkillRoot = "plugin"
	SkillRootNusashell SkillRoot = "nusashell"
	SkillRootGlobal    SkillRoot = "global"
	SkillRootWorkspace SkillRoot = "workspace"
)

func (r SkillRoot) String() string { return string(r) }

func ParseSkillRoot(v string) (SkillRoot, bool) {
	switch r := SkillRoot(v); r {
	case SkillRootBuiltin, SkillRootPlugin, SkillRootNusashell, SkillRootGlobal, SkillRootWorkspace:
		return r, true
	}
	return "", false
}

// Group is the catalog display group a root belongs to: learned is the
// nusashell root the agents write; owner is the owner's folders — global and
// workspace; builtin and plugin are the read-only sources.
func (r SkillRoot) Group() SkillGroup {
	switch r {
	case SkillRootNusashell:
		return SkillGroupLearned
	case SkillRootGlobal, SkillRootWorkspace:
		return SkillGroupOwner
	case SkillRootBuiltin:
		return SkillGroupBuiltin
	case SkillRootPlugin:
		return SkillGroupPlugin
	}
	return ""
}

// SkillGroup is the closed set of catalog display groups, in the order
// the page lists them: Rank is that order, so a page sorts by group then
// name and never mixes groups.
type SkillGroup string

const (
	SkillGroupLearned SkillGroup = "learned"
	SkillGroupOwner   SkillGroup = "owner"
	SkillGroupBuiltin SkillGroup = "builtin"
	SkillGroupPlugin  SkillGroup = "plugin"
)

func (g SkillGroup) String() string { return string(g) }

func ParseSkillGroup(v string) (SkillGroup, bool) {
	switch g := SkillGroup(v); g {
	case SkillGroupLearned, SkillGroupOwner, SkillGroupBuiltin, SkillGroupPlugin:
		return g, true
	}
	return "", false
}

// Rank is the group's place in the catalog order; an unknown group sorts
// last rather than fail, though the catalog only ever produces the four.
func (g SkillGroup) Rank() int {
	switch g {
	case SkillGroupLearned:
		return 0
	case SkillGroupOwner:
		return 1
	case SkillGroupBuiltin:
		return 2
	case SkillGroupPlugin:
		return 3
	}
	return 4
}

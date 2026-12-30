package enum

import "testing"

func TestSkillRootParsesTheFiveRootsOnly(t *testing.T) {
	for _, v := range []string{"builtin", "plugin", "nusashell", "global", "workspace"} {
		if _, ok := ParseSkillRoot(v); !ok {
			t.Errorf("root %q rejected", v)
		}
	}
	for _, v := range []string{"", "Global", "learned", "user"} {
		if _, ok := ParseSkillRoot(v); ok {
			t.Errorf("root %q accepted", v)
		}
	}
}

func TestSkillRootGroupsIntoTheFourDisplayGroups(t *testing.T) {
	want := map[SkillRoot]SkillGroup{
		SkillRootNusashell: SkillGroupLearned,
		SkillRootGlobal:    SkillGroupOwner,
		SkillRootWorkspace: SkillGroupOwner,
		SkillRootBuiltin:   SkillGroupBuiltin,
		SkillRootPlugin:    SkillGroupPlugin,
	}
	for root, group := range want {
		if got := root.Group(); got != group {
			t.Errorf("root %q groups as %q, want %q", root, got, group)
		}
	}
}

func TestSkillGroupParsesTheFourGroupsOnly(t *testing.T) {
	for _, v := range []string{"learned", "owner", "builtin", "plugin"} {
		if _, ok := ParseSkillGroup(v); !ok {
			t.Errorf("group %q rejected", v)
		}
	}
	// Source values are not groups: the page's chips speak display groups.
	for _, v := range []string{"", "nusashell", "global", "workspace", "Learned"} {
		if _, ok := ParseSkillGroup(v); ok {
			t.Errorf("group %q accepted", v)
		}
	}
}

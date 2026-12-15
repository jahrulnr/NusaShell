package skill

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A pass may start only while some change can pass the learned budget. A full
// library the loop owns still can patch or delete; one it does not own cannot.
func TestLearnedFrozenReason(t *testing.T) {
	learned := func(level enum.SkillLevel) LiveSkill {
		return LiveSkill{Root: enum.SkillRootNusashell, Name: "release-notes", Description: "Use when writing release notes", Level: level}
	}
	const used = len("release-notes") + len("Use when writing release notes")
	userSkill := LiveSkill{Root: enum.SkillRootGlobal, Name: "team-style", Description: strings.Repeat("s", 4000), Level: enum.SkillLevelUser}
	cases := []struct {
		name   string
		budget int
		live   []LiveSkill
		frozen bool
	}{
		{"no budget refuses every change", 0, nil, true},
		{"room left for a create", used + 1, []LiveSkill{learned(enum.SkillLevelUser)}, false},
		{"full, and the loop owns none of it", used, []LiveSkill{learned(enum.SkillLevelUser)}, true},
		{"full, and the loop owns one", used, []LiveSkill{learned(enum.SkillLevelAgent)}, false},
		{"an owner's skill never fills the learned budget", used + 1, []LiveSkill{learned(enum.SkillLevelUser), userSkill}, false},
		{"an empty library has room", used, nil, false},
	}
	for _, c := range cases {
		reason := learnedFrozenReason(c.budget, c.live)
		if (reason != "") != c.frozen {
			t.Errorf("%s: reason %q, frozen want %v", c.name, reason, c.frozen)
		}
	}
}

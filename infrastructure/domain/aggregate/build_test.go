package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mustBuild(t *testing.T, source, project string) valueobject.SkillBuild {
	t.Helper()
	b, err := valueobject.NewSkillBuild(source, project)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSetBuildMarksTheRoomOnce(t *testing.T) {
	c := mustChildConv(t, "c_build")
	b := mustBuild(t, valueobject.SkillBuildOwner, "p_ref")
	if err := c.SetBuild(b); err != nil {
		t.Fatal(err)
	}
	if c.Build() != b {
		t.Fatalf("Build = %+v, want %+v", c.Build(), b)
	}
	// The same marker again is the opener's own retry shape, not a change.
	if err := c.SetBuild(b); err != nil {
		t.Fatal(err)
	}
	if err := c.SetBuild(mustBuild(t, "c_OTHER", "")); err == nil {
		t.Fatal("a builder room's marker changed")
	}
	if c.Build() != b {
		t.Fatalf("Build drifted to %+v after a refused change", c.Build())
	}
}

func TestSetBuildRefusesBadShapes(t *testing.T) {
	c := mustChildConv(t, "c_build")
	if err := c.SetBuild(valueobject.SkillBuild{}); err == nil {
		t.Fatal("the zero marker was accepted")
	}
}

// A builder room is a system kind like the review, worker, sidekick,
// watch, resident, fusion-lead, and studio rooms: it never shares one
// room with another.
func TestSetBuildRefusesOtherSystemKinds(t *testing.T) {
	b := mustBuild(t, valueobject.SkillBuildOwner, "")
	for _, tc := range []struct {
		name    string
		prepare func(*Conversation) error
	}{
		{"review", func(c *Conversation) error { return c.SetReviewOf("conv:c_src") }},
		{"worker", func(c *Conversation) error { return c.SetWorker("c_parent", "", "", false) }},
		{"sidekick", func(c *Conversation) error { return c.SetSidekickOf("c_lead") }},
		{"watch", func(c *Conversation) error { return c.SetWatchOf("c_res") }},
		{"resident", func(c *Conversation) error { c.SetResident(true); return nil }},
		{"fusion", func(c *Conversation) error { return c.SetFusion("f_x") }},
		{"studio", func(c *Conversation) error { return c.SetStudio(enum.ModelTypeImage) }},
	} {
		c := mustChildConv(t, "c_build_"+tc.name)
		if err := tc.prepare(c); err != nil {
			t.Fatalf("%s setup: %v", tc.name, err)
		}
		if err := c.SetBuild(b); err == nil {
			t.Errorf("SetBuild on a %s room succeeded", tc.name)
		}
	}
}

package valueobject

import "testing"

func TestNewSkillBuildAcceptsItsShapes(t *testing.T) {
	for _, tc := range []struct{ source, project string }{
		{SkillBuildOwner, ""},
		{SkillBuildOwner, "p_abc"},
		{"c_ABC", ""},
	} {
		b, err := NewSkillBuild(tc.source, tc.project)
		if err != nil {
			t.Fatalf("NewSkillBuild(%q, %q) = %v", tc.source, tc.project, err)
		}
		if b.Source != tc.source || b.Project != tc.project || b.IsZero() {
			t.Fatalf("NewSkillBuild(%q, %q) = %+v", tc.source, tc.project, b)
		}
	}
}

func TestNewSkillBuildRefusesBadShapes(t *testing.T) {
	for _, tc := range []struct{ source, project string }{
		{"", ""},
		{"someone", ""},
		{"sprop_X", ""},
		{SkillBuildOwner, "abc"},
	} {
		if _, err := NewSkillBuild(tc.source, tc.project); err == nil {
			t.Fatalf("NewSkillBuild(%q, %q) accepted", tc.source, tc.project)
		}
	}
}

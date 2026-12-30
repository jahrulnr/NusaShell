package aggregate

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// roleMark is one of the four stored marks a room can carry, with the
// setter that claims it.
func roleMarks(t *testing.T) []struct {
	name string
	set  func(*Conversation) error
} {
	t.Helper()
	return []struct {
		name string
		set  func(*Conversation) error
	}{
		{"sandboxed", func(c *Conversation) error { return c.SetSandboxed() }},
		{"sidekick", func(c *Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") }},
		{"watch", func(c *Conversation) error { return c.SetWatchOf("c_res") }},
		{"resident", func(c *Conversation) error { return c.SetResident(true) }},
	}
}

// A room holds at most one role: every ordered pair of the four marks has
// the second claim refused, and the marks stay what the first claim left.
func TestSecondRoleMarkIsRefused(t *testing.T) {
	marks := roleMarks(t)
	for _, a := range marks {
		for _, z := range marks {
			if a.name == z.name {
				continue
			}
			t.Run(a.name+" then "+z.name, func(t *testing.T) {
				c := mustChildConv(t, "c_room")
				if err := a.set(c); err != nil {
					t.Fatalf("%s: %v", a.name, err)
				}
				before := c.Marks()
				if err := z.set(c); !errors.Is(err, ErrRoomHasRole) {
					t.Fatalf("%s then %s = %v, want ErrRoomHasRole", a.name, z.name, err)
				}
				if c.Marks() != before {
					t.Fatalf("refused %s changed marks to %+v, want %+v", z.name, c.Marks(), before)
				}
			})
		}
	}
}

// The sandbox mark keeps its runtime, fusion, and project: a marked room
// takes neither an agent binding nor a fusion lead, and a room that has
// either refuses the mark, whichever order the two arrive in.
func TestSandboxedRoomKeepsItsBinding(t *testing.T) {
	t.Run("sandboxed then agent", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetSandboxed(); err != nil {
			t.Fatal(err)
		}
		if err := c.BindAgent("a_x"); !errors.Is(err, ErrRoomSandboxed) {
			t.Fatalf("BindAgent = %v, want ErrRoomSandboxed", err)
		}
	})
	t.Run("agent then sandboxed", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.BindAgent("a_x"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetSandboxed(); !errors.Is(err, ErrRoomSandboxed) {
			t.Fatalf("SetSandboxed = %v, want ErrRoomSandboxed", err)
		}
	})
	t.Run("sandboxed then fusion", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetSandboxed(); err != nil {
			t.Fatal(err)
		}
		if err := c.SetFusion("f_x"); !errors.Is(err, ErrRoomSandboxed) {
			t.Fatalf("SetFusion = %v, want ErrRoomSandboxed", err)
		}
	})
	t.Run("fusion then sandboxed", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetFusion("f_x"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetSandboxed(); !errors.Is(err, ErrRoomSandboxed) {
			t.Fatalf("SetSandboxed = %v, want ErrRoomSandboxed", err)
		}
	})
}

// A sidekick works for its lead; it never leads a fusion of its own, in
// either order.
func TestSidekickNeverLeadsFusion(t *testing.T) {
	t.Run("sidekick then fusion", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetSideOf(enum.RoomSidekick, "c_lead"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetFusion("f_x"); !errors.Is(err, ErrSideLeads) {
			t.Fatalf("SetFusion = %v, want ErrSideLeads", err)
		}
	})
	t.Run("fusion then sidekick", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetFusion("f_x"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetSideOf(enum.RoomSidekick, "c_lead"); !errors.Is(err, ErrSideLeads) {
			t.Fatalf("SetSidekickOf = %v, want ErrSideLeads", err)
		}
	})
}

// Watch and resident rooms keep their own folder: they join no project.
// A room that joins a project and is then marked loses the project.
func TestOwnWorkspaceRolesAndProjects(t *testing.T) {
	const project = "p_AAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, tc := range []struct {
		name string
		mark func(*Conversation) error
	}{
		{"resident", func(c *Conversation) error { return c.SetResident(true) }},
		{"watch", func(c *Conversation) error { return c.SetWatchOf("c_res") }},
	} {
		t.Run(tc.name+" refuses project", func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := tc.mark(c); err != nil {
				t.Fatal(err)
			}
			if err := c.SetProject(project); !errors.Is(err, ErrResidentNoProject) {
				t.Fatalf("SetProject = %v, want ErrResidentNoProject", err)
			}
		})
	}
	t.Run("project then watch clears it", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetProject(project); err != nil {
			t.Fatal(err)
		}
		if err := c.SetWatchOf("c_res"); err != nil {
			t.Fatal(err)
		}
		if c.ProjectID() != "" {
			t.Fatalf("watch room kept project %q", c.ProjectID())
		}
	})
}

// Resident, watch, and sandboxed rooms run on this machine only; the
// refusal lands whichever side asks second.
func TestLocalOnlyMarksRefuseSSH(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*Conversation) error
	}{
		{"resident", func(c *Conversation) error { return c.SetResident(true) }},
		{"watch", func(c *Conversation) error { return c.SetWatchOf("c_res") }},
		{"sandboxed", func(c *Conversation) error { return c.SetSandboxed() }},
	} {
		t.Run(tc.name+" then ssh", func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := tc.mark(c); err != nil {
				t.Fatal(err)
			}
			if err := c.SetEnvironment(enum.EnvironmentSSH, ""); !errors.Is(err, ErrRoomNeedsLocal) {
				t.Fatalf("SetEnvironment = %v, want ErrRoomNeedsLocal", err)
			}
		})
		t.Run("ssh then "+tc.name, func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := c.SetEnvironment(enum.EnvironmentSSH, ""); err != nil {
				t.Fatal(err)
			}
			if err := tc.mark(c); !errors.Is(err, ErrRoomNeedsLocal) {
				t.Fatalf("mark = %v, want ErrRoomNeedsLocal", err)
			}
		})
	}
}

// Every role but the owner's own thread needs a conversational runtime,
// and the sandbox mark needs the harness; a studio room takes none of
// them, in either order.
func TestRolesRefuseStudio(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*Conversation) error
	}{
		{"resident", func(c *Conversation) error { return c.SetResident(true) }},
		{"watch", func(c *Conversation) error { return c.SetWatchOf("c_res") }},
		{"sidekick", func(c *Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") }},
		{"sandboxed", func(c *Conversation) error { return c.SetSandboxed() }},
	} {
		t.Run("studio then "+tc.name, func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := c.SetStudio(enum.ModelTypeImage); err != nil {
				t.Fatal(err)
			}
			if err := tc.mark(c); !errors.Is(err, ErrStudioRoom) {
				t.Fatalf("mark = %v, want ErrStudioRoom", err)
			}
		})
		t.Run(tc.name+" then studio", func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := tc.mark(c); err != nil {
				t.Fatal(err)
			}
			if err := c.SetStudio(enum.ModelTypeImage); !errors.Is(err, ErrStudioRoom) {
				t.Fatalf("SetStudio = %v, want ErrStudioRoom", err)
			}
		})
	}
}

// Claiming the same mark twice is a no-op; moving a link to another
// parent is a second role and refuses.
func TestRoleMarksIdempotentAndLinksFixed(t *testing.T) {
	for _, tc := range roleMarks(t) {
		t.Run(tc.name+" twice", func(t *testing.T) {
			c := mustChildConv(t, "c_room")
			if err := tc.set(c); err != nil {
				t.Fatal(err)
			}
			if err := tc.set(c); err != nil {
				t.Fatalf("second %s = %v, want nil", tc.name, err)
			}
		})
	}
	t.Run("sidekick link cannot move", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetSideOf(enum.RoomSidekick, "c_lead"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetSideOf(enum.RoomSidekick, "c_other"); !errors.Is(err, ErrRoomHasRole) {
			t.Fatalf("SetSidekickOf = %v, want ErrRoomHasRole", err)
		}
		if c.Marks().SidekickOf != "c_lead" {
			t.Fatalf("sidekick moved to %q", c.Marks().SidekickOf)
		}
	})
	t.Run("watch link cannot move", func(t *testing.T) {
		c := mustChildConv(t, "c_room")
		if err := c.SetWatchOf("c_res"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetWatchOf("c_other"); !errors.Is(err, ErrRoomHasRole) {
			t.Fatalf("SetWatchOf = %v, want ErrRoomHasRole", err)
		}
		if c.Marks().WatchOf != "c_res" {
			t.Fatalf("watch moved to %q", c.Marks().WatchOf)
		}
	})
}

package aggregate

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// The resident assistant works in its own folder: it never joins a project, and
// becoming resident leaves any project it was in. A fork is an ordinary room.
func TestResidentRoomStaysOutOfProjects(t *testing.T) {
	c, err := NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetProject("p_AAAAAAAAAAAAAAAAAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
	c.SetResident(true)
	if c.ProjectID() != "" {
		t.Fatalf("resident room kept project %q", c.ProjectID())
	}
	if err := c.SetProject("p_AAAAAAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, ErrResidentNoProject) {
		t.Fatalf("SetProject = %v, want ErrResidentNoProject", err)
	}
	fork, err := c.Fork()
	if err != nil || fork.Marks().Resident {
		t.Fatalf("fork resident = %v, %v", fork.Marks().Resident, err)
	}
}

// Role().HeadPrompt() is the one rule every runtime asks for the resident
// role prompt: the resident room and its heartbeat watch room carry it;
// every other room — a sidekick included — does not.
func TestHeadPrompt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		apply func(*Conversation) error
		want  bool
	}{
		{name: "ordinary room", want: false},
		{name: "resident room", apply: func(c *Conversation) error { c.SetResident(true); return nil }, want: true},
		{name: "watch room", apply: func(c *Conversation) error { return c.SetWatchOf("c_resident") }, want: true},
		{name: "sidekick room", apply: func(c *Conversation) error { return c.SetSideOf(enum.RoomSidekick, "c_lead") }, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewConversation("")
			if err != nil {
				t.Fatal(err)
			}
			if tc.apply != nil {
				if err := tc.apply(c); err != nil {
					t.Fatal(err)
				}
			}
			if got := c.Role().HeadPrompt() != ""; got != tc.want {
				t.Fatalf("HeadPrompt set = %v, want %v", got, tc.want)
			}
		})
	}
}

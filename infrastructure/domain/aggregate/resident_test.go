package aggregate

import (
	"errors"
	"testing"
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
	if err != nil || fork.Resident() {
		t.Fatalf("fork resident = %v, %v", fork.Resident(), err)
	}
}

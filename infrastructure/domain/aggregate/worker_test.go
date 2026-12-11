package aggregate

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func mustChildConv(t *testing.T, id string) *Conversation {
	t.Helper()
	c, err := NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSetWorkerMarksAnEphemeralChild(t *testing.T) {
	c := mustChildConv(t, "w1")
	if err := c.SetWorker("c_parent", "audit", "", true); err != nil {
		t.Fatal(err)
	}
	if c.WorkerOf() != "c_parent" || c.WorkerGroup() != "audit" || c.WorkerEnvelope() != enum.WorkerEnvelopeRead || !c.WorkerNotify() {
		t.Fatalf("worker fields = of:%q group:%q env:%q notify:%v", c.WorkerOf(), c.WorkerGroup(), c.WorkerEnvelope(), c.WorkerNotify())
	}
}

func TestSetWorkerRefusesBadShapes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		parent  string
		env     enum.WorkerEnvelope
		prepare func(*Conversation)
	}{
		{"self parent", "w1", "", nil},
		{"empty parent", "", "", nil},
		{"bad parent id", "../escape", "", nil},
		{"bad envelope", "c_parent", "admin", nil},
		{"on a sidekick", "c_parent", "", func(c *Conversation) {
			if err := c.SetSidekickOf("c_lead"); err != nil {
				t.Fatal(err)
			}
		}},
		{"on a fusion lead", "c_parent", "", func(c *Conversation) {
			if err := c.SetFusion("f1"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mustChildConv(t, "w1")
			if tc.prepare != nil {
				tc.prepare(c)
			}
			if err := c.SetWorker(tc.parent, "", tc.env, false); err == nil {
				t.Fatal("SetWorker accepted an invalid shape")
			}
		})
	}
}

func TestWorkerRoomCannotTakeOtherRelations(t *testing.T) {
	c := mustChildConv(t, "w1")
	if err := c.SetWorker("c_parent", "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSidekickOf("c_lead"); err == nil {
		t.Fatal("a worker became a sidekick")
	}
	if err := c.SetFusion("f1"); err == nil {
		t.Fatal("a worker became a fusion lead")
	}
	w := mustChildConv(t, "w2")
	if err := w.SetWorker("c_parent", strings.Repeat("x", 200), "", false); err == nil {
		t.Fatal("an over-long group was accepted")
	}
}

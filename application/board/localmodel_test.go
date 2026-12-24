package appboard

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// boardFlagProjects answers every project id with a project whose
// local-models switch the test set.
type boardFlagProjects struct {
	drepo.Project
	on map[string]bool
}

func (p boardFlagProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	proj, err := aggregate.NewProject(id, "P-"+id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		return nil, err
	}
	if p.on[id] {
		proj.SetLocalModelsOnly(true)
	}
	return proj, nil
}

// A ticket whose project keeps model calls on this machine wakes a room
// under the same rule with its content; a room outside it — a stale watch
// left by a moved thread — gets the notice and nothing else (ADR-0021
// point 5).
func TestWakeWithholdsSwitchedTicketContentOutsideTheRule(t *testing.T) {
	fx := setupBoardOptions(t, Options{Projects: boardFlagProjects{on: map[string]bool{"p_1": true}}})
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Quiet fix")
	// c_a created the ticket and watches it inside p_1; c_b shares the
	// project, c_other sits in p_2. The watch API refuses a cross-project
	// watch, so the stale row goes straight to the repo — the shape a moved
	// room leaves behind.
	if err := fx.repo.Watch(ctx, v.ID, "c_b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := fx.repo.Watch(ctx, v.ID, "c_other", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.ThreadActor("c_a", "fox", "Fox room"), v.Ref, CommentInput{Body: "the fix details"}); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_other")
	fx.flushPending("c_b")

	var outside, inside string
	for _, c := range fx.waker.snapshot() {
		switch c.convID {
		case "c_other":
			outside = c.text
		case "c_b":
			inside = c.text
		}
	}
	if outside == "" {
		t.Fatal("the outside room got no wake")
	}
	if !strings.Contains(outside, "local models only") {
		t.Fatalf("outside wake lost its notice: %q", outside)
	}
	if strings.Contains(outside, "fix details") || strings.Contains(outside, "Quiet fix") {
		t.Fatalf("outside wake carried ticket content: %q", outside)
	}
	if inside == "" || !strings.Contains(inside, "fix details") {
		t.Fatalf("inside wake lost its content: %q", inside)
	}
}

// With the switch off in every project the wake is what it was.
func TestWakeUnchangedWhenNoProjectIsSwitched(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Plain fix")
	if err := fx.repo.Watch(ctx, v.ID, "c_other", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.ThreadActor("c_a", "fox", "Fox room"), v.Ref, CommentInput{Body: "plain details"}); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_other")
	for _, c := range fx.waker.snapshot() {
		if c.convID == "c_other" && !strings.Contains(c.text, "plain details") {
			t.Fatalf("off-path wake changed: %q", c.text)
		}
	}
}

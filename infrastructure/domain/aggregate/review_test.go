package aggregate

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestSetReviewOfMarksTheRoomOnce(t *testing.T) {
	c := mustChildConv(t, "c_review")
	if err := c.SetReviewOf("conv:c_src"); err != nil {
		t.Fatal(err)
	}
	if c.ReviewOf() != "conv:c_src" {
		t.Fatalf("ReviewOf = %q, want conv:c_src", c.ReviewOf())
	}
	// The same scope again is the pass's own retry shape, not a change.
	if err := c.SetReviewOf(" conv:c_src "); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReviewOf("p_other"); err == nil {
		t.Fatal("a review room's scope changed")
	}
	if c.ReviewOf() != "conv:c_src" {
		t.Fatalf("ReviewOf drifted to %q after a refused change", c.ReviewOf())
	}
}

func TestSetReviewOfRefusesBadShapes(t *testing.T) {
	c := mustChildConv(t, "c_review")
	if err := c.SetReviewOf(""); err == nil {
		t.Fatal("an empty scope was accepted")
	}
	if err := c.SetReviewOf("   "); err == nil {
		t.Fatal("a blank scope was accepted")
	}
}

func TestSetReviewOfRefusesAStudioRoom(t *testing.T) {
	c := mustChildConv(t, "c_studio")
	if err := c.SetStudio(enum.ModelTypeImage); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReviewOf("conv:c_src"); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("SetReviewOf on studio = %v, want ErrStudioRoom", err)
	}
}

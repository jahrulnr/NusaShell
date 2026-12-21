package entity

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestTicketCommentRequiresTextOrFileAndTrimsBody(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	author := valueobject.ThreadActor("c_1", "fox", "")
	if _, err := NewTicketComment("", "tk_1", author, " \n", nil, now); err == nil {
		t.Fatal("empty comment accepted")
	}
	c, err := NewTicketComment("", "tk_1", author, "  evidence attached  ", []TicketFile{{ID: "u_1", Name: "shot.png", MediaType: "image/png", SHA256: "ab", Size: 12}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Body() != "evidence attached" || c.ID() == "" || !strings.HasPrefix(c.ID(), "cm_") || len(c.Files()) != 1 || !c.CreatedAt().Equal(now) {
		t.Fatalf("comment = %+v", c)
	}
}

func TestTicketCommentLimits(t *testing.T) {
	now := time.Now()
	author := valueobject.OwnerActor()
	if _, err := NewTicketComment("", "tk_1", author, strings.Repeat("x", MaxCommentBody+1), nil, now); err == nil {
		t.Fatal("overlong body accepted")
	}
	files := make([]TicketFile, MaxCommentFiles+1)
	for i := range files {
		files[i] = TicketFile{ID: "u_f", Size: 1}
	}
	if _, err := NewTicketComment("", "tk_1", author, "", files, now); err == nil {
		t.Fatal("too many files accepted")
	}
	if _, err := NewTicketComment("", "tk_1", author, "", []TicketFile{{ID: "u_big", Size: MaxTicketFileBytes + 1}}, now); err == nil {
		t.Fatal("oversized file accepted")
	}
}

func TestTicketCommentEditBody(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	author := valueobject.OwnerActor()
	files := []TicketFile{{ID: "u_1", Name: "shot.png", MediaType: "image/png", SHA256: "ab", Size: 12}}
	c, err := NewTicketComment("cm_fixed", "tk_1", author, "first draft", files, now)
	if err != nil {
		t.Fatal(err)
	}
	c.SetSeq(41)
	if err := c.EditBody("  second draft  "); err != nil {
		t.Fatal(err)
	}
	if c.Body() != "second draft" || c.ID() != "cm_fixed" || c.TicketID() != "tk_1" || c.Author() != author ||
		!c.CreatedAt().Equal(now) || c.Seq() != 41 || len(c.Files()) != 1 || c.Files()[0].ID != "u_1" {
		t.Fatalf("edited comment = %+v", c)
	}
	if err := c.EditBody(strings.Repeat("x", MaxCommentBody+1)); err == nil {
		t.Fatal("overlong edit accepted")
	}
	if c.Body() != "second draft" {
		t.Fatalf("failed edit changed body to %q", c.Body())
	}
	textOnly, err := NewTicketComment("", "tk_1", author, "text", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := textOnly.EditBody("   "); err == nil {
		t.Fatal("empty edit on a text-only comment accepted")
	}
	if err := c.EditBody(" \n "); err != nil || c.Body() != "" {
		t.Fatalf("attachment-only comment cannot go empty: body=%q err=%v", c.Body(), err)
	}
}

func TestTicketActivityCarriesChangeFields(t *testing.T) {
	at := time.UnixMilli(1)
	actor := valueobject.OwnerActor()
	a := TicketActivity{TicketID: "tk_1", Actor: actor, Kind: enum.TicketActivityStatus, Field: "status", From: "todo", To: "done", At: at}
	if a.TicketID != "tk_1" || a.Actor != actor || a.Kind != enum.TicketActivityStatus || a.Field != "status" || a.From != "todo" || a.To != "done" || !a.At.Equal(at) {
		t.Fatalf("activity = %+v", a)
	}
}

package aggregate

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestStudioInvariants(t *testing.T) {
	c, err := NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetStudio(enum.ModelTypeText); err == nil {
		t.Fatal("a text studio was accepted")
	}
	if err := c.SetStudio(enum.ModelTypeImage); err != nil {
		t.Fatal(err)
	}
	if c.Runtime() != enum.RuntimeStudio || c.Studio() != enum.ModelTypeImage {
		t.Fatalf("studio runtime = %s kind %s", c.Runtime(), c.Studio())
	}

	music, err := NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := music.SetStudio(enum.ModelTypeMusic); err != nil || music.Studio() != enum.ModelTypeMusic {
		t.Fatalf("a music studio = %v kind %s", err, music.Studio())
	}
	if err := c.BindAgent("claude"); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("BindAgent on studio = %v, want ErrStudioRoom", err)
	}
	if err := c.SetFusion("fusion"); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("SetFusion on studio = %v, want ErrStudioRoom", err)
	}
	if err := c.SetSideOf(enum.RoomSidekick, "lead"); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("SetSidekickOf on studio = %v, want ErrStudioRoom", err)
	}
	if err := c.SetPersona("persona"); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("SetPersona(non-default) on studio = %v, want ErrStudioRoom", err)
	}
	if err := c.SetPersona(DefaultPersonaID); err != nil {
		t.Fatalf("the default persona is a no-op on a studio: %v", err)
	}
}

func TestSetStudioRequiresEmptyUnboundRoom(t *testing.T) {
	c, _ := NewConversation("")
	if err := c.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetStudio(enum.ModelTypeImage); !errors.Is(err, ErrStudioRoom) {
		t.Fatalf("studio over agent = %v, want ErrStudioRoom", err)
	}

	c, _ = NewConversation("")
	m, err := entity.NewMessage(enum.RoleUser, "draw")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(m)
	if err := c.SetStudio(enum.ModelTypeImage); err == nil {
		t.Fatal("studio was chosen after the first message")
	}
}

func TestStudioOptionsAndFork(t *testing.T) {
	c, _ := NewConversation("")
	if err := c.SetStudioOptions(valueobject.MediaOptions{}); err == nil {
		t.Fatal("studio options were set on a chat room")
	}
	if err := c.SetStudio(enum.ModelTypeVideo); err != nil {
		t.Fatal(err)
	}
	opts, err := valueobject.NewMediaOptions("google", map[string]any{"seed": 7}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetStudioOptions(opts); err != nil {
		t.Fatal(err)
	}
	params, err := valueobject.NewStudioParams("16:9", "", "1080p", 0, 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetStudioParams(params); err != nil {
		t.Fatal(err)
	}
	c.SetProviderID("gw1")
	c.SetModelID("video-1")
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if fork.Runtime() != enum.RuntimeStudio || fork.Studio() != enum.ModelTypeVideo || fork.ProviderID() != "gw1" || fork.ModelID() != "video-1" {
		t.Fatalf("fork binding = runtime %s studio %s provider %s model %s", fork.Runtime(), fork.Studio(), fork.ProviderID(), fork.ModelID())
	}
	if got := fork.StudioOptions().Values()["seed"]; got != 7.0 {
		t.Fatalf("fork options seed = %#v", got)
	}
	if fork.StudioParams().AspectRatio() != "16:9" || fork.StudioParams().Resolution() != "1080p" || fork.StudioParams().Duration() != 8 {
		t.Fatalf("fork params = %#v", fork.StudioParams())
	}
}

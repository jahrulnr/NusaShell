package job

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repopersona "github.com/jahrulnr/nusashell/infrastructure/repository/persona"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
	"path/filepath"
)

func personaDeps(t *testing.T) Deps {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Personas:    repopersona.New(db),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
}

// The provider reads the room's persona after NusaShell's own prompt.
func TestRunTurnAppendsRoomPersonaToSystemPrompt(t *testing.T) {
	d := personaDeps(t)
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetPersona("researcher"); err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(svc.sawPrompt, "# Persona: Researcher") {
		t.Fatalf("system prompt carries no persona:\n%s", svc.sawPrompt[max(0, len(svc.sawPrompt)-400):])
	}
}

// A room whose persona was deleted runs the default one, and says so.
func TestRoomPersonaFallsBackToDefaultWhenDeleted(t *testing.T) {
	d := personaDeps(t)
	conv, _ := aggregate.NewConversation("room")
	p, _ := aggregate.NewPersona("", "Gone", time.Now())
	_ = p.SetInstructions("x")
	if err := conv.SetPersona(p.ID()); err != nil {
		t.Fatal(err)
	}
	got, err := d.RoomPersona(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if got != "" || conv.PersonaID() != aggregate.DefaultPersonaID {
		t.Fatalf("persona = %q, room on %q; want the default", got, conv.PersonaID())
	}
}

// learnedStyle blocks: the style block rides only a persona that opted in,
// never a confined turn, and only when the learned-lines source answers.
func TestRoomPersonaAppendsLearnedStyle(t *testing.T) {
	style := "## Learned style\n\nHow the owner likes to be answered, taken from the owner's own messages. This persona's own instructions win where they speak to the same thing.\n\n- answer in Indonesian"
	d := personaDeps(t)
	d.LearnedBlocks = func(context.Context) (string, string, error) { return "", style, nil }
	conv, _ := aggregate.NewConversation("room")
	if err := conv.SetPersona(aggregate.DefaultPersonaID); err != nil {
		t.Fatal(err)
	}
	got, err := d.RoomPersona(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, style) {
		t.Fatalf("persona = %q; want the learned style block appended", got)
	}
}

// A persona with learnedStyle off gets its own instructions alone.
func TestRoomPersonaSkipsStyleWhenFlagOff(t *testing.T) {
	d := personaDeps(t)
	d.LearnedBlocks = func(context.Context) (string, string, error) {
		return "", "## Learned style\n\n- never", nil
	}
	conv, _ := aggregate.NewConversation("room")
	if err := conv.SetPersona("researcher"); err != nil {
		t.Fatal(err)
	}
	got, err := d.RoomPersona(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "## Learned style") {
		t.Fatalf("a flag-off persona received the style block:\n%s", got)
	}
}

// A confined contact turn never sees owner-derived learned text.
func TestRoomPersonaConfinedGetsNoStyle(t *testing.T) {
	d := personaDeps(t)
	d.LearnedBlocks = func(context.Context) (string, string, error) {
		return "", "## Learned style\n\n- never", nil
	}
	conv, _ := aggregate.NewConversation("room")
	if err := conv.SetPersona(aggregate.DefaultPersonaID); err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithContactAccess(t.Context(), valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
	})
	got, err := d.RoomPersona(ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "## Learned style") {
		t.Fatalf("a confined turn received the style block:\n%s", got)
	}
}

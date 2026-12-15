package job

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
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

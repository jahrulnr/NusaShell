package appconversation

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeBoard answers GetTicket from a fixed map; the rest of the port stays
// the embedded interface's zero value.
type fakeBoard struct {
	drepo.Board
	tickets map[string]*aggregate.Ticket
}

func (f *fakeBoard) GetTicket(_ context.Context, id string) (*aggregate.Ticket, error) {
	t, ok := f.tickets[id]
	if !ok {
		return nil, aggregate.ErrTicketNotFound
	}
	return t, nil
}

// fakeSkills answers List with a fixed set of catalog names.
type fakeSkills struct {
	drepo.Skills
	names []string
}

func (f *fakeSkills) List(context.Context, string) (drepo.SkillCatalog, error) {
	catalog := drepo.SkillCatalog{}
	for _, name := range f.names {
		catalog.Skills = append(catalog.Skills, drepo.Skill{Name: name})
	}
	return catalog, nil
}

// withCatalog swaps the local environment's skill catalog for the fake.
func withCatalog(app *ConversationApp, names ...string) {
	env := app.deps.Environments[enum.EnvironmentLocal].(appjob.EnvironmentBundle)
	env.SkillCatalog = &fakeSkills{names: names}
	app.deps.Environments[enum.EnvironmentLocal] = env
}

func newTicketForSkills(t *testing.T, body string) *aggregate.Ticket {
	t.Helper()
	tk, err := aggregate.NewTicket("", "p_1", "Fix the thing", body, "", "", valueobject.OwnerActor(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// A ticket reference is stamped at send time with the skills its body's
// "## Relevant skills" section names, filtered to the room's catalog behind
// "board"; the stored reference and the note the model reads both carry
// them.
func TestSendStampsTicketSkills(t *testing.T) {
	var mu sync.Mutex
	var body string
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(raw)
		mu.Unlock()
		okHandler(w, r)
	})
	tk := newTicketForSkills(t, "## Summary\nFix it.\n\n## Relevant skills\n- `coding-workflow`: follow the workflow\n")
	withCatalog(app, "board", "coding-workflow")
	app.deps.Board = &fakeBoard{tickets: map[string]*aggregate.Ticket{tk.ID(): tk}}

	text := "please look at #7 now"
	ref, err := valueobject.NewReference(enum.ReferenceTicket.String(), tk.ID(), "#7", "", 15, 17)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "ticket-skills-room", "gw1", "m1", text, nil, appjob.SendOptions{References: []valueobject.Reference{ref}}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "ticket-skills-room")
	if err != nil {
		t.Fatal(err)
	}
	got := conv.Messages()[0].References()
	if len(got) != 1 {
		t.Fatalf("stored references = %+v", got)
	}
	if want := []string{"board", "coding-workflow"}; !slices.Equal(got[0].Skills(), want) {
		t.Fatalf("stored skills = %v, want %v", got[0].Skills(), want)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(body, `Read the \"board\" and \"coding-workflow\" skills with read_skill`) {
		t.Fatalf("model request does not name the skills: %s", body)
	}
}

// A ticket whose body has no Relevant skills section stamps board only.
func TestSendStampsTicketSkillsBoardOnly(t *testing.T) {
	app, _ := fixture(t, okHandler)
	tk := newTicketForSkills(t, "## Summary\nFix it.\n")
	withCatalog(app, "board", "coding-workflow")
	app.deps.Board = &fakeBoard{tickets: map[string]*aggregate.Ticket{tk.ID(): tk}}

	text := "please look at #7 now"
	ref, err := valueobject.NewReference(enum.ReferenceTicket.String(), tk.ID(), "#7", "", 15, 17)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "ticket-board-room", "gw1", "m1", text, nil, appjob.SendOptions{References: []valueobject.Reference{ref}}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "ticket-board-room")
	if err != nil {
		t.Fatal(err)
	}
	got := conv.Messages()[0].References()
	if len(got) != 1 {
		t.Fatalf("stored references = %+v", got)
	}
	if want := []string{"board"}; !slices.Equal(got[0].Skills(), want) {
		t.Fatalf("stored skills = %v, want %v", got[0].Skills(), want)
	}
}

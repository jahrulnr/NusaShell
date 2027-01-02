package appcombo

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repocombo "github.com/jahrulnr/nusashell/infrastructure/repository/combo"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// newApp wires the use case over real storage with two providers: "cloud",
// and "here", whose server is this computer. Each has the model "m".
func newApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(filepath.Join(dir, "providers"), secrets)
	for id, url := range map[string]string{"cloud": "https://cloud.test/v1", "here": "http://127.0.0.1:9/v1"} {
		p, err := aggregate.NewProvider(id, id, url, enum.StyleCompletion)
		if err != nil {
			t.Fatal(err)
		}
		m, err := entity.NewModel("m")
		if err != nil {
			t.Fatal(err)
		}
		p.SetModels([]entity.Model{m})
		if err := providers.Save(t.Context(), &p); err != nil {
			t.Fatal(err)
		}
	}
	combos := repocombo.New(db)
	app := New(combos, NewCatalog(combos, providers, repoagent.New(filepath.Join(dir, "agents"), nil)), nil)
	// A clock that moves on every read, so each save is a version of its own.
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	app.now = func() time.Time { now = now.Add(time.Second); return now }
	return app
}

var cloudM = MemberInput{ProviderID: "cloud", ModelID: "m", Effort: "high"}

// The list keeps its order and each member its own settings, and the view
// says where each one is passed over.
func TestComboRoundTripAndPlaces(t *testing.T) {
	app := newApp(t)
	v, err := app.Create(t.Context(), Input{Name: "  Always   answers ", Members: []MemberInput{
		cloudM,
		{AgentID: "claude", ModelID: "opus", Options: []valueobject.ConfigSelection{{ID: "mode", Value: "plan"}}},
		{ProviderID: "here", ModelID: "m"},
		{ProviderID: "cloud", ModelID: "retired"},
		{ProviderID: "gone", ModelID: "m"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := app.List(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	v = list[0]
	if v.Name != "Always answers" || v.Mode != "ordered" || len(v.Members) != 5 || v.Members[0].Effort != "high" || v.Members[1].Options[0].Value != "plan" {
		t.Fatalf("stored combo = %+v", v)
	}
	for i, want := range []Skips{
		{LocalOnly: enum.ComboNotLocal},
		{Here: enum.ComboMissingAgent, Remote: enum.ComboMissingAgent, LocalOnly: enum.ComboMissingAgent},
		{},
		{Here: enum.ComboMissingModel, Remote: enum.ComboMissingModel, LocalOnly: enum.ComboMissingModel},
		{Here: enum.ComboMissingProvider, Remote: enum.ComboMissingProvider, LocalOnly: enum.ComboMissingProvider},
	} {
		if v.Members[i].Skips != want {
			t.Errorf("member %d skips = %+v, want %+v", i+1, v.Members[i].Skips, want)
		}
	}
	if v.Refused != (Places{}) {
		t.Errorf("refused = %+v, want nowhere", v.Refused)
	}

	v, err = app.Update(t.Context(), v.ID, Input{Name: v.Name, Members: []MemberInput{cloudM}, UpdatedAt: v.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	if v.Refused.LocalOnly == "" || v.Refused.Here != "" || v.Refused.Remote != "" {
		t.Errorf("a cloud model alone is refused %+v, want local-only projects only", v.Refused)
	}
}

func TestComboRefusesWhatCannotRun(t *testing.T) {
	app := newApp(t)
	many := make([]MemberInput, aggregate.ComboMembersMax+1)
	for i := range many {
		many[i] = MemberInput{ProviderID: "cloud", ModelID: strings.Repeat("m", i+1)}
	}
	for name, in := range map[string]Input{
		"no name":                  {Members: []MemberInput{cloudM}},
		"long name":                {Name: strings.Repeat("n", aggregate.ComboNameMax+1), Members: []MemberInput{cloudM}},
		"no members":               {Name: "x"},
		"too many":                 {Name: "x", Members: many},
		"the same model twice":     {Name: "x", Members: []MemberInput{cloudM, {ProviderID: "cloud", ModelID: "m", Effort: "low"}}},
		"a combo inside":           {Name: "x", Members: []MemberInput{{ProviderID: valueobject.ComboProviderID, ModelID: "combo_1"}}},
		"agent and provider":       {Name: "x", Members: []MemberInput{{AgentID: "claude", ProviderID: "cloud", ModelID: "m"}}},
		"unknown effort":           {Name: "x", Members: []MemberInput{{ProviderID: "cloud", ModelID: "m", Effort: "enormous"}}},
		"options on a model":       {Name: "x", Members: []MemberInput{{ProviderID: "cloud", ModelID: "m", Options: []valueobject.ConfigSelection{{ID: "a", Value: "b"}}}}},
		"effort on an agent":       {Name: "x", Members: []MemberInput{{AgentID: "claude", Effort: "high"}}},
		"a mode that is not there": {Name: "x", Mode: "cheapest", Members: []MemberInput{cloudM}},
	} {
		if _, err := app.Create(t.Context(), in); apperror.As(err).StatusCode() != 400 {
			t.Errorf("%s: err = %v, want 400", name, err)
		}
	}
	if list, err := app.List(t.Context()); err != nil || len(list) != 0 {
		t.Fatalf("a refused combo was stored: %+v, %v", list, err)
	}
}

func TestComboStaleEditAndUsedDelete(t *testing.T) {
	app := newApp(t)
	v, err := app.Create(t.Context(), Input{Name: "One", Members: []MemberInput{cloudM}})
	if err != nil {
		t.Fatal(err)
	}
	edit := Input{Name: "Two", Mode: "random", Members: []MemberInput{cloudM}, UpdatedAt: v.UpdatedAt}
	if _, err := app.Update(t.Context(), v.ID, edit); err != nil {
		t.Fatal(err)
	}
	edit.Name = "Three"
	if _, err := app.Update(t.Context(), v.ID, edit); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("an edit of an old version = %v, want 409", err)
	}

	used := []string{"New threads", "Utility"}
	app.usedBy = func(context.Context, string) ([]string, error) { return used, nil }
	err = app.Delete(t.Context(), v.ID)
	if ae := apperror.As(err); ae.StatusCode() != 409 || ae.Code() != "combo_in_use" || !strings.Contains(ae.Error(), "New threads, Utility") {
		t.Fatalf("deleting a used combo = %v", err)
	}
	used = nil
	if err := app.Delete(t.Context(), v.ID); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(t.Context(), v.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleting twice = %v, want 404", err)
	}
	if _, err := app.catalog.Get(t.Context(), v.ID); apperror.As(err).Code() != CodeUnavailable {
		t.Fatalf("a turn on a deleted combo = %v, want %s", err, CodeUnavailable)
	}
}

// The random mode starts anywhere and keeps the rest of the list behind it.
func TestRandomStartsAnywhere(t *testing.T) {
	app := newApp(t)
	v, err := app.Create(t.Context(), Input{Name: "x", Mode: "random", Members: []MemberInput{cloudM, {ProviderID: "here", ModelID: "m"}}})
	if err != nil {
		t.Fatal(err)
	}
	for start, want := range [][]string{{"cloud", "here"}, {"here", "cloud"}} {
		app.catalog.pick = func(int) int { return start }
		w, err := app.catalog.Start(t.Context(), v.ID, dservice.ComboPlace{Agents: true}, Need{})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range want {
			if m, ok := w.Next(); !ok || m.Binding().ProviderID() != id {
				t.Fatalf("start %d: next = %+v, want %s", start, m, id)
			}
		}
		if _, ok := w.Next(); ok {
			t.Fatal("a third member answered")
		}
	}
}

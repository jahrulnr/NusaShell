package appcontrol

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/application/threadsearch"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestSearchUserHitsCarryFrom(t *testing.T) {
	app, rooms, _ := setup(t)
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "needle from thread", Relay: &relay, Origin: enum.TurnOriginConversation})
	if err != nil {
		t.Fatal(err)
	}
	rooms.msgs["c_other"] = append(rooms.msgs["c_other"], line)
	search := &fakeThreadSearch{model: "prov/m1", hits: []threadsearch.Scored{{ConversationID: "c_other", Seq: len(rooms.msgs["c_other"]) - 1, Score: 0.8}}}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "needle", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].From != line.From() || hits[0].Match != "word" {
		t.Fatalf("word hit = %+v", hits)
	}

	out, err = app.Search(context.Background(), "c_self", SearchInput{Query: "unrelated phrase", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	hits = out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].Match != "meaning" || hits[0].From != line.From() {
		t.Fatalf("meaning hit = %+v", hits)
	}

	out, err = app.Search(context.Background(), "c_self", SearchInput{Query: "build", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	hits = out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].From != "owner" {
		t.Fatalf("limited hit = %+v, want the owner line's from and no later overwrite", hits)
	}
}

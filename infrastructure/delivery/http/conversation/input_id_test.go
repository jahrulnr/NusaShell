package conversation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A user message carries the submitting request id on the wire, at the
// message's top level, so a client can match a reloaded line against the live
// steering bubble by name alone. The id is a join key, not a claim: every
// durable acceptance carries one, so the server also says whether the line
// arrived as mid-turn steering.
func TestInputIDInHistoryProjection(t *testing.T) {
	steer, err := entity.NewUserMessage(valueobject.UserInput{Text: "steer me", InputID: "req-9"})
	if err != nil {
		t.Fatal(err)
	}
	steer.SetSteer(true)
	// An ordinary send carries the durable acceptance id too — and is no steer.
	sent, err := entity.NewUserMessage(valueobject.UserInput{Text: "hi", InputID: "in_abc"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := entity.NewUserMessage(valueobject.UserInput{Text: "no id"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "hello")
	if err != nil {
		t.Fatal(err)
	}
	// Even a hand-built assistant message cannot leak either field onto the wire.
	reply.SetInputID("req-9")
	reply.SetSteer(true)

	project := func(m entity.Message) map[string]any {
		t.Helper()
		raw, err := json.Marshal(toMessage(m, nil))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}

	if doc := project(steer); doc["inputId"] != "req-9" || doc["steer"] != true {
		t.Fatalf("steer message projection = %v, want inputId and steer", doc)
	}
	if doc := project(sent); doc["inputId"] != "in_abc" || doc["steer"] != nil {
		t.Fatalf("ordinary send projection = %v, want inputId and no steer", doc)
	}
	for name, m := range map[string]entity.Message{"plain": plain, "assistant": reply} {
		raw, err := json.Marshal(toMessage(m, nil))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "inputId") || strings.Contains(string(raw), `"steer"`) {
			t.Fatalf("%s message carries inputId/steer: %s", name, raw)
		}
	}
}

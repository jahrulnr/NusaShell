package appcontrol

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestConversationListCarriesBindingHealthAndPreview(t *testing.T) {
	app, rooms, _ := setup(t)
	preview := &valueobject.BindingFallbackPreview{Role: "threads", ProviderID: "gw-fallback", ModelID: "m-fallback"}
	rooms.mu.Lock()
	rooms.infos = []drepo.ConversationInfo{{ID: "c_broken", Title: "Broken", ProviderID: "gw-old", ModelID: "m-old", BindingStatus: enum.BindingMissingProvider, BindingFallback: preview}}
	rooms.mu.Unlock()

	out, err := app.List(context.Background(), "c_self", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	rows := out["threads"].([]Thread)
	if len(rows) != 1 || rows[0].BindingStatus != "missing_provider" || rows[0].BindingFallback != preview {
		t.Fatalf("threads = %+v", rows)
	}
}

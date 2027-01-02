package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// A turn copies conversation.prompt_cache_ttl onto the model it is about to
// call: the adapter decides whether to send the option, but the configured
// token has to reach it, and only the resolve step knows both the setting and
// the catalog model.
func TestResolveAppliesTheConfiguredPromptCacheTTL(t *testing.T) {
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	m.SetPromptCacheDeclared([]string{"5m", "1h"})
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.ConversationConfig{PromptCacheTTL: "1h", MaxTurnStep: 4}
	cfg.Normalize()
	driver := EnvironmentBundle{Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: &captureSvc{}}}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Providers:   providers,
		Environments: map[enum.Environment]EnvironmentDriver{
			enum.EnvironmentLocal: driver,
		},
		Config: cfg,
	}
	route, err := harnessExec{}.resolve(t.Context(), d, "room", conv, driver, "gw1", "m1", &SendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := route.model.PromptCacheTTL(); got != "1h" {
		t.Fatalf("model carries prompt-cache ttl %q, want the configured 1h", got)
	}
	if got := route.model.PromptCacheDeclared(); len(got) != 2 {
		t.Fatalf("the catalog declaration did not survive resolve: %v", got)
	}
}

package job

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

type effortSeen struct{ got enum.Effort }

func (s *effortSeen) Send(_ context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _, _ string, m entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	s.got = m.Effort()
	msg, _ := entity.NewMessage(enum.RoleAssistant, "ok")
	return entity.TextReply{Message: &msg}, nil
}

// A single answer from a local model skips the thinking, unless the owner
// chose a level; other providers are asked as before.
func TestOneShotsOnALocalModelSkipTheThinking(t *testing.T) {
	for name, tc := range map[string]struct {
		provider  string
		set, want enum.Effort
	}{
		"local":              {dservice.LlamaProviderID, "", enum.EffortNone},
		"local, owner chose": {dservice.LlamaProviderID, enum.EffortHigh, enum.EffortHigh},
		"elsewhere":          {"gw1", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			prov, err := aggregate.NewProvider(tc.provider, "stub", "http://127.0.0.1:1/v1", enum.StyleCompletion)
			if err != nil {
				t.Fatal(err)
			}
			m, err := entity.NewModel("m1")
			if err != nil {
				t.Fatal(err)
			}
			m.SetEffort(tc.set)
			prov.SetModels([]entity.Model{m})
			providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
			if err := providers.Save(t.Context(), &prov); err != nil {
				t.Fatal(err)
			}
			seen := &effortSeen{}
			d := Deps{
				Credentials: testCredentials{}, Heads: NewRoomHeads(), Convs: repoconversation.NewConversationRepository(t.TempDir()), Providers: providers,
				Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: EnvironmentBundle{Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: seen}}},
			}
			if _, err := d.GenerateText(t.Context(), "", tc.provider, "m1", "", "be brief", "hi"); err != nil {
				t.Fatal(err)
			}
			if seen.got != tc.want {
				t.Fatalf("effort = %q, want %q", seen.got, tc.want)
			}
		})
	}
}

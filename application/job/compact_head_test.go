package job

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// compactHeadDeps wires the minimum surface Compact.Execute needs — a
// saved room, a provider catalog entry, and one environment whose
// completion adapter is svc — the same shape hydrationDeps builds, with
// the conversation root exposed so a test can read meta.json.
func compactHeadDeps(t *testing.T, svc dservice.TextModelService, convRoot string) Deps {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	return Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(convRoot),
		Providers:   providers,
		Environments: map[enum.Environment]EnvironmentDriver{
			enum.EnvironmentLocal: EnvironmentBundle{
				Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
			},
		},
		Config: config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 2},
	}
}

// seedCompactRoom saves a room bound to gw1/m1 with enough live tail to
// fold, optionally carrying a committed head — the state Execute loads
// fresh from the repository.
func seedCompactRoom(t *testing.T, d Deps, convID, head string) {
	t.Helper()
	conv := seedExchangedRoom(t, d.Convs, convID, "hi")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if head != "" {
		conv.CommitHead(head, nil)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func runCompactJob(t *testing.T, d Deps, convID string, idle bool) {
	t.Helper()
	j := &Compact{Deps: d, Ctx: t.Context(), Idle: idle}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatalf("fold: %v", err)
	}
}

// The fold request carries the room's committed head as its system
// prompt: the checkpoint is written with the room's standing context and
// the call shares the turn's cached prefix. The head is committed room
// state, so the fold reads it back instead of rebuilding a prompt it has
// no turn origin or contact brief to rebuild from.
func TestCompactJobSendsTheCommittedHead(t *testing.T) {
	svc := &captureSvc{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	seedCompactRoom(t, d, "room", "HEAD-TEXT")

	runCompactJob(t, d, "room", true)

	if svc.sawPrompt != "HEAD-TEXT" {
		t.Fatalf("fold system prompt = %q, want the committed head", svc.sawPrompt)
	}
}

// A room that never committed a head — a confined contact room renders
// its head per turn and never commits one — folds with no system prompt,
// exactly as before the fix.
func TestCompactJobWithoutACommittedHeadSendsNoPrompt(t *testing.T) {
	svc := &captureSvc{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	seedCompactRoom(t, d, "room", "")

	runCompactJob(t, d, "room", false)

	if svc.sawPrompt != "" {
		t.Fatalf("fold system prompt = %q, want empty", svc.sawPrompt)
	}
}

// The fold runs on the room's own picks, as its turns do: another effort,
// upstream, or cache lifetime would miss the prefix the last turn cached.
func TestCompactJobCarriesTheRoomsPicks(t *testing.T) {
	svc := &selectionSpy{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	d.Config.PromptCacheTTL = "1h"
	seedCompactRoom(t, d, "room", "HEAD-TEXT")
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetEffort(enum.EffortHigh)
	conv.SetUpstream("fireworks")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	runCompactJob(t, d, "room", true)

	if len(svc.efforts) != 1 || svc.efforts[0] != enum.EffortHigh || svc.upstreams[0] != "fireworks" || svc.cacheTTLs[0] != "1h" {
		t.Fatalf("fold ran with effort %v, upstream %v, cache ttl %v", svc.efforts, svc.upstreams, svc.cacheTTLs)
	}
}

// The fix sets the prompt in memory only: meta.json keeps no systemPrompt
// field, a reload hydrates none, and the fold's own Compact() already
// retired the committed head the prompt was borrowed from.
func TestCompactJobDoesNotPersistThePrompt(t *testing.T) {
	svc := &captureSvc{}
	convRoot := filepath.Join(t.TempDir(), "conversations")
	d := compactHeadDeps(t, svc, convRoot)
	seedCompactRoom(t, d, "room", "HEAD-TEXT")

	runCompactJob(t, d, "room", true)

	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if stored.SystemPrompt() != "" {
		t.Fatalf("reloaded system prompt = %q — the fold's prompt must not persist", stored.SystemPrompt())
	}
	if stored.HeadCommitted() {
		t.Fatal("the fold kept the committed head — Compact() retires it")
	}
	raw, err := os.ReadFile(filepath.Join(convRoot, "room", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"systemPrompt", "system_prompt", "prompt"} {
		if _, ok := meta[key]; ok {
			t.Fatalf("meta.json carries %q — the system prompt must never persist", key)
		}
	}
}

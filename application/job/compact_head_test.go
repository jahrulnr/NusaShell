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
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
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
// fold, optionally with a committed head this server keeps for it.
func seedCompactRoom(t *testing.T, d Deps, convID, head string) {
	t.Helper()
	conv := seedExchangedRoom(t, d.Convs, convID, "hi")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if head != "" {
		conv.CommitHead(head, nil)
		d.Heads.keep(conv)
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
// the call shares the turn's cached prefix.
func TestCompactJobSendsTheCommittedHead(t *testing.T) {
	svc := &captureSvc{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	seedCompactRoom(t, d, "room", "HEAD-TEXT")

	runCompactJob(t, d, "room", true)

	if svc.sawPrompt != "HEAD-TEXT" {
		t.Fatalf("fold system prompt = %q, want the committed head", svc.sawPrompt)
	}
}

// A fold right after a start finds no kept head. It sends the one the room's
// next turn would send.
func TestCompactJobAfterAStartBuildsTheHead(t *testing.T) {
	svc := &captureSvc{}
	d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
	seedCompactRoom(t, d, "room", "")
	conv := loadRoom(t, d, "room")
	driver, err := d.environment(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	want, err := d.HeadPrompt(dservice.WithModelID(t.Context(), "m1"), conv, driver)
	if err != nil {
		t.Fatal(err)
	}

	runCompactJob(t, d, "room", false)

	if svc.sawPrompt == "" || svc.sawPrompt != want {
		t.Fatalf("fold sent a system prompt of %d bytes, want the room's head of %d", len(svc.sawPrompt), len(want))
	}
}

// A room that someone other than the owner writes in may have had confined
// turns only. Its fold never builds the owner's head: a contact's turn can read
// the summary. Messages the owner sent over a channel do not count.
func TestCompactJobKeepsTheOwnersHeadFromAContactsRoom(t *testing.T) {
	for _, tc := range []struct {
		name       string
		owner      bool
		wantPrompt bool
	}{{"a contact wrote", false, false}, {"the owner wrote", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &captureSvc{}
			d := compactHeadDeps(t, svc, filepath.Join(t.TempDir(), "conversations"))
			seedCompactRoom(t, d, "room", "")
			line, err := entity.NewUserMessage(valueobject.UserInput{Text: "from a chat", Chat: &valueobject.ChatSource{Channel: "whatsapp", Owner: tc.owner}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
				t.Fatal(err)
			}

			runCompactJob(t, d, "room", false)

			if got := svc.sawPrompt != ""; got != tc.wantPrompt {
				t.Fatalf("fold sent a system prompt = %v, want %v", got, tc.wantPrompt)
			}
		})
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

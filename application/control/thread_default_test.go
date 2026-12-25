package appcontrol

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// useDefault wires the owner's thread default for one test.
func useDefault(app *App, d ThreadDefault) {
	app.UseThreadDefault(func() (ThreadDefault, error) { return d, nil })
}

// spawnThreadDefault runs one spawn and answers the admitted room's info
// and the turn it started.
func spawnThreadDefault(t *testing.T, app *App, rooms *fakeRooms, turns *fakeTurns, self string, in SpawnInput) (drepo.ConversationInfo, run) {
	t.Helper()
	out, err := app.Spawn(context.Background(), self, in)
	if err != nil {
		t.Fatal(err)
	}
	if out["started"] != true {
		t.Fatalf("spawn = %+v, want started", out)
	}
	info, err := rooms.Info(context.Background(), out["threadId"].(string))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-turns.runs:
		if r.conv != info.ID {
			t.Fatalf("run conv = %q, want the spawned room %q", r.conv, info.ID)
		}
		return info, r
	case <-time.After(2 * time.Second):
	}
	t.Fatal("the spawn's first turn never ran")
	return drepo.ConversationInfo{}, run{}
}

// A spawn that names no runtime resolves from the owner's thread default:
// a fusion there becomes the room's own, whatever runtime the caller runs.
func TestSpawnThreadDefaultFusion(t *testing.T) {
	app, rooms, turns := setup(t)
	useDefault(app, ThreadDefault{Fusion: "f_1"})
	// c_other runs on agent claude; the default fusion still wins.
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_other", SpawnInput{Prompt: "go"})
	if info.FusionID != "f_1" || info.AgentID != "" || info.ProviderID != "" {
		t.Fatalf("room = %+v, want fusion f_1 and no agent or provider", info)
	}
	if r.opts.Fusion != "f_1" || r.agent != "" || r.provider != "" || r.model != "" {
		t.Fatalf("run = %+v, want the fusion and no runtime", r)
	}
}

// A provider-and-model default starts the room on that pair, with the
// default's effort when the caller passed none.
func TestSpawnThreadDefaultProviderModel(t *testing.T) {
	app, rooms, turns := setup(t)
	useDefault(app, ThreadDefault{Provider: "p1", Model: "m1", Effort: enum.EffortHigh})
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go"})
	if info.ProviderID != "p1" || info.ModelID != "m1" || info.AgentID != "" {
		t.Fatalf("room = %+v, want provider p1 model m1 and no agent", info)
	}
	if info.Effort != "high" || r.opts.Effort != enum.EffortHigh {
		t.Fatalf("effort = room %q run %q, want high", info.Effort, r.opts.Effort)
	}
}

// An agent default starts the room on that agent.
func TestSpawnThreadDefaultAgent(t *testing.T) {
	app, rooms, turns := setup(t)
	useDefault(app, ThreadDefault{Agent: "claude"})
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go"})
	if info.AgentID != "claude" || info.ProviderID != "" {
		t.Fatalf("room = %+v, want agent claude", info)
	}
	if r.agent != "claude" {
		t.Fatalf("run = %+v, want agent claude", r)
	}
}

// A default that names nothing refuses before a room exists, and the
// refusal points at the setting that fixes it.
func TestSpawnThreadDefaultEmptyRefuses(t *testing.T) {
	app, _, turns := setup(t)
	useDefault(app, ThreadDefault{})
	_, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "go"})
	if apperror.As(err).StatusCode() != 409 || err.Error() != "assign a default thread model in Settings → Models before spawning a thread" {
		t.Fatalf("empty default = %v, want the 409 settings pointer", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
}

// An explicit agent is the caller's own word and beats the default.
func TestSpawnExplicitAgentBeatsThreadDefault(t *testing.T) {
	app, rooms, turns := setup(t)
	useDefault(app, ThreadDefault{Fusion: "f_1"})
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go", Agent: "x"})
	if info.AgentID != "x" || info.FusionID != "" {
		t.Fatalf("room = %+v, want agent x and no fusion", info)
	}
	if r.opts.Fusion != "" {
		t.Fatalf("run carried the default fusion: %+v", r)
	}
}

// A persona-brought binding wins over the default the same way.
func TestSpawnPersonaBindingBeatsThreadDefault(t *testing.T) {
	app, rooms, turns := setup(t)
	p, err := aggregate.NewPersona("t6_persona", "Bound", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, err := valueobject.NewHarnessBinding("pp", "mm")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetDefaults(b, "", "", nil); err != nil {
		t.Fatal(err)
	}
	app.personas = fakePersonas{p}
	useDefault(app, ThreadDefault{Fusion: "f_1"})
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go", Persona: "t6_persona"})
	if info.ProviderID != "pp" || info.ModelID != "mm" || info.FusionID != "" {
		t.Fatalf("room = %+v, want the persona's pp/mm and no fusion", info)
	}
	if r.opts.Fusion != "" || r.provider != "pp" || r.model != "mm" {
		t.Fatalf("run = %+v, want the persona's binding", r)
	}
}

// A worker never inherits its caller's runtime or the thread default: it
// resolves from the owner's Worker model — here prov/m1 from the fixture —
// distinct from both the caller's p0/m0 and the threads fusion.
func TestSpawnWorkerResolvesWorkerModel(t *testing.T) {
	app, rooms, turns := setup(t)
	rooms.mu.Lock()
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_self" {
			rooms.infos[i].ProviderID, rooms.infos[i].ModelID = "p0", "m0"
		}
	}
	rooms.mu.Unlock()
	useDefault(app, ThreadDefault{Fusion: "f_1"})
	info, r := spawnThreadDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go", Lifecycle: "worker"})
	if info.ProviderID != "prov" || info.ModelID != "m1" || info.FusionID != "" || info.WorkerOf != "c_self" {
		t.Fatalf("worker room = %+v, want the Worker model prov/m1 and no fusion", info)
	}
	if r.provider != "prov" || r.model != "m1" || r.opts.Fusion != "" {
		t.Fatalf("worker run = %+v, want prov/m1 and no fusion", r)
	}
}

// A build that never wired the route refuses a runtime-less spawn with a
// 503, not a guessed runtime.
func TestSpawnThreadDefaultUnavailable(t *testing.T) {
	app, _, turns := setup(t)
	app.threadDefault = nil
	_, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "go"})
	if apperror.As(err).StatusCode() != 503 || err.Error() != "thread default route is unavailable" {
		t.Fatalf("nil seam = %v, want the 503", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
}

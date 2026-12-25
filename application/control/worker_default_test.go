package appcontrol

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// useWorkerDefault wires the owner's Worker model for one test.
func useWorkerDefault(app *App, d WorkerDefault) {
	app.UseWorkerDefault(func() (WorkerDefault, error) { return d, nil })
}

// spawnWorkerDefault runs one worker spawn and answers the admitted room's
// info and the turn it started.
func spawnWorkerDefault(t *testing.T, app *App, rooms *fakeRooms, turns *fakeTurns, self string, in SpawnInput) (drepo.ConversationInfo, run) {
	t.Helper()
	in.Lifecycle = "worker"
	return spawnThreadDefault(t, app, rooms, turns, self, in)
}

// A worker spawn that names no runtime resolves from the owner's Worker
// model — never the caller's binding, which may run a different, dearer
// model the envelope was not spawned under.
func TestSpawnWorkerRunsOnWorkerDefault(t *testing.T) {
	app, rooms, turns := setup(t)
	rooms.mu.Lock()
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_self" {
			rooms.infos[i].ProviderID, rooms.infos[i].ModelID = "parentp", "parentm"
		}
	}
	rooms.mu.Unlock()
	useWorkerDefault(app, WorkerDefault{Provider: "wp", Model: "wm", Effort: enum.EffortHigh})
	info, r := spawnWorkerDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go"})
	if info.ProviderID != "wp" || info.ModelID != "wm" || info.AgentID != "" {
		t.Fatalf("worker room = %+v, want the Worker model wp/wm", info)
	}
	if info.Effort != "high" || r.opts.Effort != enum.EffortHigh {
		t.Fatalf("worker effort = room %q run %q, want high", info.Effort, r.opts.Effort)
	}
	if r.provider != "wp" || r.model != "wm" {
		t.Fatalf("worker run = %+v, want wp/wm — the caller's parentp/parentm must not be used", r)
	}
	if info.WorkerOf != "c_self" {
		t.Fatalf("workerOf = %q, want c_self", info.WorkerOf)
	}
}

// An explicit provider and model win over the Worker model, and the role's
// effort does not ride along — the spawn named its own runtime.
func TestSpawnWorkerExplicitRuntimeBeatsWorkerDefault(t *testing.T) {
	app, rooms, turns := setup(t)
	useWorkerDefault(app, WorkerDefault{Provider: "wp", Model: "wm", Effort: enum.EffortHigh})
	info, r := spawnWorkerDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go", Provider: "xp", Model: "xm"})
	if info.ProviderID != "xp" || info.ModelID != "xm" {
		t.Fatalf("worker room = %+v, want the explicit xp/xm", info)
	}
	if r.provider != "xp" || r.model != "xm" || r.opts.Effort != "" {
		t.Fatalf("worker run = %+v, want xp/xm and no role effort", r)
	}
}

// With the Worker model unassigned the spawn is refused before a room
// exists — and the refusal precedes admission, so the per-turn spawn count
// never moves.
func TestSpawnWorkerUnassignedDefaultRefuses(t *testing.T) {
	app, _, turns := setup(t)
	useWorkerDefault(app, WorkerDefault{})
	_, err := spawnWorker(t, app, SpawnInput{Prompt: "go"})
	if apperror.As(err).StatusCode() != 409 || err.Error() != "assign a Worker model in Settings → Models before spawning a worker" {
		t.Fatalf("unassigned worker default = %v, want the 409 settings pointer", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
	app.mu.Lock()
	counts := app.spawnCounts["c_self"]
	app.mu.Unlock()
	if len(counts) != 0 {
		t.Fatalf("a refused spawn was counted: %+v", counts)
	}
}

// Neither the thread default nor the caller's own runtime rescues a worker
// spawn: the Worker model is the only fallback a worker has.
func TestSpawnWorkerNeverFallsBack(t *testing.T) {
	app, rooms, turns := setup(t)
	useDefault(app, ThreadDefault{Provider: "threadp", Model: "threadm"})
	useWorkerDefault(app, WorkerDefault{})
	rooms.mu.Lock()
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_self" {
			rooms.infos[i].ProviderID, rooms.infos[i].ModelID = "callerp", "callerm"
		}
	}
	rooms.mu.Unlock()
	_, err := spawnWorker(t, app, SpawnInput{Prompt: "go"})
	if apperror.As(err).StatusCode() != 409 || err.Error() != "assign a Worker model in Settings → Models before spawning a worker" {
		t.Fatalf("worker with empty Worker model = %v, want the 409", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
}

// A persona-brought provider binding is the spawn's own runtime, so it
// beats the Worker model the same way it beats the thread default.
func TestSpawnWorkerPersonaBindingBeatsWorkerDefault(t *testing.T) {
	app, rooms, turns := setup(t)
	p, err := aggregate.NewPersona("t6_persona", "Bound", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, err := valueobject.NewHarnessBinding("pp", "mm")
	if err != nil {
		t.Fatal(err)
	}
	p.SetDefaults(b, "", "", nil)
	app.personas = fakePersonas{p}
	useWorkerDefault(app, WorkerDefault{Provider: "wp", Model: "wm", Effort: enum.EffortHigh})
	info, r := spawnWorkerDefault(t, app, rooms, turns, "c_self", SpawnInput{Prompt: "go", Persona: "t6_persona"})
	if info.ProviderID != "pp" || info.ModelID != "mm" {
		t.Fatalf("worker room = %+v, want the persona binding pp/mm", info)
	}
	if r.provider != "pp" || r.model != "mm" || r.opts.Effort != "" {
		t.Fatalf("worker run = %+v, want pp/mm and no role effort", r)
	}
}

// An explicit agent is still refused the same way — the Worker model does
// not rescue a runtime the read envelope cannot bound.
func TestSpawnWorkerAgentRuntimeStillRefused(t *testing.T) {
	app, _, _ := setup(t)
	useWorkerDefault(app, WorkerDefault{Provider: "wp", Model: "wm"})
	_, err := spawnWorker(t, app, SpawnInput{Prompt: "x", Agent: "claude"})
	if apperror.As(err).StatusCode() != 400 || err.Error() != "a worker runs on a provider runtime — the agent runtime has no read envelope" {
		t.Fatalf("agent worker err = %v, want the 400 read-envelope refusal", err)
	}
}

// Without the route wired at all the spawn answers that it is unavailable.
func TestSpawnWorkerDefaultUnavailable(t *testing.T) {
	app, _, turns := setup(t)
	app.workerDefault = nil
	_, err := spawnWorker(t, app, SpawnInput{Prompt: "go"})
	if apperror.As(err).StatusCode() != 503 || err.Error() != "worker default route is unavailable" {
		t.Fatalf("nil worker default = %v, want the 503", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused spawn started a turn: %+v", r)
	default:
	}
}

package appmemory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// localSetup is maintSetup with the rooms and projects a test names: the
// local-only project's rooms must stay out of every pass whose output
// reaches every thread (ADR-0021 point 5).
func TestMaintenanceLeavesLocalOnlyRoomsOut(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_local": maintThread(t)})
	f.app.rooms = maintRooms{rooms: rooms{"c_local": "p_local"}, msgs: map[string][]entity.Message{"c_local": maintThread(t)}}
	f.app.projects = testProjects{local: map[string]bool{"p_local": true}}
	f.rate(t, "c_local", "m_2", "dislike", noBullets)
	f.app.UseGenerator(f.model.generate)
	f.model.reply = ops(`{"op":"add","type":"feedback","scope":"global","name":"prose-answers","description":"d","body":"b","evidence":"` + noBullets + `"}`)

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if f.pending(t) != 0 {
		t.Fatal("the local-only room's ratings must be marked read, not left pending")
	}
	if f.model.calls != 0 {
		t.Fatalf("the pass called the model %d times for a local-only room", f.model.calls)
	}
	if pl, _ := f.app.Proposals(t.Context(), "pending", 0, 10); pl.Pending != 0 {
		t.Fatalf("a local-only room produced %d suggestions", pl.Pending)
	}
}

func TestShortStepLeavesLocalOnlyRoomsOut(t *testing.T) {
	rooms := &shortRooms{
		updated:  []string{"c_local", "c_web"}, // newest first
		projects: map[string]string{"c_local": "p_local"},
		msgs: map[string][]entity.Message{
			"c_local": {ownerLine(t, "m_l", "rahasia proyek", shortT0)},
			"c_web":   {ownerLine(t, "m_w", "cuaca hari ini", shortT0)},
		},
	}
	f := shortSetup(t, rooms)
	f.app.projects = testProjects{local: map[string]bool{"p_local": true}}
	f.model.reply = ops()

	if err := f.app.shortStep(t.Context(), f.now, time.Time{}, f.model.generate); err != nil {
		t.Fatal(err)
	}
	if f.model.calls != 1 {
		t.Fatalf("model calls = %d, want 1 — only the ordinary room's lines may be sent", f.model.calls)
	}
	if !strings.Contains(f.model.input, "cuaca hari ini") || strings.Contains(f.model.input, "rahasia proyek") {
		t.Fatalf("the pass prompt must hold only the ordinary room's lines:\n%s", f.model.input)
	}
}

func TestConsolidateSuggestionsStayInsideLocalOnlyProject(t *testing.T) {
	app, _, _ := setup(t, nil)
	app.rooms = rooms{"c_local": "p_local"}
	app.projects = testProjects{local: map[string]bool{"p_local": true}}
	app.UseGenerator((&fakeModel{reply: ops(
		`{"op":"add","type":"user","scope":"","name":"unnamed-scope","description":"d","body":"b","evidence":"I always deploy on Fridays"}`,
		`{"op":"add","type":"user","scope":"global","name":"global-one","description":"d","body":"b","evidence":"I always deploy on Fridays"}`,
		`{"op":"add","type":"user","scope":"thread","name":"thread-one","description":"d","body":"b","evidence":"I always deploy on Fridays"}`,
	)}).generate)

	n, err := app.Consolidate(context.Background(), "c_local", sealed(t))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("stored %d suggestions, want 2 — unnamed resolves to project, global is refused, thread stays", n)
	}
	pl, err := app.Proposals(context.Background(), "pending", 0, 10)
	if err != nil || pl.Pending != 2 {
		t.Fatalf("proposals %+v %v", pl, err)
	}
	for _, p := range pl.Items {
		if p.Scope == "global" {
			t.Fatalf("a local-only room produced a global suggestion: %+v", p)
		}
	}
	var sawProject, sawThread bool
	for _, p := range pl.Items {
		sawProject = sawProject || p.Scope == "project:p_local"
		sawThread = sawThread || p.Scope == "room:c_local"
	}
	if !sawProject || !sawThread {
		t.Fatalf("want one project:p_local and one thread-scoped suggestion, got %+v", pl.Items)
	}
}

package repomemory

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// scopedProposal is proposal with a chosen scope; target names the memory
// an update or stale points at.
func scopedProposal(t *testing.T, scope valueobject.MemoryScope, op enum.MemoryProposalOp, name string, target *aggregate.Memory) *aggregate.MemoryProposal {
	t.Helper()
	in := aggregate.MemoryProposalInput{
		ConversationID: "c_1", MessageID: "m_1", Op: op, Scope: scope, Machine: valueobject.SharedMemoryMachine(), Type: enum.MemoryTypeUser,
		Name: name, Description: "Owner said so", Body: "Said in a thread.", Evidence: "I said so",
	}
	if target != nil {
		in.TargetID, in.TargetUpdatedAt = target.ID(), target.UpdatedAt()
	}
	p, err := aggregate.NewMemoryProposal("", in, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A scope reset removes exactly its own memories and suggestions —
// pending and decided alike, archived rows included — in one transaction,
// and leaves every other scope's rows and the full-text index alone.
func TestResetCountsAndClearsScope(t *testing.T) {
	r := open(t)
	props := NewProposals(r.db)
	ctx := context.Background()
	now := time.UnixMilli(1_800_000_000_000)
	global := valueobject.GlobalMemoryScope()
	proj, _ := valueobject.ProjectMemoryScope("p_1")
	other, _ := valueobject.ProjectMemoryScope("p_2")
	room, _ := valueobject.RoomMemoryScope("c_1")

	g1 := memory(t, global, enum.MemoryTypeUser, "editor", "Owner uses Helix", "b", now)
	g2 := memory(t, global, enum.MemoryTypeProject, "stack", "Service runs on Postgres", "b", now.Add(time.Minute))
	p1 := memory(t, proj, enum.MemoryTypeProject, "deploy-target", "Deploys go to the box", "b", now.Add(2*time.Minute))
	p2 := memory(t, proj, enum.MemoryTypeReference, "runbook", "Ops runbook link", "b", now.Add(3*time.Minute))
	o1 := memory(t, other, enum.MemoryTypeProject, "beta-deploy", "Beta ships elsewhere", "b", now.Add(4*time.Minute))
	rm := memory(t, room, enum.MemoryTypeUser, "room-note", "Thread-only note", "b", now.Add(5*time.Minute))
	for _, m := range []*aggregate.Memory{g1, g2, p1, p2, o1, rm} {
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// Archived rows still count toward the clear — one inside the scope
	// being reset, one outside it.
	for m, reason := range map[*aggregate.Memory]string{g2: "wrong", p2: "superseded"} {
		if err := m.Archive(reason, now); err != nil {
			t.Fatal(err)
		}
		if err := r.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	// Two suggestions belong to the project scope — one waiting, one
	// already dismissed — and both go with it. The other scopes' rows
	// stay.
	propPending := scopedProposal(t, proj, enum.MemoryProposalAdd, "prop-pending", nil)
	propDecided := scopedProposal(t, proj, enum.MemoryProposalUpdate, "prop-decided", p1)
	if err := propDecided.Dismiss(now); err != nil {
		t.Fatal(err)
	}
	propGlobal := scopedProposal(t, global, enum.MemoryProposalAdd, "prop-global", nil)
	propOther := scopedProposal(t, other, enum.MemoryProposalAdd, "prop-other", nil)
	propRoom := scopedProposal(t, room, enum.MemoryProposalAdd, "prop-room", nil)
	for _, p := range []*aggregate.MemoryProposal{propPending, propDecided, propGlobal, propOther, propRoom} {
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	counts, err := r.ResetCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[valueobject.MemoryScope]struct{ memories, suggestions int64 }{
		global: {2, 1}, proj: {2, 2}, other: {1, 1}, room: {1, 1},
	}
	for scope, w := range want {
		c, ok := counts[scope]
		if !ok || c.Memories != w.memories || c.Suggestions != w.suggestions {
			t.Fatalf("counts[%s] = %+v (present %v), want %+v", scope, c, ok, w)
		}
	}
	if len(counts) != len(want) {
		t.Fatalf("unexpected scopes: %+v", counts)
	}

	got, err := r.Reset(ctx, &proj)
	if err != nil || got.Memories != 2 || got.Suggestions != 2 {
		t.Fatalf("project reset = %+v, %v", got, err)
	}
	// The project's own rows are gone, archived included; every other
	// scope's rows — memories and suggestions — are untouched.
	for _, m := range []*aggregate.Memory{p1, p2} {
		if _, err := r.Get(ctx, m.ID()); status(err) != 404 {
			t.Fatalf("project memory %s survived: %v", m.Name(), err)
		}
	}
	for _, p := range []*aggregate.MemoryProposal{propPending, propDecided} {
		if _, err := props.Get(ctx, p.ID()); status(err) != 404 {
			t.Fatalf("project suggestion %s survived: %v", p.Name(), err)
		}
	}
	for _, p := range []*aggregate.MemoryProposal{propGlobal, propOther, propRoom} {
		if _, err := props.Get(ctx, p.ID()); err != nil {
			t.Fatalf("other-scope suggestion %s lost: %v", p.Name(), err)
		}
	}
	for _, m := range []*aggregate.Memory{g1, g2, o1, rm} {
		if _, err := r.Get(ctx, m.ID()); err != nil {
			t.Fatalf("other-scope memory %s lost: %v", m.Name(), err)
		}
	}
	if n, err := r.Reset(ctx, &proj); err != nil || n.Memories != 0 || n.Suggestions != 0 {
		t.Fatalf("repeat reset = %+v, %v", n, err)
	}

	counts, err = r.ResetCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts[global]; c.Memories != 2 || c.Suggestions != 1 {
		t.Fatalf("global after project reset: %+v", c)
	}
	if c := counts[other]; c.Memories != 1 || c.Suggestions != 1 {
		t.Fatalf("other project after project reset: %+v", c)
	}
	if c := counts[room]; c.Memories != 1 || c.Suggestions != 1 {
		t.Fatalf("room after project reset: %+v", c)
	}
	if _, ok := counts[proj]; ok {
		t.Fatalf("project scope survived its reset: %+v", counts)
	}
	// The full-text index follows the delete.
	if hits, _, err := r.List(ctx, drepo.MemoryFilter{Query: "runbook"}); err != nil || len(hits) != 0 {
		t.Fatalf("fts kept a deleted memory: %v %v", hits, err)
	}
	if hits, _, err := r.List(ctx, drepo.MemoryFilter{Query: "runbook", Scopes: []valueobject.MemoryScope{global}}); err != nil || len(hits) != 0 {
		t.Fatalf("fts kept a deleted memory: %v %v", hits, err)
	}

	got, err = r.Reset(ctx, nil)
	if err != nil || got.Memories != 4 || got.Suggestions != 3 {
		t.Fatalf("reset all = %+v, %v", got, err)
	}
	if counts, err := r.ResetCounts(ctx); err != nil || len(counts) != 0 {
		t.Fatalf("counts after reset all: %+v %v", counts, err)
	}
	if n, err := r.DeleteScope(ctx, global); err != nil || n != 0 {
		t.Fatalf("global scope not empty: %d %v", n, err)
	}
}

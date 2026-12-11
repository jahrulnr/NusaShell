package repoboard

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

var repoNow = time.UnixMilli(1_800_000_000_000)

func open(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func ticket(t *testing.T, projectID, title, body string, reporter valueobject.BoardActor) *aggregate.Ticket {
	t.Helper()
	tk, err := aggregate.NewTicket("", projectID, title, body, "", "", reporter, repoNow)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func create(t *testing.T, r *Repository, tk *aggregate.Ticket) {
	t.Helper()
	if err := r.CreateTicket(context.Background(), tk, []entity.TicketActivity{tk.NoteCreated()}); err != nil {
		t.Fatal(err)
	}
}

func ids(list []aggregate.Ticket) []string {
	out := make([]string, len(list))
	for i := range list {
		out[i] = list[i].ID()
	}
	return out
}

func TestNumbersArePerProjectAndNeverReused(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	first := ticket(t, "p_1", "one", "", owner)
	create(t, r, first)
	second := ticket(t, "p_1", "two", "", owner)
	create(t, r, second)
	other := ticket(t, "p_2", "other", "", owner)
	create(t, r, other)
	if first.Number() != 1 || second.Number() != 2 || other.Number() != 1 || second.Ref() != "#2" {
		t.Fatalf("numbers: first=%d second=%d other=%d", first.Number(), second.Number(), other.Number())
	}
	files, err := r.DeleteTicket(ctx, second.ID())
	if err != nil || len(files) != 0 {
		t.Fatalf("delete files=%v err=%v", files, err)
	}
	if _, err := r.TicketByNumber(ctx, "p_1", 2); !errors.Is(err, aggregate.ErrTicketNotFound) {
		t.Fatalf("deleted #2 lookup err=%v", err)
	}
	third := ticket(t, "p_1", "three", "", owner)
	create(t, r, third)
	if third.Number() != 3 {
		t.Fatalf("number reused after delete: got %d", third.Number())
	}
	got, err := r.GetTicket(ctx, third.ID())
	if err != nil || got.Number() != 3 || got.Title() != "three" || got.ProjectID() != "p_1" {
		t.Fatalf("hydrated ticket = %+v err=%v", got, err)
	}
}

func applyAndSave(t *testing.T, r *Repository, tk *aggregate.Ticket, patch aggregate.TicketPatch, by valueobject.BoardActor) {
	t.Helper()
	acts, err := tk.Apply(patch, by, repoNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveTicket(context.Background(), tk, acts); err != nil {
		t.Fatal(err)
	}
}

func TestSearchMatchesCommentsNumbersAndANDsWords(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	both := ticket(t, "p_1", "alpha task", "spectacular details", owner)
	create(t, r, both)
	oneWord := ticket(t, "p_1", "alpha only", "", owner)
	create(t, r, oneWord)
	commentOnly := ticket(t, "p_1", "plain", "", owner)
	create(t, r, commentOnly)
	comment, err := entity.NewTicketComment("", commentOnly.ID(), owner, "needle evidence", nil, repoNow.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	act := commentOnly.NoteComment(owner, repoNow.Add(time.Second))
	if err := r.AddComment(ctx, commentOnly, comment, act); err != nil {
		t.Fatal(err)
	}

	hits, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "alpha spectacular"})
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != both.ID() {
		t.Fatalf("AND search total=%d hits=%v err=%v", total, ids(hits), err)
	}
	hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "needle"})
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != commentOnly.ID() {
		t.Fatalf("comment search total=%d hits=%v err=%v", total, ids(hits), err)
	}
	hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "#2"})
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != oneWord.ID() {
		t.Fatalf("number search total=%d hits=%v err=%v", total, ids(hits), err)
	}
	hits, _, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: `alpha ") * ( spectacular`})
	if err != nil || len(hits) != 1 || hits[0].ID() != both.ID() {
		t.Fatalf("fts syntax must be inert: hits=%v err=%v", ids(hits), err)
	}
}

func TestListFiltersSortsAndCounts(t *testing.T) {
	r, ctx := open(t), context.Background()
	thread := valueobject.ThreadActor("c_a", "fox", "")
	owner := valueobject.OwnerActor()
	review := ticket(t, "p_1", "review ticket", "", thread)
	create(t, r, review)
	reviewStatus := enum.TicketStatusReview
	urgent := enum.TicketPriorityUrgent
	opsLabels := []string{"Ops Bug"}
	assignee := valueobject.OwnerActor()
	applyAndSave(t, r, review, aggregate.TicketPatch{Status: &reviewStatus, Priority: &urgent, Labels: &opsLabels, Assignee: &assignee}, owner)

	todo := ticket(t, "p_1", "todo ticket", "", owner)
	create(t, r, todo)
	todoStatus := enum.TicketStatusTodo
	low := enum.TicketPriorityLow
	uiLabels := []string{"ui"}
	threadAssignee := thread
	applyAndSave(t, r, todo, aggregate.TicketPatch{Status: &todoStatus, Priority: &low, Labels: &uiLabels, Assignee: &threadAssignee}, owner)

	archived := ticket(t, "p_1", "archived ticket", "", owner)
	create(t, r, archived)
	act, changed := archived.Archive(owner, repoNow.Add(2*time.Minute))
	if !changed {
		t.Fatal("archive did not change ticket")
	}
	if err := r.SaveTicket(ctx, archived, []entity.TicketActivity{act}); err != nil {
		t.Fatal(err)
	}

	check := func(name string, f drepo.TicketFilter, want *aggregate.Ticket) {
		t.Helper()
		f.ProjectID = "p_1"
		hits, total, err := r.ListTickets(ctx, f)
		if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != want.ID() {
			t.Fatalf("%s total=%d hits=%v err=%v", name, total, ids(hits), err)
		}
	}
	check("status", drepo.TicketFilter{Status: []enum.TicketStatus{enum.TicketStatusReview}}, review)
	check("assignee owner", drepo.TicketFilter{Assignee: "owner"}, review)
	check("assignee thread", drepo.TicketFilter{Assignee: "c_a"}, todo)
	check("label", drepo.TicketFilter{Label: "ops-bug"}, review)
	check("archived", drepo.TicketFilter{Archived: true}, archived)
	check("unread", drepo.TicketFilter{Unread: true}, review)

	hits, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Assignee: "none"})
	if err != nil || total != 0 || len(hits) != 0 {
		t.Fatalf("unassigned filter total=%d hits=%v err=%v", total, ids(hits), err)
	}
	hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Sort: "priority", Limit: 1})
	if err != nil || total != 2 || len(hits) != 1 || hits[0].ID() != review.ID() {
		t.Fatalf("priority sort/limit total=%d hits=%v err=%v", total, ids(hits), err)
	}
	counts, err := r.Counts(ctx, "p_1")
	if err != nil {
		t.Fatal(err)
	}
	if counts.Live != 2 || counts.Archived != 1 || counts.Unread != 1 || counts.ByStatus[enum.TicketStatusReview] != 1 || counts.ByStatus[enum.TicketStatusTodo] != 1 {
		t.Fatalf("counts = %+v", counts)
	}
}

// Counts groups live tickets by whatever status they carry, canceled
// included.
func TestCountsReportsCanceledStatus(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "dropped", "", owner)
	create(t, r, tk)
	canceled := enum.TicketStatusCanceled
	applyAndSave(t, r, tk, aggregate.TicketPatch{Status: &canceled}, owner)
	counts, err := r.Counts(ctx, "p_1")
	if err != nil {
		t.Fatal(err)
	}
	if counts.Live != 1 || counts.ByStatus[enum.TicketStatusCanceled] != 1 {
		t.Fatalf("counts = %+v", counts)
	}
}

func TestCommentsActivityAndDeleteTicket(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "evidence", "", owner)
	create(t, r, tk)
	files := []entity.TicketFile{{ID: "u_1", Name: "one.txt", MediaType: "text/plain", SHA256: "aa", Size: 3}}
	first, err := entity.NewTicketComment("", tk.ID(), owner, "", files, repoNow.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	act := tk.NoteComment(owner, repoNow.Add(time.Second))
	if err := r.AddComment(ctx, tk, first, act); err != nil {
		t.Fatal(err)
	}
	files2 := []entity.TicketFile{{ID: "u_2", Name: "two.txt", MediaType: "text/plain", SHA256: "bb", Size: 4}}
	second, err := entity.NewTicketComment("", tk.ID(), owner, "second", files2, repoNow.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	act = tk.NoteComment(owner, repoNow.Add(2*time.Second))
	if err := r.AddComment(ctx, tk, second, act); err != nil {
		t.Fatal(err)
	}
	comments, err := r.Comments(ctx, tk.ID())
	if err != nil || len(comments) != 2 || comments[0].ID() != first.ID() || comments[1].ID() != second.ID() || comments[0].Files()[0].ID != "u_1" {
		t.Fatalf("comments = %+v err=%v", comments, err)
	}
	acts, err := r.Activity(ctx, tk.ID(), 10)
	if err != nil || len(acts) != 3 || acts[0].Kind != enum.TicketActivityCommented || acts[2].Kind != enum.TicketActivityCreated {
		t.Fatalf("activity newest first = %+v err=%v", acts, err)
	}
	if err := r.Watch(ctx, tk.ID(), "c_a", repoNow); err != nil {
		t.Fatal(err)
	}
	if err := r.Watch(ctx, tk.ID(), "c_a", repoNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	watchers, err := r.Watchers(ctx, tk.ID())
	if err != nil || !reflect.DeepEqual(watchers, []string{"c_a"}) {
		t.Fatalf("watch idempotent watchers=%v err=%v", watchers, err)
	}
	watching, err := r.Watching(ctx, "c_a")
	if err != nil || !reflect.DeepEqual(watching, []string{tk.ID()}) {
		t.Fatalf("watching=%v err=%v", watching, err)
	}
	fileIDs, err := r.DeleteTicket(ctx, tk.ID())
	if err != nil || !reflect.DeepEqual(fileIDs, []string{"u_1", "u_2"}) {
		t.Fatalf("delete fileIDs=%v err=%v", fileIDs, err)
	}
	if watchers, _ := r.Watchers(ctx, tk.ID()); len(watchers) != 0 {
		t.Fatalf("watch rows survived delete: %v", watchers)
	}
	if comments, _ := r.Comments(ctx, tk.ID()); len(comments) != 0 {
		t.Fatalf("comment rows survived delete: %v", comments)
	}
	if _, err := r.GetTicket(ctx, tk.ID()); !errors.Is(err, aggregate.ErrTicketNotFound) {
		t.Fatalf("deleted ticket lookup err=%v", err)
	}
}

func TestWatchUnwatchForgetAndDeleteProject(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "project ticket", "", owner)
	create(t, r, tk)
	files := []entity.TicketFile{{ID: "u_project", Name: "p.txt", MediaType: "text/plain", Size: 1}}
	comment, err := entity.NewTicketComment("", tk.ID(), owner, "", files, repoNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddComment(ctx, tk, comment, tk.NoteComment(owner, repoNow)); err != nil {
		t.Fatal(err)
	}
	for _, conv := range []string{"c_a", "c_b"} {
		if err := r.Watch(ctx, tk.ID(), conv, repoNow); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Unwatch(ctx, tk.ID(), "c_a"); err != nil {
		t.Fatal(err)
	}
	if err := r.Unwatch(ctx, tk.ID(), "c_a"); err != nil {
		t.Fatal(err)
	}
	if watchers, _ := r.Watchers(ctx, tk.ID()); !reflect.DeepEqual(watchers, []string{"c_b"}) {
		t.Fatalf("after unwatch watchers=%v", watchers)
	}
	if _, err := r.ForgetConversation(ctx, "c_b", nil); err != nil {
		t.Fatal(err)
	}
	if watchers, _ := r.Watchers(ctx, tk.ID()); len(watchers) != 0 {
		t.Fatalf("forget conversation watchers=%v", watchers)
	}
	deletedAt := repoNow.Add(time.Minute)
	if err := r.MarkProjectDeleted(ctx, "p_1", deletedAt); err != nil {
		t.Fatal(err)
	}
	if at, deleted, err := r.ProjectDeletedAt(ctx, "p_1"); err != nil || !deleted || !at.Equal(deletedAt) {
		t.Fatalf("deleted marker at=%v deleted=%v err=%v", at, deleted, err)
	}
	if err := r.RestoreProject(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if _, deleted, err := r.ProjectDeletedAt(ctx, "p_1"); err != nil || deleted {
		t.Fatalf("restore left marker deleted=%v err=%v", deleted, err)
	}
	if _, err := r.GetTicket(ctx, tk.ID()); err != nil {
		t.Fatalf("restored project lost ticket: %v", err)
	}
	if err := r.MarkProjectDeleted(ctx, "p_1", deletedAt); err != nil {
		t.Fatal(err)
	}
	fileIDs, err := r.PurgeDeletedProjects(ctx, deletedAt.Add(time.Minute))
	if err != nil || !reflect.DeepEqual(fileIDs, []string{"u_project"}) {
		t.Fatalf("purge project fileIDs=%v err=%v", fileIDs, err)
	}
	if _, err := r.GetTicket(ctx, tk.ID()); !errors.Is(err, aggregate.ErrTicketNotFound) {
		t.Fatalf("project ticket survived purge: %v", err)
	}
	fresh := ticket(t, "p_1", "fresh", "", owner)
	create(t, r, fresh)
	if fresh.Number() != 1 {
		t.Fatalf("project counter was not purged; first fresh number = %d", fresh.Number())
	}
}

// ForgetConversation clears a deleted thread's assignee claim on every
// ticket whose status is passed, atomically with its watch deletion. Done
// tickets and other actors' assignments are never touched, and no other
// ticket field moves.
func TestForgetConversationClearsNonDoneAssignments(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	fox := valueobject.ThreadActor("c_a", "fox", "Fox room")
	bear := valueobject.ThreadActor("c_b", "bear", "Bear room")
	status := func(s enum.TicketStatus) *enum.TicketStatus { return &s }
	assignee := func(a valueobject.BoardActor) *valueobject.BoardActor { return &a }

	wip := ticket(t, "p_1", "fox wip", "", owner)
	create(t, r, wip)
	applyAndSave(t, r, wip, aggregate.TicketPatch{Status: status(enum.TicketStatusInProgress), Assignee: assignee(fox)}, owner)

	finished := ticket(t, "p_1", "fox done", "", owner)
	create(t, r, finished)
	applyAndSave(t, r, finished, aggregate.TicketPatch{Status: status(enum.TicketStatusDone), Assignee: assignee(fox)}, owner)
	doneBefore, err := r.GetTicket(ctx, finished.ID())
	if err != nil {
		t.Fatal(err)
	}

	archived := ticket(t, "p_1", "fox archived", "", owner)
	create(t, r, archived)
	applyAndSave(t, r, archived, aggregate.TicketPatch{Status: status(enum.TicketStatusTodo), Assignee: assignee(fox)}, owner)
	act, changed := archived.Archive(owner, repoNow.Add(3*time.Minute))
	if !changed {
		t.Fatal("archive did not change ticket")
	}
	if err := r.SaveTicket(ctx, archived, []entity.TicketActivity{act}); err != nil {
		t.Fatal(err)
	}

	other := ticket(t, "p_1", "bear work", "", owner)
	create(t, r, other)
	applyAndSave(t, r, other, aggregate.TicketPatch{Assignee: assignee(bear)}, owner)

	owned := ticket(t, "p_1", "owner work", "", owner)
	create(t, r, owned)
	applyAndSave(t, r, owned, aggregate.TicketPatch{Assignee: assignee(owner)}, owner)

	if err := r.Watch(ctx, other.ID(), "c_a", repoNow); err != nil {
		t.Fatal(err)
	}

	unassign := []enum.TicketStatus{enum.TicketStatusBacklog, enum.TicketStatusTodo, enum.TicketStatusInProgress, enum.TicketStatusReview}
	cleared, err := r.ForgetConversation(ctx, "c_a", unassign)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, loc := range cleared {
		got[loc.TicketID] = loc.ProjectID
	}
	if len(got) != 2 || got[wip.ID()] != "p_1" || got[archived.ID()] != "p_1" {
		t.Fatalf("cleared locations = %+v, want wip and archived in p_1", cleared)
	}

	for _, id := range []string{wip.ID(), archived.ID()} {
		tk, err := r.GetTicket(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !tk.Assignee().IsZero() {
			t.Fatalf("ticket %s still assigned to %+v", id, tk.Assignee())
		}
	}
	if tk, _ := r.GetTicket(ctx, wip.ID()); tk.Status() != enum.TicketStatusInProgress {
		t.Fatalf("wip status rewritten to %s", tk.Status())
	}
	if tk, _ := r.GetTicket(ctx, archived.ID()); tk.Status() != enum.TicketStatusTodo || !tk.Archived() {
		t.Fatalf("archived ticket status=%s archived=%v", tk.Status(), tk.Archived())
	}

	doneAfter, err := r.GetTicket(ctx, finished.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*doneBefore, *doneAfter) {
		t.Fatalf("done ticket changed: before=%+v after=%+v", doneBefore, doneAfter)
	}
	if tk, _ := r.GetTicket(ctx, other.ID()); tk.Assignee() != bear {
		t.Fatalf("other thread's assignment touched: %+v", tk.Assignee())
	}
	if tk, _ := r.GetTicket(ctx, owned.ID()); tk.Assignee() != owner {
		t.Fatalf("owner assignment touched: %+v", tk.Assignee())
	}
	if watchers, _ := r.Watchers(ctx, other.ID()); len(watchers) != 0 {
		t.Fatalf("watch rows survived forget: %v", watchers)
	}
}

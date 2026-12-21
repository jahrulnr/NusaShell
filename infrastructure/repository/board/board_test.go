package repoboard

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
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
	if err := r.CreateTicket(context.Background(), tk, []entity.TicketActivity{tk.NoteCreated()}, nil, valueobject.BoardActor{}, repoNow); err != nil {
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
	comments, _, err := r.Comments(ctx, tk.ID(), 0, 0)
	if err != nil || len(comments) != 2 || comments[0].ID() != first.ID() || comments[1].ID() != second.ID() || comments[0].Files()[0].ID != "u_1" {
		t.Fatalf("comments = %+v err=%v", comments, err)
	}
	acts, _, err := r.Activity(ctx, tk.ID(), 0, 10)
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
	if comments, _, _ := r.Comments(ctx, tk.ID(), 0, 0); len(comments) != 0 {
		t.Fatalf("comment rows survived delete: %v", comments)
	}
	if _, err := r.GetTicket(ctx, tk.ID()); !errors.Is(err, aggregate.ErrTicketNotFound) {
		t.Fatalf("deleted ticket lookup err=%v", err)
	}
}

func TestCommentGetSaveDeleteAndSearch(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "comment editing", "", owner)
	create(t, r, tk)
	other := ticket(t, "p_1", "other ticket", "", owner)
	create(t, r, other)
	files := []entity.TicketFile{{ID: "u_keep", Name: "keep.txt", MediaType: "text/plain", SHA256: "cc", Size: 4}}
	comment, err := entity.NewTicketComment("", tk.ID(), owner, "old wording", files, repoNow.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	act := tk.NoteComment(owner, repoNow.Add(time.Second))
	if err := r.AddComment(ctx, tk, comment, act); err != nil {
		t.Fatal(err)
	}

	got, err := r.GetComment(ctx, tk.ID(), comment.ID())
	if err != nil {
		t.Fatal(err)
	}
	seq, created := got.Seq(), got.CreatedAt()
	if seq == 0 || got.Body() != "old wording" || got.Author() != owner || len(got.Files()) != 1 || got.Files()[0].ID != "u_keep" {
		t.Fatalf("stored comment = %+v", got)
	}
	if _, err := r.GetComment(ctx, other.ID(), comment.ID()); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("wrong-ticket get err=%v", err)
	}
	if _, err := r.GetComment(ctx, tk.ID(), "cm_missing"); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("missing get err=%v", err)
	}

	// Save rewrites only the body: seq, author, files, and created_at stay.
	if err := got.EditBody("new wording"); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveComment(ctx, got); err != nil {
		t.Fatal(err)
	}
	saved, err := r.GetComment(ctx, tk.ID(), comment.ID())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Body() != "new wording" || saved.Seq() != seq || saved.CreatedAt() != created || saved.Author() != owner ||
		len(saved.Files()) != 1 || saved.Files()[0].ID != "u_keep" {
		t.Fatalf("saved comment = %+v", saved)
	}
	search := func(query string) int {
		t.Helper()
		_, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: query})
		if err != nil {
			t.Fatal(err)
		}
		return total
	}
	if n := search("wording"); n != 1 {
		t.Fatalf("edited body still matches: total=%d", n)
	}
	if n := search("old"); n != 0 {
		t.Fatalf("old body still searchable: total=%d", n)
	}

	// A second comment proves deletion leaves the surviving rows' paging
	// and seq cursors untouched.
	second, err := entity.NewTicketComment("", tk.ID(), owner, "survivor", nil, repoNow.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddComment(ctx, tk, second, tk.NoteComment(owner, repoNow.Add(2*time.Second))); err != nil {
		t.Fatal(err)
	}
	before, _, err := r.Comments(ctx, tk.ID(), 0, 0)
	if err != nil || len(before) != 2 {
		t.Fatalf("comments before delete = %+v err=%v", before, err)
	}
	secondSeq := before[1].Seq()

	// A comment entity claiming another ticket cannot overwrite this row.
	foreign, err := entity.NewTicketComment(comment.ID(), other.ID(), owner, "hijack", nil, repoNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveComment(ctx, foreign); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("wrong-ticket save err=%v", err)
	}
	if err := r.DeleteComment(ctx, other.ID(), comment.ID()); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("wrong-ticket delete err=%v", err)
	}

	if err := r.DeleteComment(ctx, tk.ID(), comment.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetComment(ctx, tk.ID(), comment.ID()); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("deleted get err=%v", err)
	}
	if n := search("wording"); n != 0 {
		t.Fatalf("deleted body still searchable: total=%d", n)
	}
	comments, page, err := r.Comments(ctx, tk.ID(), 0, 0)
	if err != nil || len(comments) != 1 || comments[0].ID() != second.ID() || comments[0].Seq() != secondSeq || page.Total != 1 {
		t.Fatalf("comments after delete = %+v page=%+v err=%v", comments, page, err)
	}
	window, page, err := r.CommentsBefore(ctx, tk.ID(), 0, 1)
	if err != nil || len(window) != 1 || window[0].ID() != second.ID() || page.Total != 1 || page.Remaining != 0 {
		t.Fatalf("commentsBefore after delete = %+v page=%+v err=%v", window, page, err)
	}
	if err := r.DeleteComment(ctx, tk.ID(), comment.ID()); !errors.Is(err, entity.ErrTicketCommentNotFound) {
		t.Fatalf("second delete err=%v", err)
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

// Comments and activity page by seq cursor with the list's total and the
// rows remaining beyond the page.
func TestCommentsAndActivityPageBySeqCursor(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "paged", "", owner)
	create(t, r, tk)
	for i := range 5 {
		c, err := entity.NewTicketComment("", tk.ID(), owner, "c"+string(rune('a'+i)), nil, repoNow.Add(time.Duration(i+1)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.AddComment(ctx, tk, c, tk.NoteComment(owner, repoNow.Add(time.Duration(i+1)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}

	comments, page, err := r.Comments(ctx, tk.ID(), 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 || comments[0].Body() != "ca" || comments[1].Body() != "cb" {
		t.Fatalf("page1 comments = %+v", comments)
	}
	if page.Total != 5 || page.Remaining != 3 {
		t.Fatalf("page1 = %+v", page)
	}
	cursor := comments[1].Seq()
	comments, page, err = r.Comments(ctx, tk.ID(), cursor, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 || comments[0].Body() != "cc" || comments[1].Body() != "cd" || page.Remaining != 1 {
		t.Fatalf("page2 = %+v page=%+v", comments, page)
	}
	comments, page, err = r.Comments(ctx, tk.ID(), comments[1].Seq(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].Body() != "ce" || page.Remaining != 0 {
		t.Fatalf("page3 = %+v page=%+v", comments, page)
	}
	if comments, page, err = r.Comments(ctx, tk.ID(), comments[0].Seq(), 2); err != nil || len(comments) != 0 || page.Remaining != 0 {
		t.Fatalf("past-end page = %+v page=%+v err=%v", comments, page, err)
	}

	// 1 created + 5 commented = 6 activity rows, newest first.
	acts, page, err := r.Activity(ctx, tk.ID(), 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 4 || page.Total != 6 || page.Remaining != 2 {
		t.Fatalf("activity page1 = %d rows page=%+v", len(acts), page)
	}
	cursor = acts[3].Seq
	acts, page, err = r.Activity(ctx, tk.ID(), cursor, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 2 || page.Remaining != 0 || acts[1].Kind != enum.TicketActivityCreated {
		t.Fatalf("activity page2 = %+v page=%+v", acts, page)
	}
}

// CommentsBefore pages a ticket's comments newest-first in the window and
// answers them oldest first within the page; Remaining counts the rows
// older than the page.
func TestCommentsBeforePagesNewestWindow(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	tk := ticket(t, "p_1", "paged back", "", owner)
	create(t, r, tk)
	seqs := make([]int64, 5)
	for i := range 5 {
		c, err := entity.NewTicketComment("", tk.ID(), owner, "c"+string(rune('a'+i)), nil, repoNow.Add(time.Duration(i+1)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.AddComment(ctx, tk, c, tk.NoteComment(owner, repoNow.Add(time.Duration(i+1)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	stored, _, err := r.Comments(ctx, tk.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range stored {
		seqs[c.Body()[1]-'a'] = c.Seq()
	}
	bodies := func(cs []entity.TicketComment) []string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = c.Body()
		}
		return out
	}

	// CB1: before 0 takes the newest page; rows come back ascending.
	comments, page, err := r.CommentsBefore(ctx, tk.ID(), 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(comments); !reflect.DeepEqual(got, []string{"cd", "ce"}) {
		t.Fatalf("CB1 comments = %v", got)
	}
	if comments[0].Seq() != seqs[3] || comments[1].Seq() != seqs[4] {
		t.Fatalf("CB1 seqs = %d,%d want %d,%d", comments[0].Seq(), comments[1].Seq(), seqs[3], seqs[4])
	}
	if page.Total != 5 || page.Remaining != 3 {
		t.Fatalf("CB1 page = %+v", page)
	}

	// CB2: before the page's first seq takes the next older window.
	comments, page, err = r.CommentsBefore(ctx, tk.ID(), comments[0].Seq(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(comments); !reflect.DeepEqual(got, []string{"cb", "cc"}) {
		t.Fatalf("CB2 comments = %v", got)
	}
	if page.Remaining != 1 {
		t.Fatalf("CB2 page = %+v", page)
	}

	// CB3: the last window answers what remains with nothing older.
	comments, page, err = r.CommentsBefore(ctx, tk.ID(), comments[0].Seq(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(comments); !reflect.DeepEqual(got, []string{"ca"}) {
		t.Fatalf("CB3 comments = %v", got)
	}
	if page.Remaining != 0 {
		t.Fatalf("CB3 page = %+v", page)
	}

	// CB4: limit <= 0 returns every match, still ascending.
	comments, page, err = r.CommentsBefore(ctx, tk.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(comments); !reflect.DeepEqual(got, []string{"ca", "cb", "cc", "cd", "ce"}) {
		t.Fatalf("CB4 comments = %v", got)
	}
	if page.Total != 5 || page.Remaining != 0 {
		t.Fatalf("CB4 page = %+v", page)
	}
}

func TestTicketBlockersRoundTrip(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()
	by := valueobject.ThreadActor("c_1", "fox", "Fox")

	a := ticket(t, "p_1", "A", "", owner)
	create(t, r, a)
	c := ticket(t, "p_1", "C", "", owner)
	create(t, r, c)
	// b waits on a and c, written atomically with its creation.
	b := ticket(t, "p_1", "B", "", owner)
	if err := r.CreateTicket(ctx, b, []entity.TicketActivity{b.NoteCreated()}, []string{a.ID(), c.ID()}, by, repoNow); err != nil {
		t.Fatal(err)
	}

	blockers, err := r.Blockers(ctx, b.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 2 || blockers[0].Ref() != "#1" || blockers[1].Ref() != "#2" {
		t.Fatalf("blockers = %+v", blockers)
	}
	if blockers[0].Title != "A" || blockers[0].Status != enum.TicketStatusBacklog {
		t.Fatalf("resolved blocker = %+v", blockers[0])
	}
	blocking, err := r.Blocking(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blocking) != 1 || blocking[0].ID != b.ID() || blocking[0].Number != b.Number() {
		t.Fatalf("blocking = %+v", blocking)
	}

	// Replacement keeps surviving rows and drops the rest.
	if err := r.SaveTicketBlockers(ctx, b, nil, []string{c.ID()}, by, repoNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	blockers, err = r.Blockers(ctx, b.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 1 || blockers[0].ID != c.ID() {
		t.Fatalf("after replace blockers = %+v", blockers)
	}
	blocking, err = r.Blocking(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blocking) != 0 {
		t.Fatalf("a still blocks %d tickets", len(blocking))
	}

	// TicketLinks batch read groups both directions for the list.
	waiting, blockingMap, err := r.TicketLinks(ctx, "p_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting[b.ID()]) != 1 || waiting[b.ID()][0].ID != c.ID() {
		t.Fatalf("waiting[%s] = %+v", b.ID(), waiting[b.ID()])
	}
	if len(blockingMap[c.ID()]) != 1 || blockingMap[c.ID()][0].ID != b.ID() {
		t.Fatalf("blocking[%s] = %+v", c.ID(), blockingMap[c.ID()])
	}

	// The blocked list filter follows the effective rule: done blockers stop matching.
	filter := drepo.TicketFilter{ProjectID: "p_1", Blocked: true}
	found, _, err := r.ListTickets(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID() != b.ID() {
		t.Fatalf("blocked filter = %v", ids(found))
	}
	cagg, err := r.GetTicket(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	statusDone := enum.TicketStatusDone
	if _, err := cagg.Apply(aggregate.TicketPatch{Status: &statusDone}, owner, repoNow); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveTicket(ctx, cagg, nil); err != nil {
		t.Fatal(err)
	}
	// The link row stays; only its effect ends.
	blockers, err = r.Blockers(ctx, b.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 1 || blockers[0].Status != enum.TicketStatusDone {
		t.Fatalf("kept link = %+v", blockers)
	}
	found, _, err = r.ListTickets(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 {
		t.Fatalf("done blocker still filters blocked: %v", ids(found))
	}

	// Deleting either endpoint removes the link rows (FK safety).
	if _, err := r.DeleteTicket(ctx, b.ID()); err != nil {
		t.Fatal(err)
	}
	blocking, err = r.Blocking(ctx, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(blocking) != 0 {
		t.Fatalf("links survived ticket delete: %+v", blocking)
	}
}

// A query that is exactly a ticket ref resolves that ticket alone,
// whatever the other filters say — status, archived, and the rest.
func TestRefQueryBypassesFilters(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()

	done := enum.TicketStatusDone
	target := ticket(t, "p_1", "the target", "", owner)
	create(t, r, target)
	applyAndSave(t, r, target, aggregate.TicketPatch{Status: &done}, owner)

	// R1: "#N" returns the done ticket even under an open-status filter.
	for _, q := range []string{"#1", "1"} {
		hits, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: q, Status: []enum.TicketStatus{enum.TicketStatusTodo}})
		if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != target.ID() {
			t.Fatalf("ref %q under status filter total=%d hits=%v err=%v", q, total, ids(hits), err)
		}
	}

	// R3: an archived ticket answers with archived set, filters ignored.
	archived := ticket(t, "p_1", "the archived", "", owner)
	create(t, r, archived)
	act, changed := archived.Archive(owner, repoNow.Add(2*time.Minute))
	if !changed {
		t.Fatal("archive did not change ticket")
	}
	if err := r.SaveTicket(ctx, archived, []entity.TicketActivity{act}); err != nil {
		t.Fatal(err)
	}
	hits, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "#2", Archived: false, Status: []enum.TicketStatus{enum.TicketStatusDone}})
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != archived.ID() || hits[0].ArchivedAt().IsZero() {
		t.Fatalf("archived ref total=%d hits=%v err=%v", total, ids(hits), err)
	}

	// R4: a missing number answers an empty list, total 0.
	hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "#999"})
	if err != nil || total != 0 || len(hits) != 0 {
		t.Fatalf("missing ref total=%d hits=%v err=%v", total, ids(hits), err)
	}

	// R5: "#0", "00", and "#003"-style leading-zero queries are not refs —
	// the words path keeps the filters. "#003" still finds #3 by its
	// numeric token when unfiltered, but the done filter empties it.
	third := ticket(t, "p_1", "the third", "", owner)
	create(t, r, third)
	for _, q := range []string{"#0", "00", "#003"} {
		hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: q, Status: []enum.TicketStatus{enum.TicketStatusDone}})
		if err != nil || total != 0 || len(hits) != 0 {
			t.Fatalf("non-ref %q under status filter total=%d hits=%v err=%v", q, total, ids(hits), err)
		}
	}
	hits, total, err = r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "#003"})
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID() != third.ID() {
		t.Fatalf("leading-zero word query total=%d hits=%v err=%v", total, ids(hits), err)
	}
}

// A numeric token inside a word query ranks the ticket with that number
// first; the rest keeps the existing order.
func TestWordQueryRanksExactNumberFirst(t *testing.T) {
	r, ctx := open(t), context.Background()
	owner := valueobject.OwnerActor()

	// #5 is the decoy: it matches "12 login" and is touched later, so the
	// default order puts it first. #12 is the target the token names.
	var five, twelve *aggregate.Ticket
	for i := 1; i <= 12; i++ {
		title, body := "filler "+strconv.Itoa(i), ""
		switch i {
		case 5:
			title, body = "login tweak", "notes 12 here"
		case 12:
			title, body = "login panel", "issue 12 details"
		}
		tk := ticket(t, "p_1", title, body, owner)
		create(t, r, tk)
		if i == 5 {
			five = tk
		}
		if i == 12 {
			twelve = tk
		}
	}
	pri := enum.TicketPriorityHigh
	acts, err := five.Apply(aggregate.TicketPatch{Priority: &pri}, owner, repoNow.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SaveTicket(ctx, five, acts); err != nil {
		t.Fatal(err)
	}

	hits, total, err := r.ListTickets(ctx, drepo.TicketFilter{ProjectID: "p_1", Query: "12 login"})
	if err != nil || total != 2 || len(hits) != 2 {
		t.Fatalf("word query total=%d hits=%v err=%v", total, ids(hits), err)
	}
	if hits[0].ID() != twelve.ID() || hits[1].ID() != five.ID() {
		t.Fatalf("rank order = %v, want #12 then #5", ids(hits))
	}
}

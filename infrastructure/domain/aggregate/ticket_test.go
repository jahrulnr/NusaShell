package aggregate

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var ticketNow = time.UnixMilli(1_800_000_000_000)

func newTestTicket(t *testing.T, reporter valueobject.BoardActor) *Ticket {
	t.Helper()
	tk, err := NewTicket("", "p_1", "  Fix login  ", "body", "", "", reporter, ticketNow)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestNewTicketDefaultsAndValidation(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	if !strings.HasPrefix(tk.ID(), "tk_") || tk.Title() != "Fix login" || tk.Kind() != enum.TicketKindTask || tk.Status() != enum.TicketStatusBacklog || tk.Priority() != enum.TicketPriorityMedium {
		t.Fatalf("defaults = %+v", tk)
	}
	if tk.OwnerUnread() {
		t.Fatal("owner-created ticket starts unread for the owner")
	}
	byThread := newTestTicket(t, valueobject.ThreadActor("c_1", "fox", ""))
	if !byThread.OwnerUnread() {
		t.Fatal("thread-created ticket does not start unread for the owner")
	}
	if _, err := NewTicket("", "p_1", "", "", "", "", valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("empty title error = %v", err)
	}
	if _, err := NewTicket("", "p_1", strings.Repeat("x", MaxTicketTitle+1), "", "", "", valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("long title error = %v", err)
	}
	if _, err := NewTicket("", "p_1", "ok", strings.Repeat("x", MaxTicketBody+1), "", "", valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("long body error = %v", err)
	}
}

func TestApplyNormalizesLabels(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	labels := []string{"  Foo Bar ", "foo   bar", "Urgent", "", "   ", "multi word label"}
	later := ticketNow.Add(time.Minute)
	acts, err := tk.Apply(TicketPatch{Labels: &labels}, valueobject.OwnerActor(), later)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"foo-bar", "urgent", "multi-word-label"}; !reflect.DeepEqual(tk.Labels(), want) {
		t.Fatalf("labels = %#v, want %#v", tk.Labels(), want)
	}
	if len(acts) != 1 || acts[0].Kind != enum.TicketActivityLabels || acts[0].To != "foo-bar, urgent, multi-word-label" || !tk.UpdatedAt().Equal(later) {
		t.Fatalf("label activity = %+v updatedAt=%s", acts, tk.UpdatedAt())
	}
	tooMany := make([]string, MaxTicketLabels+1)
	for i := range tooMany {
		tooMany[i] = strings.Repeat(string(rune('a'+i)), 1)
	}
	before := tk.Labels()
	if _, err := tk.Apply(TicketPatch{Labels: &tooMany}, valueobject.OwnerActor(), later); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("too many labels error = %v", err)
	}
	if !reflect.DeepEqual(tk.Labels(), before) {
		t.Fatal("invalid labels partially applied")
	}
}

func TestApplyOnlyChangedFieldsAndNoopLeavesTime(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	later := ticketNow.Add(time.Minute)
	title := tk.Title()
	acts, err := tk.Apply(TicketPatch{Title: &title}, valueobject.OwnerActor(), later)
	if err != nil || len(acts) != 0 {
		t.Fatalf("no-op acts=%+v err=%v", acts, err)
	}
	if !tk.UpdatedAt().Equal(ticketNow) {
		t.Fatalf("no-op touched updatedAt: %s", tk.UpdatedAt())
	}
	review := enum.TicketStatusReview
	high := enum.TicketPriorityHigh
	acts, err = tk.Apply(TicketPatch{Status: &review, Priority: &high}, valueobject.OwnerActor(), later)
	if err != nil || len(acts) != 2 {
		t.Fatalf("acts=%+v err=%v", acts, err)
	}
	if acts[0].Kind != enum.TicketActivityStatus || acts[0].From != "backlog" || acts[0].To != "review" || acts[1].Kind != enum.TicketActivityPriority {
		t.Fatalf("unexpected activity fields: %+v", acts)
	}
}

func TestInvalidPatchAppliesNothing(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	longTitle := strings.Repeat("x", MaxTicketTitle+1)
	review := enum.TicketStatusReview
	beforeUpdated := tk.UpdatedAt()
	acts, err := tk.Apply(TicketPatch{Title: &longTitle, Status: &review}, valueobject.OwnerActor(), ticketNow.Add(time.Minute))
	if !errors.Is(err, ErrTicketInvalid) || len(acts) != 0 {
		t.Fatalf("acts=%+v err=%v", acts, err)
	}
	if tk.Title() != "Fix login" || tk.Status() != enum.TicketStatusBacklog || !tk.UpdatedAt().Equal(beforeUpdated) {
		t.Fatalf("invalid patch mutated ticket: %+v", tk)
	}
	bogus := enum.TicketStatus("bogus")
	_, err = tk.Apply(TicketPatch{Status: &bogus}, valueobject.OwnerActor(), ticketNow)
	if !errors.Is(err, ErrTicketInvalid) || !strings.Contains(err.Error(), "backlog, todo, in_progress, review, done, or canceled") {
		t.Fatalf("bogus status error = %v", err)
	}
}

func TestApplyAcceptsCanceledStatus(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	canceled := enum.TicketStatusCanceled
	acts, err := tk.Apply(TicketPatch{Status: &canceled}, valueobject.OwnerActor(), ticketNow.Add(time.Minute))
	if err != nil || len(acts) != 1 || acts[0].Kind != enum.TicketActivityStatus || acts[0].From != "backlog" || acts[0].To != "canceled" {
		t.Fatalf("canceled acts=%+v err=%v", acts, err)
	}
	if tk.Status() != enum.TicketStatusCanceled {
		t.Fatalf("status = %s", tk.Status())
	}
}

func TestApplyUnreadOnlyForNonOwnerAndAssignedActivity(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	review := enum.TicketStatusReview
	thread := valueobject.ThreadActor("c_1", "fox", "")
	if _, err := tk.Apply(TicketPatch{Status: &review}, valueobject.OwnerActor(), ticketNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if tk.OwnerUnread() {
		t.Fatal("owner change set ownerUnread")
	}
	assignee := thread
	acts, err := tk.Apply(TicketPatch{Assignee: &assignee}, thread, ticketNow.Add(2*time.Minute))
	if err != nil || len(acts) != 1 {
		t.Fatalf("assign acts=%+v err=%v", acts, err)
	}
	if !tk.OwnerUnread() {
		t.Fatal("thread change did not set ownerUnread")
	}
	if acts[0].Kind != enum.TicketActivityAssigned || acts[0].From != "" || acts[0].To != "@fox" {
		t.Fatalf("assign activity = %+v", acts[0])
	}
	zero := valueobject.BoardActor{}
	acts, err = tk.Apply(TicketPatch{Assignee: &zero}, valueobject.OwnerActor(), ticketNow.Add(3*time.Minute))
	if err != nil || len(acts) != 1 || acts[0].From != "@fox" || acts[0].To != "" || !tk.Assignee().IsZero() {
		t.Fatalf("unassign acts=%+v ticket=%+v err=%v", acts, tk, err)
	}
}

func TestEditedActivityFieldsAndBlockedClear(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	newTitle, newBody := "Rename", "new description"
	blocked, reason := true, " database down "
	acts, err := tk.Apply(TicketPatch{Title: &newTitle, Body: &newBody, Blocked: &blocked, BlockedReason: &reason}, valueobject.OwnerActor(), ticketNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 4 || acts[0].Field != "title" || acts[0].From != "Fix login" || acts[0].To != "Rename" || acts[1].Field != "body" || acts[1].From != "" || acts[1].To != "" {
		t.Fatalf("edited activities = %+v", acts)
	}
	if !tk.Blocked() || tk.BlockedReason() != "database down" {
		t.Fatalf("blocked state = %v %q", tk.Blocked(), tk.BlockedReason())
	}
	unblocked := false
	acts, err = tk.Apply(TicketPatch{Blocked: &unblocked}, valueobject.OwnerActor(), ticketNow.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if tk.Blocked() || tk.BlockedReason() != "" {
		t.Fatalf("unblock did not clear reason: %v %q", tk.Blocked(), tk.BlockedReason())
	}
	if len(acts) != 2 || acts[0].Field != "blocked" || acts[1].Field != "blockedReason" {
		t.Fatalf("unblock activities = %+v", acts)
	}
}

func TestArchivedRefusesApplyAndRestore(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	act, changed := tk.Archive(valueobject.OwnerActor(), ticketNow.Add(time.Minute))
	if !changed || act.Kind != enum.TicketActivityArchived || !tk.Archived() {
		t.Fatalf("archive = %+v changed=%v ticket=%+v", act, changed, tk)
	}
	if _, changed := tk.Archive(valueobject.OwnerActor(), ticketNow.Add(2*time.Minute)); changed {
		t.Fatal("second archive reported a change")
	}
	title := "new"
	if _, err := tk.Apply(TicketPatch{Title: &title}, valueobject.OwnerActor(), ticketNow.Add(3*time.Minute)); !errors.Is(err, ErrTicketArchived) {
		t.Fatalf("archived apply error = %v", err)
	}
	act, changed = tk.Restore(valueobject.OwnerActor(), ticketNow.Add(4*time.Minute))
	if !changed || act.Kind != enum.TicketActivityRestored || tk.Archived() {
		t.Fatalf("restore = %+v changed=%v ticket=%+v", act, changed, tk)
	}
}

func TestNoteCommentAndWakeTargets(t *testing.T) {
	threadA := valueobject.ThreadActor("c_a", "fox", "")
	tk := newTestTicket(t, threadA)
	before := tk.UpdatedAt()
	tk.MarkSeenByOwner()
	if tk.OwnerUnread() || !tk.UpdatedAt().Equal(before) {
		t.Fatal("MarkSeenByOwner did more than clear unread")
	}
	act := tk.NoteComment(threadA, ticketNow.Add(time.Minute))
	if act.Kind != enum.TicketActivityCommented || act.Actor != threadA || !tk.OwnerUnread() || !tk.UpdatedAt().Equal(ticketNow.Add(time.Minute)) {
		t.Fatalf("comment activity = %+v ticket=%+v", act, tk)
	}
	watchers := []string{"c_a", "c_b", "c_a", "c_c", ""}
	if got, want := tk.WakeTargets(watchers, threadA), []string{"c_b", "c_c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wake targets by actor = %v, want %v", got, want)
	}
	if got, want := tk.WakeTargets(watchers, valueobject.OwnerActor()), []string{"c_a", "c_b", "c_c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wake targets by owner = %v, want %v", got, want)
	}
}

func TestApplyAssigneeIdentityIgnoresDisplaySnapshot(t *testing.T) {
	now := time.Now()
	reporter := valueobject.OwnerActor()
	ticket, err := NewTicket("", "p_1", "x", "", "", "", reporter, now)
	if err != nil {
		t.Fatal(err)
	}
	first := valueobject.ThreadActor("c_1", "fox", "Fox")
	acts, err := ticket.Apply(TicketPatch{Assignee: &first}, reporter, now)
	if err != nil || len(acts) != 1 {
		t.Fatalf("initial assign acts=%v err=%v", acts, err)
	}
	renamed := valueobject.ThreadActor("c_1", "", "Fox renamed")
	acts, err = ticket.Apply(TicketPatch{Assignee: &renamed}, reporter, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 0 {
		t.Fatalf("same thread id with a new display snapshot produced %+v", acts)
	}
	if !ticket.UpdatedAt().Equal(now) {
		t.Fatal("display-only assignee difference touched updatedAt")
	}
}

// A ticket's description carries its own files: attach adds them in order as
// one activity, detach removes one and answers it, and an archived ticket
// refuses both like any edit.
func TestAttachDetachDescriptionFiles(t *testing.T) {
	threadA := valueobject.ThreadActor("c_a", "fox", "")
	tk := newTestTicket(t, valueobject.OwnerActor())
	files := []entity.TicketFile{{ID: "u_1", Name: "a.png", Size: 10}, {ID: "u_2", Name: "b.pdf", Size: 20}}
	act, err := tk.Attach(files, threadA, ticketNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != enum.TicketActivityAttached || act.To != "a.png, b.pdf" || !tk.OwnerUnread() || len(tk.Files()) != 2 {
		t.Fatalf("attach activity = %+v files=%+v unread=%v", act, tk.Files(), tk.OwnerUnread())
	}
	if _, err := tk.Attach(nil, threadA, ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("empty attach err = %v", err)
	}
	if _, err := tk.Attach([]entity.TicketFile{{Name: "no-id"}}, threadA, ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("unstored file err = %v", err)
	}
	many := make([]entity.TicketFile, MaxTicketFiles-1)
	for i := range many {
		many[i] = entity.TicketFile{ID: "u_m" + strconv.Itoa(i), Name: "m"}
	}
	if _, err := tk.Attach(many, threadA, ticketNow); !errors.Is(err, ErrTicketInvalid) || len(tk.Files()) != 2 {
		t.Fatalf("over-cap attach err = %v files=%d", err, len(tk.Files()))
	}

	removed, act, err := tk.Detach("u_1", valueobject.OwnerActor(), ticketNow.Add(2*time.Minute))
	if err != nil || removed.ID != "u_1" || act.Kind != enum.TicketActivityDetached || act.From != "a.png" {
		t.Fatalf("detach = %+v %+v %v", removed, act, err)
	}
	if got := tk.Files(); len(got) != 1 || got[0].ID != "u_2" {
		t.Fatalf("files after detach = %+v", got)
	}
	if _, _, err := tk.Detach("u_1", valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("second detach err = %v", err)
	}

	tk.Archive(valueobject.OwnerActor(), ticketNow)
	if _, err := tk.Attach(files[:1], threadA, ticketNow); !errors.Is(err, ErrTicketArchived) {
		t.Fatalf("archived attach err = %v", err)
	}
	if _, _, err := tk.Detach("u_2", threadA, ticketNow); !errors.Is(err, ErrTicketArchived) {
		t.Fatalf("archived detach err = %v", err)
	}
}

// An empty value is refused, never read as a clear: erasing the body or the
// labels takes the explicit flags, each of which conflicts with a supplied
// value for the same field.
func TestApplyRejectsEmptyValuesAndHonorsClear(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	body := "desc"
	labels := []string{"a"}
	if _, err := tk.Apply(TicketPatch{Body: &body, Labels: &labels}, valueobject.OwnerActor(), ticketNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	emptyBody := ""
	if _, err := tk.Apply(TicketPatch{Body: &emptyBody}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("empty body err = %v", err)
	}
	emptyLabels := []string{}
	if _, err := tk.Apply(TicketPatch{Labels: &emptyLabels}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("empty labels err = %v", err)
	}
	blankLabels := []string{"", "  "}
	if _, err := tk.Apply(TicketPatch{Labels: &blankLabels}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("blank-only labels err = %v", err)
	}
	emptyReason := " "
	if _, err := tk.Apply(TicketPatch{BlockedReason: &emptyReason}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("empty blockedReason err = %v", err)
	}
	if _, err := tk.Apply(TicketPatch{ClearBody: true, Body: &body}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("clear+body err = %v", err)
	}
	if _, err := tk.Apply(TicketPatch{ClearLabels: true, Labels: &labels}, valueobject.OwnerActor(), ticketNow); !errors.Is(err, ErrTicketInvalid) {
		t.Fatalf("clear+labels err = %v", err)
	}
	if tk.Body() != "desc" || !reflect.DeepEqual(tk.Labels(), []string{"a"}) {
		t.Fatalf("refused patches mutated ticket: body=%q labels=%v", tk.Body(), tk.Labels())
	}

	acts, err := tk.Apply(TicketPatch{ClearBody: true, ClearLabels: true}, valueobject.OwnerActor(), ticketNow.Add(2*time.Minute))
	if err != nil || len(acts) != 2 {
		t.Fatalf("clear acts=%+v err=%v", acts, err)
	}
	if tk.Body() != "" || len(tk.Labels()) != 0 {
		t.Fatalf("clear left body=%q labels=%v", tk.Body(), tk.Labels())
	}
	// Clearing an already-empty field is a no-op patch, not an error.
	if _, err := tk.Apply(TicketPatch{ClearBody: true}, valueobject.OwnerActor(), ticketNow); err != nil {
		t.Fatalf("re-clear body err = %v", err)
	}
}

func testBlocker(id string, number int, status enum.TicketStatus) BlockerRef {
	return BlockerRef{ID: id, Number: number, Title: "blocker " + id, Status: status, ProjectID: "p_1"}
}

func TestValidateBlockerRefusesBadEdges(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	for name, b := range map[string]BlockerRef{
		"self":      {ID: tk.ID(), Number: 9, Title: "self", Status: enum.TicketStatusTodo, ProjectID: "p_1"},
		"otherProj": {ID: "tk_x", Number: 1, Title: "x", Status: enum.TicketStatusTodo, ProjectID: "p_2"},
		"done":      testBlocker("tk_d", 2, enum.TicketStatusDone),
		"canceled":  testBlocker("tk_c", 3, enum.TicketStatusCanceled),
	} {
		if err := tk.ValidateBlocker(b); !errors.Is(err, ErrTicketInvalid) {
			t.Fatalf("%s: err = %v, want ErrTicketInvalid", name, err)
		}
	}
	for _, status := range []enum.TicketStatus{enum.TicketStatusBacklog, enum.TicketStatusTodo, enum.TicketStatusInProgress, enum.TicketStatusReview} {
		if err := tk.ValidateBlocker(testBlocker("tk_"+status.String(), 4, status)); err != nil {
			t.Fatalf("status %s refused: %v", status, err)
		}
	}
}

func TestIsBlockedEffectiveState(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	done := testBlocker("tk_d", 1, enum.TicketStatusDone)
	active := testBlocker("tk_a", 2, enum.TicketStatusInProgress)
	canceled := testBlocker("tk_c", 3, enum.TicketStatusCanceled)

	if tk.IsBlocked(nil) {
		t.Fatal("unblocked ticket reports blocked")
	}
	if !tk.IsBlocked([]BlockerRef{active}) {
		t.Fatal("active blocker does not block")
	}
	if tk.IsBlocked([]BlockerRef{done}) {
		t.Fatal("done blocker still blocks")
	}
	if !tk.IsBlocked([]BlockerRef{canceled}) {
		t.Fatal("canceled blocker must stay active")
	}
	// The manual flag blocks on its own and survives an emptied link set.
	manual := newTestTicket(t, valueobject.OwnerActor())
	if _, err := manual.Apply(TicketPatch{Blocked: ptrBool(true)}, valueobject.OwnerActor(), ticketNow); err != nil {
		t.Fatal(err)
	}
	if !manual.IsBlocked(nil) || !manual.IsBlocked([]BlockerRef{done}) {
		t.Fatal("manual block lost")
	}
	if !manual.IsBlocked([]BlockerRef{active}) || !tk.IsBlocked(append([]BlockerRef{active}, done)) {
		t.Fatal("combined state wrong")
	}
}

func ptrBool(v bool) *bool { return &v }

func TestLinkActivityFields(t *testing.T) {
	tk := newTestTicket(t, valueobject.OwnerActor())
	by := valueobject.OwnerActor()
	b := testBlocker("tk_b", 7, enum.TicketStatusTodo)

	add := tk.NoteLinkChange(by, b, true, ticketNow)
	if add.Kind != enum.TicketActivityBlocked || add.Field != "blockedBy" || add.To != "#7 blocker tk_b" {
		t.Fatalf("add act = %+v", add)
	}
	del := tk.NoteLinkChange(by, b, false, ticketNow)
	if del.Field != "unblockedBy" || del.From != "#7 blocker tk_b" {
		t.Fatalf("del act = %+v", del)
	}
	un := tk.NoteAutoUnblock(by, b, ticketNow)
	if un.Field != "autoUnblocked" || un.From != "#7 blocker tk_b" {
		t.Fatalf("unblock act = %+v", un)
	}
	again := tk.NoteAutoBlock(by, b, ticketNow)
	if again.Field != "autoBlocked" || again.To != "#7 blocker tk_b" {
		t.Fatalf("reblock act = %+v", again)
	}
}

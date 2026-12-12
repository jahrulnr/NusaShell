package aggregate

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var (
	// ErrTicketNotFound reports a ticket id or number without a ticket.
	ErrTicketNotFound = errors.New("ticket not found")
	// ErrTicketInvalid is the identity of every ticket field validation failure.
	ErrTicketInvalid = errors.New("ticket invalid")
	// ErrTicketArchived rejects changes to an archived ticket.
	ErrTicketArchived = errors.New("ticket is archived")
)

const (
	// MaxTicketTitle bounds a title in runes: it is a line every surface shows.
	MaxTicketTitle = 200
	// MaxTicketBody bounds a body in bytes.
	MaxTicketBody = 65536
	// MaxTicketLabels bounds how many labels one ticket carries.
	MaxTicketLabels = 10
	// MaxTicketLabel bounds one label in runes.
	MaxTicketLabel = 32
	// MaxTicketFiles bounds the attachments a ticket's description carries;
	// evidence beyond that belongs in comments.
	MaxTicketFiles = 20
)

// BlockerRef is one resolved blocked-by link as a reader sees it: the
// blocker's durable id plus the display fields resolved at read time —
// numbers are never stored on the link.
type BlockerRef struct {
	ID        string
	Number    int
	Title     string
	Status    enum.TicketStatus
	ProjectID string
}

// Ref is the display reference of a resolved link, "#12".
func (b BlockerRef) Ref() string { return "#" + strconv.Itoa(b.Number) }

// Label is the one-line form activity records carry: ref plus title.
func (b BlockerRef) Label() string { return b.Ref() + " " + b.Title }

// BlockerActive reports whether a resolved blocker still blocks: every
// status but done does — canceled included, because cancel is not
// completion. Done links stay stored; they simply stop blocking.
func BlockerActive(b BlockerRef) bool { return b.Status != enum.TicketStatusDone }

// Ticket is one board ticket in a project. The number is the human reference
// inside that project; the id is the durable global one.
type Ticket struct {
	id            string
	projectID     string
	number        int
	title         string
	body          string
	kind          enum.TicketKind
	status        enum.TicketStatus
	priority      enum.TicketPriority
	labels        []string
	assignee      valueobject.BoardActor // zero = unassigned
	reporter      valueobject.BoardActor
	files         []entity.TicketFile
	blocked       bool
	blockedReason string
	ownerUnread   bool
	archivedAt    time.Time
	createdAt     time.Time
	updatedAt     time.Time
}

// NewTicket builds a live ticket. An empty id mints one; empty kind and
// priority take their defaults (task and medium). The repository assigns
// Number when it stores the ticket.
func NewTicket(id, projectID, title, body string, kind enum.TicketKind, priority enum.TicketPriority, reporter valueobject.BoardActor, now time.Time) (*Ticket, error) {
	vo, err := valueobject.NewID("tk", id)
	if err != nil {
		return nil, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("%w: project id is required", ErrTicketInvalid)
	}
	title, err = ticketTitle(title)
	if err != nil {
		return nil, err
	}
	if err := ticketBody(body); err != nil {
		return nil, err
	}
	if reporter.IsZero() {
		return nil, fmt.Errorf("%w: reporter is required", ErrTicketInvalid)
	}
	if kind == "" {
		kind = enum.TicketKindTask
	}
	if _, ok := enum.ParseTicketKind(kind.String()); !ok {
		return nil, fmt.Errorf("%w: kind must be feature, bug, or task", ErrTicketInvalid)
	}
	if priority == "" {
		priority = enum.TicketPriorityMedium
	}
	if _, ok := enum.ParseTicketPriority(priority.String()); !ok {
		return nil, fmt.Errorf("%w: priority must be low, medium, high, or urgent", ErrTicketInvalid)
	}
	return &Ticket{
		id: vo.String(), projectID: projectID, title: title, body: body,
		kind: kind, status: enum.TicketStatusBacklog, priority: priority,
		reporter: reporter, ownerUnread: !reporter.IsOwner(), createdAt: now, updatedAt: now,
	}, nil
}

func ticketTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("%w: title is required and cannot be cleared — omit title to leave it unchanged", ErrTicketInvalid)
	}
	if utf8.RuneCountInString(title) > MaxTicketTitle {
		return "", fmt.Errorf("%w: title is at most %d characters", ErrTicketInvalid, MaxTicketTitle)
	}
	return title, nil
}

func ticketBody(body string) error {
	if len(body) > MaxTicketBody {
		return fmt.Errorf("%w: body is at most %d bytes", ErrTicketInvalid, MaxTicketBody)
	}
	return nil
}

func ticketLabels(labels []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range labels {
		label := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(raw))), "-")
		if label == "" {
			continue
		}
		if utf8.RuneCountInString(label) > MaxTicketLabel {
			return nil, fmt.Errorf("%w: label %q is at most %d characters", ErrTicketInvalid, raw, MaxTicketLabel)
		}
		if !seen[label] {
			seen[label] = true
			out = append(out, label)
		}
	}
	if len(out) > MaxTicketLabels {
		return nil, fmt.Errorf("%w: at most %d labels", ErrTicketInvalid, MaxTicketLabels)
	}
	return out, nil
}

// TicketPatch is the one mutation entry point for a ticket's fields. Nil
// leaves a field alone; a pointer to the zero assignee unassigns it. An
// empty value is not a clear — it is refused — so erasing the body or the
// labels takes the explicit ClearBody/ClearLabels flags, each of which
// conflicts with a supplied value for the same field.
type TicketPatch struct {
	Title         *string
	Body          *string
	Kind          *enum.TicketKind
	Status        *enum.TicketStatus
	Priority      *enum.TicketPriority
	Labels        *[]string
	Assignee      *valueobject.BoardActor
	Blocked       *bool
	BlockedReason *string
	ClearBody     bool
	ClearLabels   bool
}

// Apply validates the whole patch first, applies the fields that actually
// change, and returns one activity per changed field. A no-op patch returns
// nothing and leaves updatedAt alone. An effective change by anyone but the
// owner is unread for the owner.
func (t *Ticket) Apply(p TicketPatch, by valueobject.BoardActor, now time.Time) ([]entity.TicketActivity, error) {
	if t.Archived() {
		return nil, fmt.Errorf("%w: restore the ticket before changing it", ErrTicketArchived)
	}
	if p.ClearBody && p.Body != nil {
		return nil, fmt.Errorf("%w: body cannot be both supplied and cleared", ErrTicketInvalid)
	}
	if p.ClearLabels && p.Labels != nil {
		return nil, fmt.Errorf("%w: labels cannot be both supplied and cleared", ErrTicketInvalid)
	}
	if p.Body != nil && *p.Body == "" {
		return nil, fmt.Errorf("%w: body is empty: omit body to leave it unchanged, or clear it explicitly", ErrTicketInvalid)
	}
	if p.BlockedReason != nil && strings.TrimSpace(*p.BlockedReason) == "" {
		return nil, fmt.Errorf("%w: blockedReason is empty: omit it to leave it unchanged, and unblocking clears it", ErrTicketInvalid)
	}

	title, body := t.title, t.body
	kind, status, priority := t.kind, t.status, t.priority
	labels, assignee := t.labels, t.assignee
	blocked, blockedReason := t.blocked, t.blockedReason

	if p.Title != nil {
		v, err := ticketTitle(*p.Title)
		if err != nil {
			return nil, err
		}
		title = v
	}
	if p.Body != nil {
		if err := ticketBody(*p.Body); err != nil {
			return nil, err
		}
		body = *p.Body
	}
	if p.Kind != nil {
		if _, ok := enum.ParseTicketKind(p.Kind.String()); !ok {
			return nil, fmt.Errorf("%w: kind must be feature, bug, or task", ErrTicketInvalid)
		}
		kind = *p.Kind
	}
	if p.Status != nil {
		if _, ok := enum.ParseTicketStatus(p.Status.String()); !ok {
			return nil, fmt.Errorf("%w: status must be backlog, todo, in_progress, review, done, or canceled", ErrTicketInvalid)
		}
		status = *p.Status
	}
	if p.Priority != nil {
		if _, ok := enum.ParseTicketPriority(p.Priority.String()); !ok {
			return nil, fmt.Errorf("%w: priority must be low, medium, high, or urgent", ErrTicketInvalid)
		}
		priority = *p.Priority
	}
	if p.Labels != nil {
		v, err := ticketLabels(*p.Labels)
		if err != nil {
			return nil, err
		}
		// Blanks normalize away, so a list of only blanks is the same empty
		// value as [] — refused here rather than read as a clear.
		if len(v) == 0 {
			return nil, fmt.Errorf("%w: labels is empty: omit labels to leave them unchanged, or clear them explicitly", ErrTicketInvalid)
		}
		labels = v
	}
	if p.Assignee != nil {
		assignee = *p.Assignee
	}
	if p.Blocked != nil {
		blocked = *p.Blocked
	}
	if p.BlockedReason != nil {
		blockedReason = strings.TrimSpace(*p.BlockedReason)
	}
	if p.ClearBody {
		body = ""
	}
	if p.ClearLabels {
		labels = nil
	}
	if !blocked {
		blockedReason = ""
	}

	var acts []entity.TicketActivity
	add := func(kind enum.TicketActivityKind, field, from, to string) {
		acts = append(acts, entity.TicketActivity{TicketID: t.id, Actor: by, Kind: kind, Field: field, From: from, To: to, At: now})
	}
	if title != t.title {
		add(enum.TicketActivityEdited, "title", t.title, title)
	}
	if body != t.body {
		add(enum.TicketActivityEdited, "body", "", "")
	}
	if kind != t.kind {
		add(enum.TicketActivityTicketKind, "kind", t.kind.String(), kind.String())
	}
	if status != t.status {
		add(enum.TicketActivityStatus, "status", t.status.String(), status.String())
	}
	if priority != t.priority {
		add(enum.TicketActivityPriority, "priority", t.priority.String(), priority.String())
	}
	if !slices.Equal(labels, t.labels) {
		add(enum.TicketActivityLabels, "labels", strings.Join(t.labels, ", "), strings.Join(labels, ", "))
	}
	if assignee.Kind != t.assignee.Kind || assignee.ID != t.assignee.ID {
		add(enum.TicketActivityAssigned, "assignee", t.assignee.Name, assignee.Name)
	}
	if blocked != t.blocked {
		add(enum.TicketActivityBlocked, "blocked", strconv.FormatBool(t.blocked), strconv.FormatBool(blocked))
	}
	if blockedReason != t.blockedReason {
		add(enum.TicketActivityBlocked, "blockedReason", t.blockedReason, blockedReason)
	}
	if len(acts) == 0 {
		return nil, nil
	}

	t.title, t.body, t.kind, t.status, t.priority = title, body, kind, status, priority
	t.labels, t.assignee, t.blocked, t.blockedReason = labels, assignee, blocked, blockedReason
	t.updatedAt = now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return acts, nil
}

// NoteCreated is the creation activity of this ticket.
func (t *Ticket) NoteCreated() entity.TicketActivity {
	return entity.TicketActivity{TicketID: t.id, Actor: t.reporter, Kind: enum.TicketActivityCreated, At: t.createdAt}
}

// Archive archives a live ticket. The bool is false when it already was
// archived and nothing changed.
func (t *Ticket) Archive(by valueobject.BoardActor, now time.Time) (entity.TicketActivity, bool) {
	if t.Archived() {
		return entity.TicketActivity{}, false
	}
	t.archivedAt, t.updatedAt = now, now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityArchived, At: now}, true
}

// Restore brings an archived ticket back. The bool is false when it was
// already live and nothing changed.
func (t *Ticket) Restore(by valueobject.BoardActor, now time.Time) (entity.TicketActivity, bool) {
	if !t.Archived() {
		return entity.TicketActivity{}, false
	}
	t.archivedAt, t.updatedAt = time.Time{}, now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityRestored, At: now}, true
}

// NoteComment records a comment on the ticket: it is activity and a change
// the owner has not seen when another thread wrote it.
// NoteLinkChange records one blocked-by edge change on the timeline:
// added draws the edge to blocker b, removed lifts it. The edge itself
// lives in the link table; this is only its narration.
func (t *Ticket) NoteLinkChange(by valueobject.BoardActor, b BlockerRef, added bool, now time.Time) entity.TicketActivity {
	act := entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityBlocked, At: now}
	if added {
		act.Field, act.To = "blockedBy", b.Label()
	} else {
		act.Field, act.From = "unblockedBy", b.Label()
	}
	return act
}

// NoteAutoUnblock records the moment this ticket's effective block lifted
// because blocker b reached done while no other blocker or the manual flag
// still held it.
func (t *Ticket) NoteAutoUnblock(by valueobject.BoardActor, b BlockerRef, now time.Time) entity.TicketActivity {
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityBlocked, Field: "autoUnblocked", From: b.Label(), At: now}
}

// NoteAutoBlock records the moment this ticket became effectively blocked
// again because blocker b left done — a reopen or a cancel.
func (t *Ticket) NoteAutoBlock(by valueobject.BoardActor, b BlockerRef, now time.Time) entity.TicketActivity {
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityBlocked, Field: "autoBlocked", To: b.Label(), At: now}
}

func (t *Ticket) NoteComment(by valueobject.BoardActor, now time.Time) entity.TicketActivity {
	t.updatedAt = now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityCommented, At: now}
}

// Attach adds stored files to the ticket's description, in order. It is one
// activity naming every file, and like any edit it is refused on an archived
// ticket and unread for the owner when another thread made it.
func (t *Ticket) Attach(files []entity.TicketFile, by valueobject.BoardActor, now time.Time) (entity.TicketActivity, error) {
	if t.Archived() {
		return entity.TicketActivity{}, fmt.Errorf("%w: restore the ticket before changing it", ErrTicketArchived)
	}
	if len(files) == 0 {
		return entity.TicketActivity{}, fmt.Errorf("%w: attach at least one file", ErrTicketInvalid)
	}
	if len(t.files)+len(files) > MaxTicketFiles {
		return entity.TicketActivity{}, fmt.Errorf("%w: a ticket carries at most %d files; put more evidence in a comment", ErrTicketInvalid, MaxTicketFiles)
	}
	if err := entity.ValidTicketFiles(files); err != nil {
		return entity.TicketActivity{}, fmt.Errorf("%w: %w", ErrTicketInvalid, err)
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	t.files = append(slices.Clone(t.files), files...)
	t.updatedAt = now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityAttached, Field: "files", To: strings.Join(names, ", "), At: now}, nil
}

// Detach removes one file from the ticket's description and answers the
// removed record, so the caller can drop its stored bytes once the change
// commits. Comment files are not the ticket's and are never detached here.
func (t *Ticket) Detach(fileID string, by valueobject.BoardActor, now time.Time) (entity.TicketFile, entity.TicketActivity, error) {
	if t.Archived() {
		return entity.TicketFile{}, entity.TicketActivity{}, fmt.Errorf("%w: restore the ticket before changing it", ErrTicketArchived)
	}
	i := slices.IndexFunc(t.files, func(f entity.TicketFile) bool { return f.ID == fileID })
	if i < 0 {
		return entity.TicketFile{}, entity.TicketActivity{}, fmt.Errorf("%w: file %s is not attached to %s", ErrTicketNotFound, fileID, t.Ref())
	}
	removed := t.files[i]
	t.files = slices.Delete(slices.Clone(t.files), i, i+1)
	t.updatedAt = now
	if !by.IsOwner() {
		t.ownerUnread = true
	}
	return removed, entity.TicketActivity{TicketID: t.id, Actor: by, Kind: enum.TicketActivityDetached, Field: "files", From: removed.Name, At: now}, nil
}

// MarkSeenByOwner clears the owner-unread mark. It is not a ticket edit and
// does not touch updatedAt.
func (t *Ticket) MarkSeenByOwner() { t.ownerUnread = false }

// ValidateBlocker enforces what a NEW blocked-by link may point at: never
// the ticket itself, never another project, never a ticket already done or
// canceled — a finished ticket cannot start blocking. A link that already
// exists follows the completion rules instead (see IsBlocked), so keeping
// a done or canceled blocker in a replacement set is not re-validated here.
func (t *Ticket) ValidateBlocker(b BlockerRef) error {
	if b.ID == t.id {
		return fmt.Errorf("%w: a ticket cannot block itself", ErrTicketInvalid)
	}
	if b.ProjectID != t.projectID {
		return fmt.Errorf("%w: blocker %s belongs to another project", ErrTicketInvalid, b.Ref())
	}
	if b.Status == enum.TicketStatusDone || b.Status == enum.TicketStatusCanceled {
		return fmt.Errorf("%w: %s is %s — a finished ticket cannot block", ErrTicketInvalid, b.Ref(), b.Status)
	}
	return nil
}

// IsBlocked reports the effective blocked state: the manual flag or any
// blocker whose status is not done. The manual flag and the link set are
// independent — clearing links never clears a manual block, and unblocking
// manually never touches the links.
func (t Ticket) IsBlocked(blockers []BlockerRef) bool {
	if t.blocked {
		return true
	}
	for _, b := range blockers {
		if BlockerActive(b) {
			return true
		}
	}
	return false
}

// SetNumber hydrates the number the repository assigned at creation.
func (t *Ticket) SetNumber(number int) { t.number = number }

// SetStored hydrates the persisted state after NewTicket rebuilt identity,
// content, and reporter.
func (t *Ticket) SetStored(status enum.TicketStatus, labels []string, files []entity.TicketFile, assignee valueobject.BoardActor, blocked bool, blockedReason string, ownerUnread bool, archivedAt, createdAt, updatedAt time.Time) {
	t.status, t.labels, t.files, t.assignee = status, labels, files, assignee
	t.blocked, t.blockedReason, t.ownerUnread = blocked, blockedReason, ownerUnread
	t.archivedAt, t.createdAt, t.updatedAt = archivedAt, createdAt, updatedAt
}

// Ref is the ticket's human reference inside its project.
func (t *Ticket) Ref() string { return "#" + strconv.Itoa(t.number) }

// WakeTargets chooses which watching conversations hear of a change by by:
// every watcher except the thread that made the change, deduped in watch
// order. The owner never excludes a thread — owner changes notify every watcher.
func (t *Ticket) WakeTargets(watchers []string, by valueobject.BoardActor) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(watchers))
	for _, id := range watchers {
		if id == "" || seen[id] || (by.Kind == valueobject.BoardActorKindThread && id == by.ID) {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (t Ticket) ID() string                       { return t.id }
func (t Ticket) ProjectID() string                { return t.projectID }
func (t Ticket) Number() int                      { return t.number }
func (t Ticket) Title() string                    { return t.title }
func (t Ticket) Body() string                     { return t.body }
func (t Ticket) Kind() enum.TicketKind            { return t.kind }
func (t Ticket) Status() enum.TicketStatus        { return t.status }
func (t Ticket) Priority() enum.TicketPriority    { return t.priority }
func (t Ticket) Labels() []string                 { return t.labels }
func (t Ticket) Assignee() valueobject.BoardActor { return t.assignee }
func (t Ticket) Reporter() valueobject.BoardActor { return t.reporter }
func (t Ticket) Files() []entity.TicketFile       { return t.files }
func (t Ticket) Blocked() bool                    { return t.blocked }
func (t Ticket) BlockedReason() string            { return t.blockedReason }
func (t Ticket) OwnerUnread() bool                { return t.ownerUnread }
func (t Ticket) Archived() bool                   { return !t.archivedAt.IsZero() }
func (t Ticket) ArchivedAt() time.Time            { return t.archivedAt }
func (t Ticket) CreatedAt() time.Time             { return t.createdAt }
func (t Ticket) UpdatedAt() time.Time             { return t.updatedAt }

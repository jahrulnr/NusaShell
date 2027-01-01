// Package appboard runs project ticket boards: ticket CRUD, comments with
// evidence files, watches, and batched wake messages for watching threads.
package appboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Waker delivers a wake message into a thread and reports what the delivery
// ladder did with it. The control application implements it when the board
// is wired.
type Waker interface {
	Wake(ctx context.Context, convID, text string) (WakeOutcome, error)
}

// WakeOutcome is what the delivery ladder did with one coalesced batch.
type WakeOutcome struct {
	Delivery string // steer, turn, queued, skipped
	Reason   string // skipped: permission | full
}

// BoardIndexer keeps the ticket meaning index in step with committed
// writes and answers meaning queries for search. application/boardsearch
// implements it; nil means semantic search is off.
type BoardIndexer interface {
	// Reindex marks one ticket for re-embedding; it never fails the write.
	Reindex(ctx context.Context, ticketID string)
	// Drop removes one ticket's vector after archive or delete.
	Drop(ctx context.Context, ticketID string)
	// Meaning embeds the query and returns every live ticket's cosine
	// similarity to it; model "" means no embedding role is set, an error
	// means meaning search is unavailable. Thresholding and ordering are
	// the caller's domain decision.
	Meaning(ctx context.Context, projectID, query string) (string, []dservice.BoardMeaningHit, error)
}

// ThreadInfo is the slice of the conversation repository the board needs.
type ThreadInfo interface {
	Info(ctx context.Context, convID string) (drepo.ConversationInfo, error)
	List(ctx context.Context) ([]drepo.ConversationInfo, error)
	// Exists reports whether the room's stored record is still present —
	// the cheap probe actor views use to mark a deleted room. It answers
	// storage, not the decorated Info projection.
	Exists(ctx context.Context, convID string) (bool, error)
}

// ThreadRoute is what a new project room starts on: an agent, a provider
// and model, or — for the owner's models.threads route — a fusion the
// first send resolves, with the effort a provider-model room begins with.
type ThreadRoute struct {
	Agent    string
	Provider string
	Model    string
	Effort   enum.Effort
	Fusion   string
}

// ThreadSpawn is one new-agent assignment's spawn request. Prompt and Title
// are already composed; Project is the project id the room joins.
type ThreadSpawn struct {
	Prompt   string
	Title    string
	Project  string
	Agent    string
	Provider string
	Model    string
	Effort   enum.Effort
	Fusion   string
	Dispatch valueobject.Dispatch
}

// SpawnedThread is the admitted room a spawn produced. Label is the room's
// @handle — the harness contract requires it non-empty.
type SpawnedThread struct {
	ID    string
	Label string
	Title string
}

// ThreadSpawner opens the project room a "new" assignee names. The control
// application implements it when the board is wired; a nil spawner means
// new-agent assignment is unavailable.
type ThreadSpawner interface {
	SpawnThread(ctx context.Context, in ThreadSpawn) (SpawnedThread, error)
}

// Options tunes the use case.
type Options struct {
	WakeDelay time.Duration // default 10s
	Now       func() time.Time
	Log       *slog.Logger
	// Spawner opens the room an assignee "new" names; nil disables it.
	Spawner ThreadSpawner
	// ThreadRoute is the owner's live default thread runtime (the
	// models.threads role — agent, provider+model, or fusion), read on
	// each new-agent assignment.
	ThreadRoute func() (ThreadRoute, error)
	// Projects reads the local-models switch a wake's ticket and target
	// rooms answer to (ADR-0021 point 5); nil means no project can be
	// under the rule, so every wake carries its lines.
	Projects drepo.Project
}

// wakeLineCap bounds one wake text: a burst larger than this keeps the first
// lines in arrival order and counts the rest in one line.
const wakeLineCap = 20

// wakeEntry is one queued change-set for one ticket: the immutable ticket
// id unwatch matches on (refs are project-local, so "#1" alone cannot name
// it), the ref the wake text shows, and that call's lines in order.
type wakeEntry struct {
	ticketID string
	ref      string
	lines    []string
}

type wakeBatch struct {
	entries []wakeEntry
	timer   *time.Timer
}

// App is the board use case.
type App struct {
	repo        drepo.Board
	convs       ThreadInfo
	files       drepo.Uploads
	waker       Waker
	boardSearch BoardIndexer
	spawner     ThreadSpawner
	threadRoute func() (ThreadRoute, error)
	projects    drepo.Project
	wakeDelay   time.Duration
	now         func() time.Time
	log         *slog.Logger

	mu              sync.Mutex // serializes read-modify-write mutations in this process
	onChange        func(projectID, ticketID string)
	onCommentChange func(projectID, ticketID string, change CommentChange)

	wakeMu  sync.Mutex
	pending map[string]*wakeBatch
	closed  bool
}

// New wires the board use case.
func New(repo drepo.Board, convs ThreadInfo, files drepo.Uploads, waker Waker, opts Options) *App {
	if opts.WakeDelay <= 0 {
		opts.WakeDelay = 10 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &App{repo: repo, convs: convs, files: files, waker: waker, spawner: opts.Spawner, threadRoute: opts.ThreadRoute, projects: opts.Projects, wakeDelay: opts.WakeDelay, now: opts.Now, log: opts.Log, pending: map[string]*wakeBatch{}}
}

// OnChange sets the socket broadcast hook. It is called after every
// committed mutation; nil is allowed.
func (a *App) OnChange(fn func(projectID, ticketID string)) { a.onChange = fn }

// OnCommentChange sets the hook a committed comment edit or delete fires
// instead of OnChange, carrying the targeted change clients patch loaded
// comment pages from. It runs after the board unlocks, once per mutation;
// nil is allowed.
func (a *App) OnCommentChange(fn func(projectID, ticketID string, change CommentChange)) {
	a.onCommentChange = fn
}

// UseBoardSearch attaches the meaning index: committed writes re-index or
// drop their ticket's vector, and List merges meaning hits into searches.
func (a *App) UseBoardSearch(idx BoardIndexer) { a.boardSearch = idx }

// reindex marks a committed ticket for re-embedding; the indexer owns
// failure handling, so the write never sees an error.
func (a *App) reindex(ctx context.Context, ticketID string) {
	if a.boardSearch != nil {
		a.boardSearch.Reindex(ctx, ticketID)
	}
}

// dropIndex removes a committed ticket's vector after archive or delete.
func (a *App) dropIndex(ctx context.Context, ticketID string) {
	if a.boardSearch != nil {
		a.boardSearch.Drop(ctx, ticketID)
	}
}

func (a *App) changed(projectID, ticketID string) {
	if a.onChange != nil {
		a.onChange(projectID, ticketID)
	}
}

func (a *App) commentChanged(projectID, ticketID string, change CommentChange) {
	if a.onCommentChange != nil {
		a.onCommentChange(projectID, ticketID, change)
	}
}

// Close stops pending wake timers. Lines not yet sent are dropped.
func (a *App) Close() {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	a.closed = true
	for id, batch := range a.pending {
		batch.timer.Stop()
		delete(a.pending, id)
	}
}

// ThreadScope answers the project and actor of a calling thread. A thread
// outside any project has no board.
func (a *App) ThreadScope(ctx context.Context, self string) (string, valueobject.BoardActor, error) {
	info, err := a.convs.Info(ctx, self)
	if err != nil {
		return "", valueobject.BoardActor{}, err
	}
	if info.ProjectID == "" {
		return "", valueobject.BoardActor{}, apperror.New(409, "this thread is not in a project — the board belongs to projects", nil)
	}
	if err := a.requireProject(ctx, info.ProjectID); err != nil {
		return "", valueobject.BoardActor{}, err
	}
	return info.ProjectID, valueobject.ThreadActor(info.ID, info.Label, info.Title), nil
}

// InProject reports whether the calling thread belongs to a project — the
// board's tools are offered only there. An unknown or empty caller reads
// as project-less; only a real lookup failure is an error, so the catalog
// filter never hides tools on a transient miss.
func (a *App) InProject(ctx context.Context, self string) (bool, error) {
	if strings.TrimSpace(self) == "" {
		return false, nil
	}
	info, err := a.convs.Info(ctx, self)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return info.ProjectID != "", nil
}

// ActorView is a board actor as callers read it.
type ActorView struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Removed reports that a thread actor's room no longer exists — the
	// name stays the write-time snapshot. Comment and activity actors of
	// ticket detail reads resolve it: true when the room is definitively
	// gone, false when it is still stored, and the field stays absent
	// when the lookup could not decide. Other actors leave it unset.
	Removed *bool `json:"removed,omitempty"`
}

// FileView is one comment attachment as callers read it.
type FileView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	Path      string `json:"path,omitempty"`
}

// LinkView is one resolved blocked-by or blocks endpoint as callers read it.
type LinkView struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Ref    string `json:"ref"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// TicketView is one ticket as callers read it. Blocked is the effective
// state — the manual flag or an active blocker — while BlockedManual names
// the manual flag alone; the two never merge.
type TicketView struct {
	ID            string     `json:"id"`
	Number        int        `json:"number"`
	Ref           string     `json:"ref"`
	ProjectID     string     `json:"projectId"`
	Title         string     `json:"title"`
	Body          string     `json:"body"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	Priority      string     `json:"priority"`
	Labels        []string   `json:"labels"`
	Files         []FileView `json:"files"`
	Assignee      *ActorView `json:"assignee"`
	Reporter      ActorView  `json:"reporter"`
	Blocked       bool       `json:"blocked"`
	BlockedManual bool       `json:"blockedManual"`
	BlockedReason string     `json:"blockedReason,omitempty"`
	BlockedBy     []LinkView `json:"blockedBy"`
	Blocks        []LinkView `json:"blocks"`
	OwnerUnread   bool       `json:"ownerUnread"`
	Archived      bool       `json:"archived"`
	ArchivedAt    time.Time  `json:"archivedAt,omitzero"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	// NewAgentError is ephemeral operation feedback: the ticket's own
	// mutation committed but the "new" assignee's room could not be
	// spawned or assigned. It is never persisted.
	NewAgentError string `json:"newAgentError,omitempty"`
	// Match and Score describe how a non-empty-query search found the
	// ticket: "word" for the FTS path, "meaning" for a vector hit with its
	// cosine. Both stay empty on unqueried lists.
	Match string  `json:"match,omitempty"`
	Score float64 `json:"score,omitempty"`
}

// CommentView is one comment as callers read it.
type CommentView struct {
	ID        string     `json:"id"`
	TicketID  string     `json:"ticketId"`
	Author    ActorView  `json:"author"`
	Body      string     `json:"body"`
	Files     []FileView `json:"files"`
	CreatedAt time.Time  `json:"createdAt"`
}

// CommentChange is the targeted resource.changed payload one committed
// comment edit or delete carries: the comment id and whether it was
// deleted. The frame stays identifiers-only like every resource change —
// a client that needs the new body reads the comment itself.
type CommentChange struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// ActivityView is one activity row as callers read it.
type ActivityView struct {
	Seq   int64     `json:"seq"`
	Actor ActorView `json:"actor"`
	Kind  string    `json:"kind"`
	Field string    `json:"field"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	At    time.Time `json:"at"`
}

// DetailQuery pages one ticket detail read. Comments walk backward from
// CommentsBefore (seq smaller, 0 starts at the newest page) or forward from
// CommentsAfter (seq greater) — the two cursors are exclusive. Activity
// walks backward from ActivityBefore (seq smaller, 0 starts at the newest).
// Limit 0 takes the default page size; values above the maximum clamp to
// it and negatives are refused.
type DetailQuery struct {
	CommentsAfter  int64 `json:"commentsAfter"`
	CommentsBefore int64 `json:"commentsBefore"`
	ActivityBefore int64 `json:"activityBefore"`
	Limit          int   `json:"limit"`
}

// PageInfo describes one paged list inside TicketDetail. NextCursor is the
// seq to feed back as the next page's cursor and is set only when HasMore.
type PageInfo struct {
	Total      int   `json:"total"`
	Returned   int   `json:"returned"`
	Remaining  int   `json:"remaining"`
	HasMore    bool  `json:"hasMore"`
	NextCursor int64 `json:"nextCursor,omitempty"`
}

// TicketDetail is one ticket with its timeline.
type TicketDetail struct {
	Ticket       TicketView     `json:"ticket"`
	Comments     []CommentView  `json:"comments"`
	Activity     []ActivityView `json:"activity"`
	CommentsPage PageInfo       `json:"commentsPage"`
	ActivityPage PageInfo       `json:"activityPage"`
	Watchers     []string       `json:"watchers"`
}

// ListView is one board page plus its project counts. Semantic reports the
// meaning-search state for a non-empty query — "on", "off", or
// "unavailable" — and stays empty on unqueried lists.
type ListView struct {
	Tickets  []TicketView       `json:"tickets"`
	Total    int                `json:"total"`
	Counts   drepo.TicketCounts `json:"counts"`
	Semantic string             `json:"semantic,omitempty"`
}

func actorView(actor valueobject.BoardActor) ActorView {
	return ActorView{Kind: actor.Kind, ID: actor.ID, Name: actor.Name}
}

// ticketLinks is the resolved link set one view is built from: blockers are
// the tickets this one waits on, blocking the tickets waiting on it.
type ticketLinks struct {
	blockers []aggregate.BlockerRef
	blocking []aggregate.BlockerRef
}

func linkView(b aggregate.BlockerRef) LinkView {
	return LinkView{ID: b.ID, Number: b.Number, Ref: b.Ref(), Title: b.Title, Status: b.Status.String()}
}

// ticketView is the one place the effective blocked state is computed:
// IsBlocked over the manual flag and the active blockers, blockedBy listing
// only blockers that still block, and blocks listing waiting tickets only
// while this ticket still blocks them.
func ticketView(t *aggregate.Ticket, links ticketLinks) TicketView {
	v := TicketView{
		ID: t.ID(), Number: t.Number(), Ref: t.Ref(), ProjectID: t.ProjectID(),
		Title: t.Title(), Body: t.Body(), Kind: t.Kind().String(), Status: t.Status().String(), Priority: t.Priority().String(),
		Labels: t.Labels(), Reporter: actorView(t.Reporter()),
		Blocked: t.IsBlocked(links.blockers), BlockedManual: t.Blocked(), BlockedReason: t.BlockedReason(),
		BlockedBy: []LinkView{}, Blocks: []LinkView{},
		OwnerUnread: t.OwnerUnread(), Archived: t.Archived(), ArchivedAt: t.ArchivedAt(), CreatedAt: t.CreatedAt(), UpdatedAt: t.UpdatedAt(),
	}
	for _, b := range links.blockers {
		if aggregate.BlockerActive(b) {
			v.BlockedBy = append(v.BlockedBy, linkView(b))
		}
	}
	if t.Status() != enum.TicketStatusDone {
		for _, b := range links.blocking {
			v.Blocks = append(v.Blocks, linkView(b))
		}
	}
	if !t.Assignee().IsZero() {
		assignee := actorView(t.Assignee())
		v.Assignee = &assignee
	}
	v.Files = fileViews(t.Files())
	return v
}

// linksFor reads one ticket's resolved link set.
func (a *App) linksFor(ctx context.Context, ticketID string) (ticketLinks, error) {
	blockers, err := a.repo.Blockers(ctx, ticketID)
	if err != nil {
		return ticketLinks{}, err
	}
	blocking, err := a.repo.Blocking(ctx, ticketID)
	if err != nil {
		return ticketLinks{}, err
	}
	return ticketLinks{blockers: blockers, blocking: blocking}, nil
}

// view builds the caller-facing ticket with its links resolved — the same
// builder every single-ticket response goes through.
func (a *App) view(ctx context.Context, t *aggregate.Ticket) (TicketView, error) {
	links, err := a.linksFor(ctx, t.ID())
	if err != nil {
		return TicketView{}, err
	}
	return ticketView(t, links), nil
}

func commentView(c entity.TicketComment) CommentView {
	return CommentView{ID: c.ID(), TicketID: c.TicketID(), Author: actorView(c.Author()), Body: c.Body(), Files: fileViews(c.Files()), CreatedAt: c.CreatedAt()}
}

// fileViews renders stored attachment records — a ticket's and a comment's
// share the shape. Path is filled only where a reader needs the local file.
func fileViews(files []entity.TicketFile) []FileView {
	out := make([]FileView, len(files))
	for i, f := range files {
		out[i] = FileView{ID: f.ID, Name: f.Name, MediaType: f.MediaType, Size: f.Size}
	}
	return out
}

func activityView(a entity.TicketActivity) ActivityView {
	return ActivityView{Seq: a.Seq, Actor: actorView(a.Actor), Kind: a.Kind.String(), Field: a.Field, From: a.From, To: a.To, At: a.At}
}

// commentPageInfo and activityPageInfo turn a repository page into the
// PageInfo callers read. The cursor is the last row's seq — the boundary the
// next page resumes from — and only exists while rows remain.
func commentPageInfo(rows []entity.TicketComment, page drepo.BoardPage, forward bool) PageInfo {
	out := PageInfo{Total: page.Total, Returned: len(rows), Remaining: page.Remaining, HasMore: page.Remaining > 0}
	if out.HasMore && len(rows) > 0 {
		if forward {
			out.NextCursor = rows[len(rows)-1].Seq()
		} else {
			out.NextCursor = rows[0].Seq()
		}
	}
	return out
}

func activityPageInfo(rows []entity.TicketActivity, page drepo.BoardPage) PageInfo {
	out := PageInfo{Total: page.Total, Returned: len(rows), Remaining: page.Remaining, HasMore: page.Remaining > 0}
	if out.HasMore && len(rows) > 0 {
		out.NextCursor = rows[len(rows)-1].Seq
	}
	return out
}

// roomRemoved reports whether convID's stored room record is definitively
// absent: true when gone, false when still stored. A lookup failure
// answers nil — callers keep the snapshot and the wire omits the field —
// and is logged, since "removed" is asserted only on a definitive miss.
func (a *App) roomRemoved(ctx context.Context, convID string) *bool {
	exists, err := a.convs.Exists(ctx, convID)
	if err != nil {
		a.log.Warn("board: could not check an actor's room", "room", convID, "err", err)
		return nil
	}
	removed := !exists
	return &removed
}

// markActorsRemoved flags thread actors whose room no longer exists. Each
// distinct room id is probed once — conversation I/O, so callers run this
// after the board lock is released — and owner actors or id-less actors
// are never probed. An undecided lookup leaves Removed nil.
func (a *App) markActorsRemoved(ctx context.Context, actors []*ActorView) {
	probes := map[string][]*ActorView{}
	for _, actor := range actors {
		if actor == nil || actor.Kind != valueobject.BoardActorKindThread || actor.ID == "" {
			continue
		}
		probes[actor.ID] = append(probes[actor.ID], actor)
	}
	for id, group := range probes {
		removed := a.roomRemoved(ctx, id)
		for _, actor := range group {
			actor.Removed = removed
		}
	}
}

func (a *App) requireProject(ctx context.Context, projectID string) error {
	if strings.TrimSpace(projectID) == "" {
		return apperror.New(400, "board needs a project id", nil)
	}
	_, deleted, err := a.repo.ProjectDeletedAt(ctx, projectID)
	if err != nil {
		return err
	}
	if deleted {
		return apperror.New(404, "project not found", nil)
	}
	return nil
}

func parseKind(v string) (enum.TicketKind, error) {
	if v == "" {
		return "", nil
	}
	k, ok := enum.ParseTicketKind(v)
	if !ok {
		return "", apperror.New(400, "kind must be one of feature, bug, task", nil)
	}
	return k, nil
}

func parseStatus(v string) (enum.TicketStatus, error) {
	if v == "" {
		return "", nil
	}
	s, ok := enum.ParseTicketStatus(v)
	if !ok {
		return "", apperror.New(400, "status must be one of backlog, todo, in_progress, review, done, canceled", nil)
	}
	return s, nil
}

func parsePriority(v string) (enum.TicketPriority, error) {
	if v == "" {
		return "", nil
	}
	p, ok := enum.ParseTicketPriority(v)
	if !ok {
		return "", apperror.New(400, "priority must be one of low, medium, high, urgent", nil)
	}
	return p, nil
}

func ruleError(err error) error {
	if errors.Is(err, aggregate.ErrTicketArchived) {
		return apperror.New(409, err.Error(), nil)
	}
	return apperror.New(400, err.Error(), nil)
}

func storedTicketError(err error) error {
	if errors.Is(err, aggregate.ErrTicketNotFound) {
		return apperror.New(404, "ticket not found", err)
	}
	return err
}

func storedCommentError(err error) error {
	if errors.Is(err, entity.ErrTicketCommentNotFound) {
		return apperror.New(404, "comment not found", err)
	}
	return err
}

// resolveTicket resolves "#12", "12", or a ticket id inside the explicit
// project. A ticket of another project is indistinguishable from a missing one.
func (a *App) resolveTicket(ctx context.Context, projectID, ref string) (*aggregate.Ticket, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, apperror.New(400, `ticket ref is required: "#12", "12", or the ticket id`, nil)
	}
	var t *aggregate.Ticket
	var err error
	numberText := ref
	if after, ok := strings.CutPrefix(numberText, "#"); ok {
		numberText = after
	}
	if numberText != "" && strings.IndexFunc(numberText, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		number, convErr := strconv.Atoi(numberText)
		if convErr != nil || number < 1 {
			return nil, apperror.New(400, "ticket ref must be #12, 12, or a ticket id", nil)
		}
		t, err = a.repo.TicketByNumber(ctx, projectID, number)
	} else if strings.HasPrefix(ref, "#") {
		return nil, apperror.New(400, "ticket ref must be #12, 12, or a ticket id", nil)
	} else {
		t, err = a.repo.GetTicket(ctx, ref)
	}
	if err != nil {
		return nil, storedTicketError(err)
	}
	if t.ProjectID() != projectID {
		return nil, apperror.New(404, "ticket not found", nil)
	}
	return t, nil
}

// resolveAssignee resolves owner, none, a thread id, or a thread's @label in
// the same project. Label lookup follows control.resolve: exact id first,
// then a normalized-label scan.
func (a *App) resolveAssignee(ctx context.Context, projectID, raw string) (valueobject.BoardActor, error) {
	raw = strings.TrimSpace(raw)
	switch raw {
	case "", "none":
		return valueobject.BoardActor{}, nil
	case "owner":
		return valueobject.OwnerActor(), nil
	}
	info, err := a.convs.Info(ctx, raw)
	if err != nil {
		label := valueobject.NormalizeLabel(raw)
		infos, listErr := a.convs.List(ctx)
		if listErr != nil {
			return valueobject.BoardActor{}, listErr
		}
		found := false
		for _, candidate := range infos {
			if label != "" && candidate.Label == label {
				info = candidate
				found = true
				break
			}
		}
		if !found {
			return valueobject.BoardActor{}, err
		}
	}
	if info.ProjectID != projectID {
		return valueobject.BoardActor{}, apperror.New(409, "the assignee thread is not in this project", nil)
	}
	id := info.ID
	if id == "" {
		id = raw
	}
	return valueobject.ThreadActor(id, info.Label, info.Title), nil
}

// ResolveAssignee resolves the delivery-level assignee spelling (owner, none,
// @label, or thread id) inside a project.
func (a *App) ResolveAssignee(ctx context.Context, projectID, raw string) (valueobject.BoardActor, error) {
	return a.resolveAssignee(ctx, projectID, raw)
}

// List answers one filtered page of a project's board.
func (a *App) List(ctx context.Context, projectID string, f drepo.TicketFilter) (ListView, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return ListView{}, err
	}
	switch f.Sort {
	case "", "updated", "created", "priority", "number":
	default:
		return ListView{}, apperror.New(400, "sort must be one of updated, created, priority, number", nil)
	}
	f.ProjectID = projectID
	tickets, total, err := a.repo.ListTickets(ctx, f)
	if err != nil {
		return ListView{}, err
	}
	var counts drepo.TicketCounts
	if number, ok := drepo.TicketQueryRef(f.Query); ok {
		counts, err = a.refCounts(ctx, projectID, number)
	} else {
		counts, err = a.repo.Counts(ctx, projectID)
	}
	if err != nil {
		return ListView{}, err
	}
	waiting, blocking, err := a.repo.TicketLinks(ctx, projectID)
	if err != nil {
		return ListView{}, err
	}
	out := ListView{Total: total, Counts: counts, Tickets: make([]TicketView, len(tickets))}
	for i := range tickets {
		out.Tickets[i] = ticketView(&tickets[i], ticketLinks{blockers: waiting[tickets[i].ID()], blocking: blocking[tickets[i].ID()]})
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		for i := range out.Tickets {
			out.Tickets[i].Match = "word"
		}
		out.Semantic = a.meaningSearch(ctx, projectID, q, f, &out)
	}
	return out, nil
}

// meaningSearch runs the meaning pass of a non-empty-query list: it reports
// the semantic state and merges meaning hits into the page's remaining
// slots — after the word hits, deduplicated, strongest first, capped by
// the same limit the repository applied. The word path's rows, order, and
// count are untouched.
func (a *App) meaningSearch(ctx context.Context, projectID, query string, f drepo.TicketFilter, out *ListView) string {
	semantic := "off"
	if a.boardSearch == nil {
		return semantic
	}
	model, scored, err := a.boardSearch.Meaning(ctx, projectID, query)
	if err != nil {
		a.log.Warn("board: meaning search failed", "err", err)
		return "unavailable"
	}
	if model == "" {
		return semantic
	}
	semantic = "on"
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	wordIDs := make([]string, len(out.Tickets))
	wordSet := make(map[string]bool, len(out.Tickets))
	for i, t := range out.Tickets {
		wordIDs[i] = t.ID
		wordSet[t.ID] = true
	}
	order := dservice.BoardSearchOrder(wordIDs, dservice.BoardMeaningFilter(scored, wordSet), limit)
	scoreByID := make(map[string]float64, len(scored))
	for _, h := range scored {
		scoreByID[h.TicketID] = h.Score
	}
	for _, id := range order[len(wordIDs):] {
		t, err := a.repo.GetTicket(ctx, id)
		if err != nil || t == nil || !t.ArchivedAt().IsZero() {
			continue
		}
		v, err := a.view(ctx, t)
		if err != nil {
			continue
		}
		v.Match = "meaning"
		v.Score = scoreByID[id]
		out.Tickets = append(out.Tickets, v)
		out.Total++
	}
	return semantic
}

// refCounts answers the counts of a query that is exactly a ticket ref:
// the same one-row set the list returns, in the TicketCounts shape — a
// live ticket counts under its status, an archived one under archived.
// Tickets answers one page of a project's tickets matching query — the
// board read the conversation reference candidates reuse. Live tickets
// only; total counts the whole match set, so a caller can tell a capped
// page from everything there is.
func (a *App) Tickets(ctx context.Context, projectID, query string, limit int) ([]aggregate.Ticket, int, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return nil, 0, err
	}
	return a.repo.ListTickets(ctx, drepo.TicketFilter{ProjectID: projectID, Query: query, Limit: limit})
}

func (a *App) refCounts(ctx context.Context, projectID string, number int) (drepo.TicketCounts, error) {
	counts := drepo.TicketCounts{ByStatus: map[enum.TicketStatus]int{}}
	t, err := a.repo.TicketByNumber(ctx, projectID, number)
	if errors.Is(err, aggregate.ErrTicketNotFound) {
		return counts, nil
	}
	if err != nil {
		return counts, err
	}
	if t.ArchivedAt().IsZero() {
		counts.Live = 1
		if t.OwnerUnread() {
			counts.Unread = 1
		}
		counts.ByStatus[t.Status()] = 1
	} else {
		counts.Archived = 1
	}
	return counts, nil
}

// Get answers one ticket. ownerSeen marks the owner's unread flag seen only
// when it was set; that write is not ticket activity and does not wake anyone.
// Comments and activity arrive one page at a time per q; a zero Limit takes
// the default page size and the maximum clamps. With no comment cursor the
// newest page answers; CommentsBefore walks older pages and CommentsAfter
// walks newer ones — the two are exclusive.
func (a *App) Get(ctx context.Context, projectID, ref string, ownerSeen bool, q DetailQuery) (TicketDetail, error) {
	if q.Limit < 0 || q.CommentsAfter < 0 || q.CommentsBefore < 0 || q.ActivityBefore < 0 {
		return TicketDetail{}, apperror.New(400, "paging cursors and limit must be non-negative", nil)
	}
	if q.CommentsAfter > 0 && q.CommentsBefore > 0 {
		return TicketDetail{}, apperror.New(400, "commentsAfter and commentsBefore are exclusive", nil)
	}
	limit := q.Limit
	if limit == 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	seen := false
	ticketID := ""
	out, err := func() (TicketDetail, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		t, err := a.resolveTicket(ctx, projectID, ref)
		if err != nil {
			return TicketDetail{}, err
		}
		if ownerSeen && t.OwnerUnread() {
			t.MarkSeenByOwner()
			if err := a.repo.SaveTicket(ctx, t, nil); err != nil {
				return TicketDetail{}, storedTicketError(err)
			}
			seen = true
			ticketID = t.ID()
		}
		var comments []entity.TicketComment
		var commentsPage drepo.BoardPage
		forwardComments := q.CommentsAfter > 0
		if forwardComments {
			comments, commentsPage, err = a.repo.Comments(ctx, t.ID(), q.CommentsAfter, limit)
		} else {
			comments, commentsPage, err = a.repo.CommentsBefore(ctx, t.ID(), q.CommentsBefore, limit)
		}
		if err != nil {
			return TicketDetail{}, err
		}
		activity, activityPage, err := a.repo.Activity(ctx, t.ID(), q.ActivityBefore, limit)
		if err != nil {
			return TicketDetail{}, err
		}
		watchers, err := a.repo.Watchers(ctx, t.ID())
		if err != nil {
			return TicketDetail{}, err
		}
		view, err := a.view(ctx, t)
		if err != nil {
			return TicketDetail{}, err
		}
		out := TicketDetail{
			Ticket:   view,
			Comments: make([]CommentView, len(comments)), Activity: make([]ActivityView, len(activity)),
			CommentsPage: commentPageInfo(comments, commentsPage, forwardComments), ActivityPage: activityPageInfo(activity, activityPage),
			Watchers: watchers,
		}
		located := func(files []FileView) {
			for j := range files {
				if attachment, err := a.files.Get(ctx, files[j].ID); err == nil {
					files[j].Path = strings.TrimPrefix(attachment.URI(), "file://")
				}
			}
		}
		located(out.Ticket.Files)
		for i := range comments {
			out.Comments[i] = commentView(comments[i])
			located(out.Comments[i].Files)
		}
		for i := range activity {
			out.Activity[i] = activityView(activity[i])
		}
		return out, nil
	}()
	// The seen-mark committed inside the lock, so its notice fires even
	// when a later read failed — the same ordering the old deferred unlock
	// had.
	if seen {
		a.changed(projectID, ticketID)
	}
	if err != nil {
		return TicketDetail{}, err
	}
	// Actor room probes are conversation I/O: they run after the board lock
	// is released so a slow room store never stalls board mutations.
	actors := make([]*ActorView, 0, len(out.Comments)+len(out.Activity))
	for i := range out.Comments {
		actors = append(actors, &out.Comments[i].Author)
	}
	for i := range out.Activity {
		actors = append(actors, &out.Activity[i].Actor)
	}
	a.markActorsRemoved(ctx, actors)
	return out, nil
}

// CreateInput is a board create call. Enum fields use their stored string
// forms; empty kind and priority take the domain defaults.
type CreateInput struct {
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Kind     string   `json:"kind"`
	Priority string   `json:"priority"`
	Status   string   `json:"status"`
	Labels   []string `json:"labels"`
	Assignee string   `json:"assignee"`
	// BlockedBy is the replacement blocked-by set: refs (#12, 12, or a ticket
	// id) of tickets in the same project this ticket waits on.
	BlockedBy []string `json:"blockedBy"`
	// Files are the description's attachments. Each delivery reads them its
	// own way (multipart parts, workspace paths), so they never decode from
	// the JSON body.
	Files []FileInput `json:"-"`
}

// Create adds a ticket to a project, with its description's attachments
// stored first and removed again when the ticket never commits.
func (a *App) Create(ctx context.Context, projectID string, by valueobject.BoardActor, in CreateInput) (TicketView, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return TicketView{}, err
	}
	inputFiles, err := checkFiles(in.Files)
	if err != nil {
		return TicketView{}, err
	}
	kind, err := parseKind(in.Kind)
	if err != nil {
		return TicketView{}, err
	}
	priority, err := parsePriority(in.Priority)
	if err != nil {
		return TicketView{}, err
	}
	status, err := parseStatus(in.Status)
	if err != nil {
		return TicketView{}, err
	}
	var patch aggregate.TicketPatch
	if status != "" {
		patch.Status = &status
	}
	// An empty label list is not a patch value — creation starts with no
	// labels either way, so only a non-empty list is forwarded.
	if len(in.Labels) > 0 {
		patch.Labels = &in.Labels
	}
	// "new" is a sentinel, never a stored assignee: the route is resolved
	// before any mutation, the ticket commits without it, and the spawned
	// room's label becomes the assignee in a second committed mutation.
	newAgent := strings.TrimSpace(in.Assignee) == "new"
	var route ThreadRoute
	watchAssignee := false
	if newAgent {
		route, err = a.newAgentRoute(ctx, by)
		if err != nil {
			return TicketView{}, err
		}
	} else if strings.TrimSpace(in.Assignee) != "" {
		assignee, err := a.resolveAssignee(ctx, projectID, in.Assignee)
		if err != nil {
			return TicketView{}, err
		}
		patch.Assignee = &assignee
		watchAssignee = assignee.Kind == valueobject.BoardActorKindThread && assignee.ID != ""
	}
	blockers, err := a.resolveBlockers(ctx, projectID, in.BlockedBy)
	if err != nil {
		return TicketView{}, err
	}

	var t *aggregate.Ticket
	var acts []entity.TicketActivity
	err = func() error {
		a.mu.Lock()
		committed := false
		ticketID := ""
		defer func() {
			a.mu.Unlock()
			if committed {
				a.changed(projectID, ticketID)
			}
		}()
		var err error
		t, err = aggregate.NewTicket("", projectID, in.Title, in.Body, kind, priority, by, a.now())
		if err != nil {
			return ruleError(err)
		}
		acts = []entity.TicketActivity{t.NoteCreated()}
		more, err := t.Apply(patch, by, a.now())
		if err != nil {
			return ruleError(err)
		}
		files, saved, err := a.saveFiles(ctx, inputFiles)
		if err != nil {
			return err
		}
		fail := func(err error) error {
			a.deleteFiles(ctx, saved)
			return err
		}
		// The description's files are part of creation, like its other
		// creation-time values: no separate activity line.
		if len(files) > 0 {
			if _, err := t.Attach(files, by, a.now()); err != nil {
				return fail(ruleError(err))
			}
		}
		// Creation-time values are part of creation, not changes: the only
		// extra line worth recording is an assignment the creator handed out.
		for _, act := range more {
			if act.Kind == enum.TicketActivityAssigned {
				acts = append(acts, act)
			}
		}
		// Creation-time links are validated like any new edge — never self,
		// never finished — and each gets its own timeline line.
		var blockerIDs []string
		if blockers != nil {
			blockerIDs = make([]string, 0, len(blockers))
			for _, b := range blockers {
				if err := t.ValidateBlocker(b); err != nil {
					return fail(ruleError(err))
				}
				blockerIDs = append(blockerIDs, b.ID)
				acts = append(acts, t.NoteLinkChange(by, b, true, a.now()))
			}
		}
		if err := a.repo.CreateTicket(ctx, t, acts, blockerIDs, by, a.now()); err != nil {
			return fail(err)
		}
		if watchAssignee {
			if err := a.repo.Watch(ctx, t.ID(), patch.Assignee.ID, a.now()); err != nil {
				return err
			}
		}
		committed = true
		ticketID = t.ID()
		a.queueWake(ctx, t, by, activityLines(t, acts, nil))
		return nil
	}()
	if err != nil {
		return TicketView{}, err
	}
	a.reindex(ctx, t.ID())
	if !newAgent {
		return a.view(ctx, t)
	}
	return a.assignNewAgent(ctx, projectID, by, t, route)
}

// resolveBlockers resolves a blockedBy replacement list — refs "#12", "12",
// or a ticket id — to tickets of the project, refusing duplicates. An empty
// or absent list resolves to nil: no links.
func (a *App) resolveBlockers(ctx context.Context, projectID string, refs []string) ([]aggregate.BlockerRef, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	out := make([]aggregate.BlockerRef, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		t, err := a.resolveTicket(ctx, projectID, ref)
		if err != nil {
			return nil, err
		}
		if seen[t.ID()] {
			return nil, apperror.New(400, "blockedBy lists "+t.Ref()+" twice", nil)
		}
		seen[t.ID()] = true
		out = append(out, aggregate.BlockerRef{ID: t.ID(), Number: t.Number(), Title: t.Title(), Status: t.Status(), ProjectID: t.ProjectID()})
	}
	return out, nil
}

// checkBlockerCycle refuses a new edge t → b when b already waits on t,
// directly or through other tickets. The walk follows stored links only;
// the message names the chain it found.
func (a *App) checkBlockerCycle(ctx context.Context, t *aggregate.Ticket, b aggregate.BlockerRef) error {
	var path []aggregate.BlockerRef
	found, err := a.blockerPath(ctx, b, t.ID(), map[string]bool{}, &path)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	// path ends at the target itself, so the chain reads t → b → … → t.
	chain := make([]string, 0, len(path)+2)
	chain = append(chain, t.Ref(), b.Ref())
	for _, p := range path {
		chain = append(chain, p.Ref())
	}
	return apperror.New(400, "blockedBy creates a cycle: "+strings.Join(chain, " -> "), nil)
}

// blockerPath depth-first walks the blocked-by graph from ref toward
// targetID, accumulating the refs it passes through. visited keeps a shared
// subgraph from being walked twice.
func (a *App) blockerPath(ctx context.Context, ref aggregate.BlockerRef, targetID string, visited map[string]bool, path *[]aggregate.BlockerRef) (bool, error) {
	if ref.ID == targetID {
		return true, nil
	}
	if visited[ref.ID] {
		return false, nil
	}
	visited[ref.ID] = true
	blockers, err := a.repo.Blockers(ctx, ref.ID)
	if err != nil {
		return false, err
	}
	for _, next := range blockers {
		*path = append(*path, next)
		found, err := a.blockerPath(ctx, next, targetID, visited, path)
		if err != nil || found {
			return found, err
		}
		*path = (*path)[:len(*path)-1]
	}
	return false, nil
}

// refreshWaiting recomputes the effective block of every ticket waiting on
// t after t's status moved from→to. A ticket whose block lifted gets one
// "autoUnblocked" line; one that became blocked again gets "autoBlocked".
// It answers the ids whose stored state changed, for the change broadcast.
func (a *App) refreshWaiting(ctx context.Context, t *aggregate.Ticket, from, to string, by valueobject.BoardActor) []string {
	fromStatus, fromOK := enum.ParseTicketStatus(from)
	toStatus, toOK := enum.ParseTicketStatus(to)
	if !fromOK || !toOK {
		return nil
	}
	wasActive := fromStatus != enum.TicketStatusDone
	nowActive := toStatus != enum.TicketStatusDone
	if wasActive == nowActive {
		return nil // done→done or active→active cannot flip a link's edge
	}
	waiting, err := a.repo.Blocking(ctx, t.ID())
	if err != nil {
		a.log.Warn("board: could not read waiting tickets for a status change", "ticket", t.ID(), "err", err)
		return nil
	}
	var changed []string
	for _, ref := range waiting {
		w, err := a.repo.GetTicket(ctx, ref.ID)
		if err != nil {
			continue // the waiting ticket was deleted mid-flight
		}
		blockers, err := a.repo.Blockers(ctx, w.ID())
		if err != nil {
			a.log.Warn("board: could not read blockers for a status change", "ticket", w.ID(), "err", err)
			continue
		}
		// Recompute both sides of the flip: t's edge counted as active before
		// iff its old status was not done, and counts now iff the new one is
		// not done. Every other blocker keeps its live status on both sides.
		was, now := w.Blocked(), w.Blocked()
		for _, b := range blockers {
			if b.ID == t.ID() {
				was = was || wasActive
				now = now || nowActive
			} else if aggregate.BlockerActive(b) {
				was, now = true, true
			}
		}
		if was == now {
			continue
		}
		var act entity.TicketActivity
		if now {
			act = w.NoteAutoBlock(by, blockerRefOf(t), a.now())
		} else {
			act = w.NoteAutoUnblock(by, blockerRefOf(t), a.now())
		}
		if err := a.repo.SaveTicket(ctx, w, []entity.TicketActivity{act}); err != nil {
			a.log.Warn("board: could not record a block flip", "ticket", w.ID(), "err", err)
			continue
		}
		// Closing a blocker is as silent here as on its own ticket: the block
		// lifts and the timeline says so, and when to pick the waiting ticket
		// up is the owner's call. Only a reopened blocker is news, and only to
		// a ticket that is still open.
		if !toStatus.Terminal() && !w.Status().Terminal() {
			a.queueWake(ctx, w, by, activityLines(w, []entity.TicketActivity{act}, nil))
		}
		changed = append(changed, w.ID())
	}
	return changed
}

// blockerRefOf renders a stored ticket as a resolved link endpoint.
func blockerRefOf(t *aggregate.Ticket) aggregate.BlockerRef {
	return aggregate.BlockerRef{ID: t.ID(), Number: t.Number(), Title: t.Title(), Status: t.Status(), ProjectID: t.ProjectID()}
}

// newAgentRoute resolves the runtime a "new" assignee spawns on, before the
// ticket mutates: a calling thread inherits its own room's runtime, the
// owner takes the live models.threads route — which may name a fusion the
// spawned room's first send resolves. Either shape is valid — an agent, a
// provider with a model, or a fusion; the agent wins when both exist, as it
// does in control.Spawn. A thread actor inherits only its room's runtime:
// a fusion is a pairing choice, not part of runtime inheritance, so the
// room's FusionID is deliberately not copied.
func (a *App) newAgentRoute(ctx context.Context, by valueobject.BoardActor) (ThreadRoute, error) {
	if a.spawner == nil {
		return ThreadRoute{}, apperror.New(503, "new-agent assignment is unavailable", nil)
	}
	var route ThreadRoute
	switch by.Kind {
	case valueobject.BoardActorKindThread:
		info, err := a.convs.Info(ctx, by.ID)
		if err != nil {
			return ThreadRoute{}, err
		}
		route = ThreadRoute{Agent: info.AgentID, Provider: info.ProviderID, Model: info.ModelID}
		if effort := enum.Effort(info.Effort); !effort.IsUnset() {
			route.Effort = effort
		}
	case valueobject.BoardActorKindOwner:
		if a.threadRoute == nil {
			return ThreadRoute{}, apperror.New(409, "assign a default thread model in Settings → Models before assigning to a new agent", nil)
		}
		var err error
		route, err = a.threadRoute()
		if err != nil {
			return ThreadRoute{}, err
		}
	default:
		return ThreadRoute{}, apperror.New(400, "new-agent assignment needs an owner or thread actor", nil)
	}
	if route.Agent == "" && route.Fusion == "" && (route.Provider == "" || route.Model == "") {
		if by.IsOwner() {
			return ThreadRoute{}, apperror.New(409, "assign a default thread model in Settings → Models before assigning to a new agent", nil)
		}
		return ThreadRoute{}, apperror.New(409, "this thread has no runtime a new agent can inherit", nil)
	}
	return route, nil
}

// assignNewAgent finishes a "new" assignee: the spawn runs outside the board
// lock — it can take a while — then the spawned room's label becomes the
// assignee as its own committed mutation. A failure after the ticket's own
// mutation landed is reported on the view, not as an error: the ticket
// changed either way.
func (a *App) assignNewAgent(ctx context.Context, projectID string, by valueobject.BoardActor, t *aggregate.Ticket, route ThreadRoute) (TicketView, error) {
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "You have been assigned ticket %s: %s\n\n", t.Ref(), t.Title())
	if body := strings.TrimSpace(t.Body()); body != "" {
		prompt.WriteString(body)
		prompt.WriteString("\n\n")
	}
	prompt.WriteString("Read the ticket with the board get tool before starting: its current fields, comments, and attachments are the work direction. Record your progress and evidence there with the board tools.")
	title := "Board " + t.Ref() + ": " + strings.Join(strings.Fields(t.Title()), " ")
	if utf8.RuneCountInString(title) > 90 {
		title = string([]rune(title)[:89]) + "…"
	}
	spawned, err := a.spawner.SpawnThread(ctx, ThreadSpawn{
		Prompt: prompt.String(), Title: title, Project: projectID,
		Agent: route.Agent, Provider: route.Provider, Model: route.Model, Effort: route.Effort,
		Fusion:   route.Fusion,
		Dispatch: valueobject.NewBoardDispatch(t.ID(), t.Ref(), t.Title(), projectID, by),
	})
	if err != nil {
		return a.newAgentFailed(ctx, t, err), nil
	}
	// The assignment is its own committed mutation under a fresh lock: the
	// ticket is re-read — another room may have changed it while the spawn
	// ran — then the domain patch rule, save, watch, and wake run exactly
	// as an update's assignee change does.
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	current, err := a.resolveTicket(ctx, projectID, t.Ref())
	if err != nil {
		return a.newAgentFailed(ctx, t, err), nil
	}
	assignee := valueobject.ThreadActor(spawned.ID, spawned.Label, spawned.Title)
	acts, err := current.Apply(aggregate.TicketPatch{Assignee: &assignee}, by, a.now())
	if err != nil {
		return a.newAgentFailed(ctx, t, err), nil
	}
	if len(acts) > 0 {
		if err := a.repo.SaveTicket(ctx, current, acts); err != nil {
			return a.newAgentFailed(ctx, t, storedTicketError(err)), nil
		}
		committed = true
	}
	if err := a.repo.Watch(ctx, current.ID(), spawned.ID, a.now()); err != nil {
		return a.newAgentFailed(ctx, t, err), nil
	}
	committed = true
	ticketID = current.ID()
	if len(acts) > 0 {
		a.queueWake(ctx, current, by, activityLines(current, acts, nil))
	}
	return a.view(ctx, current)
}

// newAgentFailed renders the ticket as it stands with the assignment
// failure attached: the public message only — internal causes stay in the
// log contract, never on the wire. Links are best-effort here: the failure
// view must render even when they cannot be read.
func (a *App) newAgentFailed(ctx context.Context, t *aggregate.Ticket, err error) TicketView {
	view, viewErr := a.view(ctx, t)
	if viewErr != nil {
		a.log.Warn("board: could not resolve links for a failed assignment", "ticket", t.ID(), "err", viewErr)
		view = ticketView(t, ticketLinks{})
	}
	view.NewAgentError = "the ticket changed, but the new agent could not be assigned: " + apperror.As(err).Error()
	return view
}

// updateRule is the patch contract every refused update repeats, so the
// error itself teaches it: omission leaves a field alone, an empty value is
// refused, and only clear erases.
const updateRule = "omit fields you are not changing: an empty value is refused, and a field is erased only by naming it in clear (body, labels)"

// UpdateInput mirrors TicketPatch with delivery-level strings. Nil means no
// change; an empty string is refused rather than read as a clear — "none"
// unassigns, and Clear names the fields to erase (body, labels).
type UpdateInput struct {
	Title         *string   `json:"title"`
	Body          *string   `json:"body"`
	Kind          *string   `json:"kind"`
	Status        *string   `json:"status"`
	Priority      *string   `json:"priority"`
	Labels        *[]string `json:"labels"`
	Assignee      *string   `json:"assignee"`
	Blocked       *bool     `json:"blocked"`
	BlockedReason *string   `json:"blockedReason"`
	// BlockedBy, when present, replaces the whole blocked-by set — refs
	// (#12, 12, or a ticket id); an empty array clears every link.
	BlockedBy *[]string `json:"blockedBy"`
	Clear     []string  `json:"clear"`
}

// Update edits a ticket's fields through the domain patch rule.
func (a *App) Update(ctx context.Context, projectID string, by valueobject.BoardActor, ref string, in UpdateInput) (TicketView, error) {
	patch := aggregate.TicketPatch{Title: in.Title, Body: in.Body, Labels: in.Labels, Blocked: in.Blocked, BlockedReason: in.BlockedReason}
	for _, name := range in.Clear {
		switch strings.TrimSpace(name) {
		case "body":
			patch.ClearBody = true
		case "labels":
			patch.ClearLabels = true
		default:
			return TicketView{}, apperror.New(400, "clear must name fields to erase: \"body\" or \"labels\" — "+updateRule, nil)
		}
	}
	if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return TicketView{}, apperror.New(400, "title cannot be empty — "+updateRule, nil)
	}
	if in.Body != nil && *in.Body == "" {
		return TicketView{}, apperror.New(400, "body cannot be empty — "+updateRule, nil)
	}
	if in.Labels != nil && len(*in.Labels) == 0 {
		return TicketView{}, apperror.New(400, "labels cannot be empty — "+updateRule, nil)
	}
	if in.BlockedReason != nil && strings.TrimSpace(*in.BlockedReason) == "" {
		return TicketView{}, apperror.New(400, "blockedReason cannot be empty — "+updateRule, nil)
	}
	if in.Kind != nil {
		if *in.Kind == "" {
			return TicketView{}, apperror.New(400, "kind must be one of feature, bug, task — "+updateRule, nil)
		}
		kind, err := parseKind(*in.Kind)
		if err != nil {
			return TicketView{}, err
		}
		patch.Kind = &kind
	}
	if in.Status != nil {
		if *in.Status == "" {
			return TicketView{}, apperror.New(400, "status must be one of backlog, todo, in_progress, review, done, canceled — "+updateRule, nil)
		}
		status, err := parseStatus(*in.Status)
		if err != nil {
			return TicketView{}, err
		}
		patch.Status = &status
	}
	if in.Priority != nil {
		if *in.Priority == "" {
			return TicketView{}, apperror.New(400, "priority must be one of low, medium, high, urgent — "+updateRule, nil)
		}
		priority, err := parsePriority(*in.Priority)
		if err != nil {
			return TicketView{}, err
		}
		patch.Priority = &priority
	}
	if in.Assignee != nil && strings.TrimSpace(*in.Assignee) == "" {
		return TicketView{}, apperror.New(400, "assignee cannot be empty: use \"none\" to unassign — "+updateRule, nil)
	}
	// "new" is a sentinel, never a stored assignee: resolved before the
	// mutation, applied to the ticket's other fields as usual, then the
	// spawned room's label lands as the assignee in a second mutation.
	newAgent := in.Assignee != nil && strings.TrimSpace(*in.Assignee) == "new"
	var route ThreadRoute
	watchAssignee := false
	if newAgent {
		var err error
		route, err = a.newAgentRoute(ctx, by)
		if err != nil {
			return TicketView{}, err
		}
	} else if in.Assignee != nil && strings.TrimSpace(*in.Assignee) != "" {
		assignee, err := a.resolveAssignee(ctx, projectID, *in.Assignee)
		if err != nil {
			return TicketView{}, err
		}
		patch.Assignee = &assignee
		watchAssignee = assignee.Kind == valueobject.BoardActorKindThread && assignee.ID != ""
	}
	// blockedBy resolves before the lock like assignee does; the diff,
	// validation, and cycle check run inside it against the stored links.
	var blockers []aggregate.BlockerRef
	if in.BlockedBy != nil {
		var err error
		blockers, err = a.resolveBlockers(ctx, projectID, *in.BlockedBy)
		if err != nil {
			return TicketView{}, err
		}
	}

	var t *aggregate.Ticket
	var acts []entity.TicketActivity
	var extraChanged []string
	err := func() error {
		a.mu.Lock()
		committed := false
		ticketID := ""
		defer func() {
			a.mu.Unlock()
			if committed {
				a.changed(projectID, ticketID)
				for _, id := range extraChanged {
					a.changed(projectID, id)
				}
			}
		}()
		var err error
		t, err = a.resolveTicket(ctx, projectID, ref)
		if err != nil {
			return err
		}
		acts, err = t.Apply(patch, by, a.now())
		if err != nil {
			return ruleError(err)
		}
		// A blockedBy patch is a replacement set: only NEW edges are
		// validated (an existing link to a finished ticket may be kept),
		// each added edge must not close a cycle, and every added or
		// removed edge gets one timeline line.
		var linkIDs []string
		var linkActs []entity.TicketActivity
		if in.BlockedBy != nil {
			current, err := a.repo.Blockers(ctx, t.ID())
			if err != nil {
				return err
			}
			desired := make(map[string]bool, len(blockers))
			for _, b := range blockers {
				desired[b.ID] = true
			}
			stored := make(map[string]bool, len(current))
			for _, b := range current {
				stored[b.ID] = true
			}
			for _, b := range blockers {
				if stored[b.ID] {
					continue
				}
				if err := t.ValidateBlocker(b); err != nil {
					return ruleError(err)
				}
				if err := a.checkBlockerCycle(ctx, t, b); err != nil {
					return err
				}
				linkActs = append(linkActs, t.NoteLinkChange(by, b, true, a.now()))
			}
			for _, b := range current {
				if !desired[b.ID] {
					linkActs = append(linkActs, t.NoteLinkChange(by, b, false, a.now()))
				}
			}
			linkIDs = make([]string, 0, len(blockers))
			for _, b := range blockers {
				linkIDs = append(linkIDs, b.ID)
			}
		}
		// A patch that changes nothing is refused before any write or watch:
		// it is almost always a caller that meant to send a field and did
		// not. assignee "new" is exempt — the spawn it triggers is the change.
		if len(acts) == 0 && len(linkActs) == 0 && !newAgent {
			return apperror.NewCoded(400, "board_noop", "the update changes nothing — "+updateRule, nil)
		}
		if len(acts) > 0 || len(linkActs) > 0 {
			if err := a.repo.SaveTicketBlockers(ctx, t, append(acts, linkActs...), linkIDs, by, a.now()); err != nil {
				return storedTicketError(err)
			}
			committed = true
		}
		if watchAssignee {
			if err := a.repo.Watch(ctx, t.ID(), patch.Assignee.ID, a.now()); err != nil {
				return err
			}
			committed = true
		}
		ticketID = t.ID()
		allActs := append(acts, linkActs...)
		if len(allActs) > 0 {
			a.queueWake(ctx, t, by, activityLines(t, allActs, nil))
		}
		// A status move re-activates or completes this ticket's edges:
		// every ticket waiting on it recomputes its effective block.
		for _, act := range acts {
			if act.Kind == enum.TicketActivityStatus && act.Field == "status" {
				extraChanged = append(extraChanged, a.refreshWaiting(ctx, t, act.From, act.To, by)...)
				break
			}
		}
		return nil
	}()
	if err != nil {
		return TicketView{}, err
	}
	a.reindex(ctx, t.ID())
	if !newAgent {
		return a.view(ctx, t)
	}
	return a.assignNewAgent(ctx, projectID, by, t, route)
}

// FileInput is one attachment in a comment call.
type FileInput struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"`
}

// CommentInput is a board comment call.
type CommentInput struct {
	Body  string      `json:"body"`
	Files []FileInput `json:"files"`
}

// Comment adds a comment, saving its evidence files first and removing them
// again when the comment never commits.
func (a *App) Comment(ctx context.Context, projectID string, by valueobject.BoardActor, ref string, in CommentInput) (CommentView, error) {
	inputFiles, err := checkFiles(in.Files)
	if err != nil {
		return CommentView{}, err
	}

	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return CommentView{}, err
	}
	if t.Archived() {
		return CommentView{}, apperror.New(409, "restore the ticket before commenting on it", nil)
	}
	files, saved, err := a.saveFiles(ctx, inputFiles)
	if err != nil {
		return CommentView{}, err
	}
	fail := func(err error) (CommentView, error) {
		a.deleteFiles(ctx, saved)
		return CommentView{}, err
	}
	comment, err := entity.NewTicketComment("", t.ID(), by, in.Body, files, a.now())
	if err != nil {
		return fail(ruleError(err))
	}
	act := t.NoteComment(by, a.now())
	if err := a.repo.AddComment(ctx, t, comment, act); err != nil {
		return fail(storedTicketError(err))
	}
	committed = true
	ticketID = t.ID()
	a.queueWake(ctx, t, by, activityLines(t, []entity.TicketActivity{act}, comment))
	return commentView(*comment), nil
}

// ownComment resolves the ticket and loads the comment an owner mutation
// targets, applying the shared refusals: non-owner actors, archived tickets,
// and comments the owner did not write all fail before any write. The
// returned comment is the stored row, seq included.
func (a *App) ownComment(ctx context.Context, projectID string, by valueobject.BoardActor, ref, commentID string) (*aggregate.Ticket, *entity.TicketComment, error) {
	if !by.IsOwner() {
		return nil, nil, apperror.New(403, "only the owner can change their own comments", nil)
	}
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return nil, nil, err
	}
	if t.Archived() {
		return nil, nil, apperror.New(409, "restore the ticket before changing comments", nil)
	}
	comment, err := a.repo.GetComment(ctx, t.ID(), commentID)
	if err != nil {
		return nil, nil, storedCommentError(err)
	}
	if !comment.Author().IsOwner() {
		return nil, nil, apperror.New(403, "only the owner can change their own comments", nil)
	}
	return t, comment, nil
}

// EditComment rewrites an owner comment's body. The write keeps the
// comment's id, author, attachments, and seq; it emits the targeted
// comment change and re-indexes the ticket but adds no activity, wake, or
// ticket touch.
func (a *App) EditComment(ctx context.Context, projectID string, by valueobject.BoardActor, ref, commentID, body string) (CommentView, error) {
	a.mu.Lock()
	committed := false
	ticketID := ""
	var change CommentChange
	defer func() {
		a.mu.Unlock()
		if committed {
			a.commentChanged(projectID, ticketID, change)
		}
	}()
	t, comment, err := a.ownComment(ctx, projectID, by, ref, commentID)
	if err != nil {
		return CommentView{}, err
	}
	if err := comment.EditBody(body); err != nil {
		return CommentView{}, ruleError(err)
	}
	if err := a.repo.SaveComment(ctx, comment); err != nil {
		return CommentView{}, storedCommentError(err)
	}
	committed = true
	ticketID = t.ID()
	change = CommentChange{ID: comment.ID(), Deleted: false}
	a.reindex(ctx, ticketID)
	return commentView(*comment), nil
}

// DeleteComment removes an owner comment and the files it carried. The
// stored files go only after the row is gone; like EditComment it emits
// the targeted comment change and re-indexes without activity or wake.
func (a *App) DeleteComment(ctx context.Context, projectID string, by valueobject.BoardActor, ref, commentID string) error {
	a.mu.Lock()
	committed := false
	ticketID := ""
	var change CommentChange
	defer func() {
		a.mu.Unlock()
		if committed {
			a.commentChanged(projectID, ticketID, change)
		}
	}()
	t, comment, err := a.ownComment(ctx, projectID, by, ref, commentID)
	if err != nil {
		return err
	}
	var fileIDs []string
	for _, f := range comment.Files() {
		fileIDs = append(fileIDs, f.ID)
	}
	if err := a.repo.DeleteComment(ctx, t.ID(), commentID); err != nil {
		return storedCommentError(err)
	}
	a.deleteFiles(ctx, fileIDs)
	committed = true
	ticketID = t.ID()
	change = CommentChange{ID: comment.ID(), Deleted: true}
	a.reindex(ctx, ticketID)
	return nil
}

// GetComment reads one stored comment inside the resolved ticket. Reads
// carry no owner restriction and archived tickets still answer — the same
// visibility the ticket detail page has. A missing or wrong-ticket comment
// is the shared 404.
func (a *App) GetComment(ctx context.Context, projectID, ref, commentID string) (CommentView, error) {
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return CommentView{}, err
	}
	comment, err := a.repo.GetComment(ctx, t.ID(), commentID)
	if err != nil {
		return CommentView{}, storedCommentError(err)
	}
	view := commentView(*comment)
	a.markActorsRemoved(ctx, []*ActorView{&view.Author})
	return view, nil
}

// ActorStatus answers the same room-existence question the detail views
// mark `removed` with, for the ids a client asks about directly: a
// revalidation of actors on rows it loaded earlier. The map holds only the
// ids whose existence was determined — true when the room is gone, false
// when it is still stored — so a failed lookup leaves the caller's
// previous answer in place rather than inventing one. Conversation I/O,
// no board state, so no lock is taken.
func (a *App) ActorStatus(ctx context.Context, projectID string, ids []string) (map[string]bool, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		exists, err := a.convs.Exists(ctx, id)
		if err != nil {
			a.log.Warn("board: could not check an actor's room", "room", id, "err", err)
			continue
		}
		out[id] = !exists
	}
	return out, nil
}

// checkFiles bounds and types incoming attachments before anything is
// stored — the rule every attach path (create, attach, comment) shares.
func checkFiles(in []FileInput) ([]FileInput, error) {
	out := make([]FileInput, len(in))
	copy(out, in)
	for i := range out {
		if len(out[i].Data) > entity.MaxTicketFileBytes {
			return nil, apperror.New(413, "each file is at most 25 MiB", nil)
		}
		out[i].MediaType = strings.TrimSpace(out[i].MediaType)
		if out[i].MediaType == "" {
			out[i].MediaType = http.DetectContentType(out[i].Data)
		}
		if _, _, err := mime.ParseMediaType(out[i].MediaType); err != nil {
			return nil, apperror.New(400, "file media type must be a valid MIME type", nil)
		}
	}
	return out, nil
}

// saveFiles stores checked attachments and answers their records plus the
// stored ids, so a caller whose change does not commit can remove them. A
// failed save removes the ones before it.
func (a *App) saveFiles(ctx context.Context, in []FileInput) ([]entity.TicketFile, []string, error) {
	files := make([]entity.TicketFile, 0, len(in))
	saved := make([]string, 0, len(in))
	for _, f := range in {
		id, attachment, err := a.files.Save(ctx, f.Name, f.MediaType, f.Data)
		if err != nil {
			a.deleteFiles(ctx, saved)
			return nil, nil, err
		}
		saved = append(saved, id)
		files = append(files, entity.TicketFile{ID: id, Name: f.Name, MediaType: f.MediaType, SHA256: attachment.SHA256(), Size: int64(len(f.Data))})
	}
	return files, saved, nil
}

// Attach adds files to a ticket's description. The bytes are stored first
// and removed again when the change never commits.
func (a *App) Attach(ctx context.Context, projectID string, by valueobject.BoardActor, ref string, in []FileInput) (TicketView, error) {
	inputFiles, err := checkFiles(in)
	if err != nil {
		return TicketView{}, err
	}
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return TicketView{}, err
	}
	files, saved, err := a.saveFiles(ctx, inputFiles)
	if err != nil {
		return TicketView{}, err
	}
	fail := func(err error) (TicketView, error) {
		a.deleteFiles(ctx, saved)
		return TicketView{}, err
	}
	act, err := t.Attach(files, by, a.now())
	if err != nil {
		return fail(ruleError(err))
	}
	if err := a.repo.SaveTicket(ctx, t, []entity.TicketActivity{act}); err != nil {
		return fail(storedTicketError(err))
	}
	committed = true
	ticketID = t.ID()
	a.queueWake(ctx, t, by, activityLines(t, []entity.TicketActivity{act}, nil))
	return a.view(ctx, t)
}

// Detach removes one file from a ticket's description; its bytes go only
// after the change commits.
func (a *App) Detach(ctx context.Context, projectID string, by valueobject.BoardActor, ref, fileID string) (TicketView, error) {
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return TicketView{}, err
	}
	removed, act, err := t.Detach(fileID, by, a.now())
	if errors.Is(err, aggregate.ErrTicketNotFound) {
		return TicketView{}, apperror.New(404, "file not found", err)
	}
	if err != nil {
		return TicketView{}, ruleError(err)
	}
	if err := a.repo.SaveTicket(ctx, t, []entity.TicketActivity{act}); err != nil {
		return TicketView{}, storedTicketError(err)
	}
	a.deleteFiles(ctx, []string{removed.ID})
	committed = true
	ticketID = t.ID()
	a.queueWake(ctx, t, by, activityLines(t, []entity.TicketActivity{act}, nil))
	return a.view(ctx, t)
}

// Archive archives one live ticket. Archiving an archived ticket is a no-op.
func (a *App) Archive(ctx context.Context, projectID string, by valueobject.BoardActor, ref string) (TicketView, error) {
	return a.archive(ctx, projectID, by, ref, true)
}

// Restore restores one archived ticket. Restoring a live ticket is a no-op.
func (a *App) Restore(ctx context.Context, projectID string, by valueobject.BoardActor, ref string) (TicketView, error) {
	return a.archive(ctx, projectID, by, ref, false)
}

func (a *App) archive(ctx context.Context, projectID string, by valueobject.BoardActor, ref string, archive bool) (TicketView, error) {
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return TicketView{}, err
	}
	var act entity.TicketActivity
	var changed bool
	if archive {
		act, changed = t.Archive(by, a.now())
	} else {
		act, changed = t.Restore(by, a.now())
	}
	if !changed {
		return a.view(ctx, t)
	}
	if err := a.repo.SaveTicket(ctx, t, []entity.TicketActivity{act}); err != nil {
		return TicketView{}, storedTicketError(err)
	}
	committed = true
	ticketID = t.ID()
	a.queueWake(ctx, t, by, activityLines(t, []entity.TicketActivity{act}, nil))
	if archive {
		a.dropIndex(ctx, ticketID)
	} else {
		a.reindex(ctx, ticketID)
	}
	return a.view(ctx, t)
}

// Delete removes a ticket, its timeline and watches, and every stored file
// its comments referenced.
func (a *App) Delete(ctx context.Context, projectID string, by valueobject.BoardActor, ref string) error {
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return err
	}
	watchers, err := a.repo.Watchers(ctx, t.ID())
	if err != nil {
		return err
	}
	fileIDs, err := a.repo.DeleteTicket(ctx, t.ID())
	if err != nil {
		return storedTicketError(err)
	}
	a.deleteFiles(ctx, fileIDs)
	committed = true
	ticketID = t.ID()
	a.dropIndex(ctx, ticketID)
	a.queueWakeTargets(ctx, t, by, []string{deleteLine(t, by)}, watchers)
	return nil
}

// Watch adds convID as a watcher of a ticket in its own project.
func (a *App) Watch(ctx context.Context, projectID, convID, ref string) error {
	return a.watch(ctx, projectID, convID, ref, true)
}

// Unwatch removes convID's watch. Removing a missing watch is a no-op.
func (a *App) Unwatch(ctx context.Context, projectID, convID, ref string) error {
	return a.watch(ctx, projectID, convID, ref, false)
}

func (a *App) watch(ctx context.Context, projectID, convID, ref string, watch bool) error {
	// A stale watch must be removable even if the thread left the project.
	if watch {
		info, err := a.convs.Info(ctx, convID)
		if err != nil {
			return err
		}
		if info.ProjectID != projectID {
			return apperror.New(409, "the watching thread is not in this project", nil)
		}
	}
	a.mu.Lock()
	committed := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, ticketID)
		}
	}()
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return err
	}
	if watch {
		err = a.repo.Watch(ctx, t.ID(), convID, a.now())
	} else {
		err = a.repo.Unwatch(ctx, t.ID(), convID)
	}
	if err != nil {
		return err
	}
	committed = true
	ticketID = t.ID()
	if !watch {
		// The watch is gone: its ticket's queued wake lines must not reach
		// the thread. Other tickets' entries in the same batch stay.
		a.dropWakeEntries(convID, t.ID())
	}
	return nil
}

// File reads one attachment only after proving it belongs to the requested
// ticket — its description or one of its comments.
func (a *App) File(ctx context.Context, projectID, ref, fileID string) ([]byte, string, string, error) {
	t, err := a.resolveTicket(ctx, projectID, ref)
	if err != nil {
		return nil, "", "", err
	}
	var found *entity.TicketFile
	if i := slices.IndexFunc(t.Files(), func(f entity.TicketFile) bool { return f.ID == fileID }); i >= 0 {
		file := t.Files()[i]
		found = &file
	} else {
		comments, _, err := a.repo.Comments(ctx, t.ID(), 0, 0)
		if err != nil {
			return nil, "", "", err
		}
		for i := range comments {
			if j := slices.IndexFunc(comments[i].Files(), func(f entity.TicketFile) bool { return f.ID == fileID }); j >= 0 {
				file := comments[i].Files()[j]
				found = &file
				break
			}
		}
	}
	if found == nil {
		return nil, "", "", apperror.New(404, "file not found", nil)
	}
	data, mediaType, err := a.files.Read(ctx, fileID)
	if err != nil {
		if apperror.As(err).StatusCode() == 404 {
			return nil, "", "", apperror.New(404, "file not found", err)
		}
		return nil, "", "", err
	}
	if mediaType == "" {
		mediaType = found.MediaType
	}
	return data, mediaType, found.Name, nil
}

// ProjectDeleted marks a recoverably deleted project's board unavailable
// without purging it.
func (a *App) ProjectDeleted(ctx context.Context, projectID string) error {
	a.mu.Lock()
	committed := false
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, "")
		}
	}()
	if err := a.repo.MarkProjectDeleted(ctx, projectID, a.now()); err != nil {
		return err
	}
	committed = true
	return nil
}

// ProjectRestored makes a restored project's board available again.
func (a *App) ProjectRestored(ctx context.Context, projectID string) error {
	a.mu.Lock()
	committed := false
	defer func() {
		a.mu.Unlock()
		if committed {
			a.changed(projectID, "")
		}
	}()
	if err := a.repo.RestoreProject(ctx, projectID); err != nil {
		return err
	}
	committed = true
	return nil
}

// PurgeDeletedProjects permanently removes boards whose projects have been
// deleted for at least olderThan, including their stored files.
func (a *App) PurgeDeletedProjects(ctx context.Context, olderThan time.Duration) error {
	before := a.now().Add(-olderThan)
	a.mu.Lock()
	fileIDs, err := a.repo.PurgeDeletedProjects(ctx, before)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	a.deleteFiles(ctx, fileIDs)
	a.mu.Unlock()
	return nil
}

// ForgetThread drops every watch of a deleted thread and clears its assignee
// claim on tickets that are not terminal. done and canceled keep their
// assignment as history. Statuses, activity, and reporter snapshots are
// never rewritten: an in-progress ticket stays in progress, just unclaimed.
func (a *App) ForgetThread(ctx context.Context, convID string) error {
	type hit struct{ projectID, ticketID string }
	var hits []hit
	err := func() error {
		a.mu.Lock()
		defer a.mu.Unlock()
		ticketIDs, err := a.repo.Watching(ctx, convID)
		if err != nil {
			return err
		}
		for _, ticketID := range ticketIDs {
			if t, err := a.repo.GetTicket(ctx, ticketID); err == nil {
				hits = append(hits, hit{projectID: t.ProjectID(), ticketID: ticketID})
			}
		}
		statuses := make([]enum.TicketStatus, 0, len(enum.TicketStatuses()))
		for _, status := range enum.TicketStatuses() {
			if !status.Terminal() {
				statuses = append(statuses, status)
			}
		}
		cleared, err := a.repo.ForgetConversation(ctx, convID, statuses)
		if err != nil {
			return err
		}
		for _, loc := range cleared {
			hits = append(hits, hit{projectID: loc.ProjectID, ticketID: loc.TicketID})
		}
		return nil
	}()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.ticketID] {
			continue
		}
		seen[h.ticketID] = true
		a.changed(h.projectID, h.ticketID)
	}
	return nil
}

func (a *App) deleteFiles(ctx context.Context, ids []string) {
	ctx = context.WithoutCancel(ctx)
	for _, id := range ids {
		if err := a.files.Delete(ctx, id); err != nil {
			a.log.Warn("board: could not delete a ticket file", "file", id, "err", err)
		}
	}
}

// queueWake reads the current watchers after a committed mutation and queues
// lines for the domain-selected targets.
func (a *App) queueWake(ctx context.Context, t *aggregate.Ticket, by valueobject.BoardActor, lines []string) {
	if len(lines) == 0 {
		return
	}
	watchers, err := a.repo.Watchers(context.WithoutCancel(ctx), t.ID())
	if err != nil {
		a.log.Warn("board: could not read watchers for a wake", "ticket", t.ID(), "err", err)
		return
	}
	a.queueWakeTargets(ctx, t, by, lines, watchers)
}

func (a *App) queueWakeTargets(ctx context.Context, t *aggregate.Ticket, by valueobject.BoardActor, lines []string, watchers []string) {
	if a.waker == nil || len(lines) == 0 {
		return
	}
	for _, target := range t.WakeTargets(watchers, by) {
		a.addWakeEntry(target, t.ID(), t.Ref(), a.wakeLines(ctx, t, target, lines))
	}
}

// wakeLines applies ADR-0021 point 5 to one wake: a ticket whose project
// keeps model calls on this machine reaches only rooms under the same rule
// with its content; anywhere else the notice stays and the content goes.
// State that cannot be read is treated as under the rule — the wake keeps
// its notice rather than risk the content.
func (a *App) wakeLines(ctx context.Context, t *aggregate.Ticket, convID string, lines []string) []string {
	withheld := func(why string, err error) []string {
		a.log.Warn("board: wake content withheld from a room outside the local-models rule", "thread", convID, "ticket", t.ID(), "why", why, "err", err)
		return []string{fmt.Sprintf("%s changed — its details stay in a project that uses local models only", t.Ref())}
	}
	ticketOn, err := a.projectOn(ctx, t.ProjectID())
	if err != nil {
		return withheld("ticket project unreadable", err)
	}
	if !ticketOn {
		return lines
	}
	info, err := a.convs.Info(ctx, convID)
	if err != nil {
		return withheld("waking room unreadable", err)
	}
	roomOn, err := a.projectOn(ctx, info.ProjectID)
	if err != nil {
		return withheld("room project unreadable", err)
	}
	if !roomOn {
		return withheld("room outside the rule", nil)
	}
	return lines
}

// projectOn reports whether the project's local-models switch is on. A nil
// projects dependency means the feature is not wired — no project can be
// under the rule.
func (a *App) projectOn(ctx context.Context, projectID string) (bool, error) {
	if a.projects == nil || projectID == "" {
		return false, nil
	}
	p, err := a.projects.Get(ctx, projectID)
	if err != nil {
		return false, err
	}
	return p.LocalModelsOnly(), nil
}

func (a *App) addWakeEntry(convID, ticketID, ref string, lines []string) {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	if a.closed {
		return
	}
	batch := a.pending[convID]
	if batch == nil {
		batch = &wakeBatch{}
		a.pending[convID] = batch
	}
	batch.entries = append(batch.entries, wakeEntry{ticketID: ticketID, ref: ref, lines: slices.Clone(lines)})
	if batch.timer == nil {
		// The callback is bound to this batch: Timer.Stop cannot recall a
		// callback that already started, so a stale fire must not detach a
		// fresh batch queued after this one was dropped.
		batch.timer = time.AfterFunc(a.wakeDelay, func() { a.flushWake(convID, batch) })
	}
}

// dropWakeEntries removes convID's queued entries for ticketID after its
// unwatch commits. Entries for other tickets — including another project's
// ticket wearing the same ref — keep their place and order. A batch emptied
// this way stops its timer and leaves pending. A batch flushWake already
// detached is in delivery and cannot be retracted.
func (a *App) dropWakeEntries(convID, ticketID string) {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	batch := a.pending[convID]
	if batch == nil {
		return
	}
	entries := batch.entries[:0]
	for _, e := range batch.entries {
		if e.ticketID != ticketID {
			entries = append(entries, e)
		}
	}
	batch.entries = entries
	if len(batch.entries) == 0 {
		batch.timer.Stop()
		delete(a.pending, convID)
	}
}

// flushWake delivers convID's pending batch, but only the batch the caller
// names: a timer callback bound to a batch that unwatch already dropped must
// not detach the fresh batch a later watch queued under the same thread.
func (a *App) flushWake(convID string, expected *wakeBatch) {
	a.wakeMu.Lock()
	batch := a.pending[convID]
	if batch != expected {
		a.wakeMu.Unlock()
		return
	}
	delete(a.pending, convID)
	a.wakeMu.Unlock()
	if batch == nil || len(batch.entries) == 0 || a.waker == nil {
		return
	}
	// A burst is capped: the first lines in arrival order, one count of what
	// did not fit, and the pointer to the board stays last. Entries keep
	// their queue order, so flattening them reproduces the arrival order the
	// cap reads.
	var lines []string
	var refs []string
	seen := map[string]bool{}
	for _, e := range batch.entries {
		lines = append(lines, e.lines...)
		if !seen[e.ref] {
			seen[e.ref] = true
			refs = append(refs, e.ref)
		}
	}
	more := 0
	if len(lines) > wakeLineCap {
		more = len(lines) - wakeLineCap
		lines = lines[:wakeLineCap]
	}
	var text strings.Builder
	text.WriteString("Board: tickets you watch changed.\n")
	text.WriteString(strings.Join(lines, "\n"))
	if more > 0 {
		fmt.Fprintf(&text, "\n…and %d more tickets changed.", more)
	}
	text.WriteString("\nRead a ticket with the board get tool before acting on it.")
	outcome, err := a.waker.Wake(context.Background(), convID, text.String())
	if err != nil {
		if apperror.As(err).StatusCode() == 404 {
			if err := a.ForgetThread(context.Background(), convID); err != nil {
				a.log.Warn("board: could not forget a missing waking thread", "thread", convID, "err", err)
			}
			return
		}
		a.log.Warn("board: could not wake a thread", "thread", convID, "err", err)
		return
	}
	a.log.Info("board: wake delivered", "thread", convID, "delivery", outcome.Delivery, "reason", outcome.Reason, "tickets", refs)
}

func activityLines(t *aggregate.Ticket, acts []entity.TicketActivity, comment *entity.TicketComment) []string {
	blockedState := false
	for _, act := range acts {
		// A change that closes the ticket is silent as a whole, whatever else
		// it touched: done and canceled end the work, so a watching thread has
		// nothing left to act on. A reopen is news again.
		if act.Kind == enum.TicketActivityStatus && act.Field == "status" {
			if to, ok := enum.ParseTicketStatus(act.To); ok && to.Terminal() {
				return nil
			}
		}
		if act.Kind == enum.TicketActivityBlocked && act.Field == "blocked" {
			blockedState = true
		}
	}
	lines := make([]string, 0, len(acts))
	for _, act := range acts {
		// A blocked/unblocked transition that also clears or sets the reason is
		// one board event, not two lines in a wake.
		if act.Kind == enum.TicketActivityBlocked && act.Field == "blockedReason" && blockedState {
			continue
		}
		lines = append(lines, activityLine(t, act, comment))
	}
	return lines
}

func actorName(actor valueobject.BoardActor) string {
	if actor.Name != "" {
		return actor.Name
	}
	return "someone"
}

func activityLine(t *aggregate.Ticket, act entity.TicketActivity, comment *entity.TicketComment) string {
	base := fmt.Sprintf("- %s %q — %s ", t.Ref(), t.Title(), actorName(act.Actor))
	switch act.Kind {
	case enum.TicketActivityCommented:
		if comment != nil {
			line := fmt.Sprintf("%scommented: %q", base, commentExcerpt(comment.Body()))
			if n := len(comment.Files()); n > 0 {
				if n == 1 {
					line += " (+1 file)"
				} else {
					line += fmt.Sprintf(" (+%d files)", n)
				}
			}
			return line
		}
		return base + "commented"
	case enum.TicketActivityStatus, enum.TicketActivityPriority, enum.TicketActivityTicketKind:
		return fmt.Sprintf("%schanged %s from %s to %s", base, act.Field, act.From, act.To)
	case enum.TicketActivityEdited:
		if act.Field == "title" {
			return fmt.Sprintf("%srenamed it to %q", base, act.To)
		}
		return base + "edited the description"
	case enum.TicketActivityLabels:
		return base + "changed labels to " + act.To
	case enum.TicketActivityAssigned:
		to := act.To
		if to == "" {
			to = "nobody"
		}
		return base + "assigned it to " + to
	case enum.TicketActivityBlocked:
		switch act.Field {
		case "blockedBy":
			return base + "added blocker " + act.To
		case "unblockedBy":
			return base + "removed blocker " + act.From
		case "autoBlocked":
			return base + "blocked it again — " + act.To + " reopened"
		}
		if act.Field == "blockedReason" {
			if act.To != "" {
				return base + "marked it blocked: " + act.To
			}
			return base + "cleared the blocked reason"
		}
		if act.To == "true" {
			if t.BlockedReason() != "" {
				return base + "marked it blocked: " + t.BlockedReason()
			}
			return base + "marked it blocked"
		}
		return base + "unblocked it"
	case enum.TicketActivityArchived:
		return base + "archived it"
	case enum.TicketActivityRestored:
		return base + "restored it"
	case enum.TicketActivityCreated:
		return base + "created it"
	case enum.TicketActivityAttached:
		return base + "attached " + act.To
	case enum.TicketActivityDetached:
		return base + "removed the attachment " + act.From
	}
	return base + "changed it"
}

func deleteLine(t *aggregate.Ticket, by valueobject.BoardActor) string {
	return fmt.Sprintf("- %s %q — %s deleted it", t.Ref(), t.Title(), actorName(by))
}

func commentExcerpt(body string) string {
	body = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(body)
	if utf8.RuneCountInString(body) <= 300 {
		return body
	}
	runes := []rune(body)
	return string(runes[:300]) + "…"
}

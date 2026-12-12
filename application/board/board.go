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

// ThreadInfo is the slice of the conversation repository the board needs.
type ThreadInfo interface {
	Info(ctx context.Context, convID string) (drepo.ConversationInfo, error)
	List(ctx context.Context) ([]drepo.ConversationInfo, error)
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
}

// wakeLineCap bounds one wake text: a burst larger than this keeps the first
// lines in arrival order and counts the rest in one line.
const wakeLineCap = 20

type wakeBatch struct {
	lines []string
	refs  []string
	timer *time.Timer
}

// App is the board use case.
type App struct {
	repo        drepo.Board
	convs       ThreadInfo
	files       drepo.Uploads
	waker       Waker
	spawner     ThreadSpawner
	threadRoute func() (ThreadRoute, error)
	wakeDelay   time.Duration
	now         func() time.Time
	log         *slog.Logger

	mu       sync.Mutex // serializes read-modify-write mutations in this process
	onChange func(projectID, ticketID string)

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
	return &App{repo: repo, convs: convs, files: files, waker: waker, spawner: opts.Spawner, threadRoute: opts.ThreadRoute, wakeDelay: opts.WakeDelay, now: opts.Now, log: opts.Log, pending: map[string]*wakeBatch{}}
}

// OnChange sets the socket broadcast hook. It is called after every
// committed mutation; nil is allowed.
func (a *App) OnChange(fn func(projectID, ticketID string)) { a.onChange = fn }

func (a *App) changed(projectID, ticketID string) {
	if a.onChange != nil {
		a.onChange(projectID, ticketID)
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

// ActorView is a board actor as callers read it.
type ActorView struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// FileView is one comment attachment as callers read it.
type FileView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	Path      string `json:"path,omitempty"`
}

// TicketView is one ticket as callers read it.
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
	BlockedReason string     `json:"blockedReason,omitempty"`
	OwnerUnread   bool       `json:"ownerUnread"`
	Archived      bool       `json:"archived"`
	ArchivedAt    time.Time  `json:"archivedAt,omitzero"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	// NewAgentError is ephemeral operation feedback: the ticket's own
	// mutation committed but the "new" assignee's room could not be
	// spawned or assigned. It is never persisted.
	NewAgentError string `json:"newAgentError,omitempty"`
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

// ActivityView is one activity row as callers read it.
type ActivityView struct {
	Actor ActorView `json:"actor"`
	Kind  string    `json:"kind"`
	Field string    `json:"field"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	At    time.Time `json:"at"`
}

// TicketDetail is one ticket with its timeline.
type TicketDetail struct {
	Ticket   TicketView     `json:"ticket"`
	Comments []CommentView  `json:"comments"`
	Activity []ActivityView `json:"activity"`
	Watchers []string       `json:"watchers"`
}

// ListView is one board page plus its project counts.
type ListView struct {
	Tickets []TicketView       `json:"tickets"`
	Total   int                `json:"total"`
	Counts  drepo.TicketCounts `json:"counts"`
}

func actorView(actor valueobject.BoardActor) ActorView {
	return ActorView{Kind: actor.Kind, ID: actor.ID, Name: actor.Name}
}

func ticketView(t *aggregate.Ticket) TicketView {
	v := TicketView{
		ID: t.ID(), Number: t.Number(), Ref: t.Ref(), ProjectID: t.ProjectID(),
		Title: t.Title(), Body: t.Body(), Kind: t.Kind().String(), Status: t.Status().String(), Priority: t.Priority().String(),
		Labels: t.Labels(), Reporter: actorView(t.Reporter()), Blocked: t.Blocked(), BlockedReason: t.BlockedReason(),
		OwnerUnread: t.OwnerUnread(), Archived: t.Archived(), ArchivedAt: t.ArchivedAt(), CreatedAt: t.CreatedAt(), UpdatedAt: t.UpdatedAt(),
	}
	if !t.Assignee().IsZero() {
		assignee := actorView(t.Assignee())
		v.Assignee = &assignee
	}
	v.Files = fileViews(t.Files())
	return v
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
	return ActivityView{Actor: actorView(a.Actor), Kind: a.Kind.String(), Field: a.Field, From: a.From, To: a.To, At: a.At}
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

// resolveTicket resolves "#12", "12", or a ticket id inside the explicit
// project. A ticket of another project is indistinguishable from a missing one.
func (a *App) resolveTicket(ctx context.Context, projectID, ref string) (*aggregate.Ticket, error) {
	if err := a.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, apperror.New(400, "ticket ref must be #12, 12, or a ticket id", nil)
	}
	var t *aggregate.Ticket
	var err error
	numberText := ref
	if strings.HasPrefix(numberText, "#") {
		numberText = strings.TrimPrefix(numberText, "#")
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
	counts, err := a.repo.Counts(ctx, projectID)
	if err != nil {
		return ListView{}, err
	}
	out := ListView{Total: total, Counts: counts, Tickets: make([]TicketView, len(tickets))}
	for i := range tickets {
		out.Tickets[i] = ticketView(&tickets[i])
	}
	return out, nil
}

// Get answers one ticket. ownerSeen marks the owner's unread flag seen only
// when it was set; that write is not ticket activity and does not wake anyone.
func (a *App) Get(ctx context.Context, projectID, ref string, ownerSeen bool) (TicketDetail, error) {
	a.mu.Lock()
	seen := false
	ticketID := ""
	defer func() {
		a.mu.Unlock()
		if seen {
			a.changed(projectID, ticketID)
		}
	}()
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
	comments, err := a.repo.Comments(ctx, t.ID())
	if err != nil {
		return TicketDetail{}, err
	}
	activity, err := a.repo.Activity(ctx, t.ID(), 100)
	if err != nil {
		return TicketDetail{}, err
	}
	watchers, err := a.repo.Watchers(ctx, t.ID())
	if err != nil {
		return TicketDetail{}, err
	}
	out := TicketDetail{Ticket: ticketView(t), Comments: make([]CommentView, len(comments)), Activity: make([]ActivityView, len(activity)), Watchers: watchers}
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
		if err := a.repo.CreateTicket(ctx, t, acts); err != nil {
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
	if !newAgent {
		return ticketView(t), nil
	}
	return a.assignNewAgent(ctx, projectID, by, t, route)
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
		Fusion: route.Fusion,
	})
	if err != nil {
		return newAgentFailed(t, err), nil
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
		return newAgentFailed(t, err), nil
	}
	assignee := valueobject.ThreadActor(spawned.ID, spawned.Label, spawned.Title)
	acts, err := current.Apply(aggregate.TicketPatch{Assignee: &assignee}, by, a.now())
	if err != nil {
		return newAgentFailed(t, err), nil
	}
	if len(acts) > 0 {
		if err := a.repo.SaveTicket(ctx, current, acts); err != nil {
			return newAgentFailed(t, storedTicketError(err)), nil
		}
		committed = true
	}
	if err := a.repo.Watch(ctx, current.ID(), spawned.ID, a.now()); err != nil {
		return newAgentFailed(t, err), nil
	}
	committed = true
	ticketID = current.ID()
	if len(acts) > 0 {
		a.queueWake(ctx, current, by, activityLines(current, acts, nil))
	}
	return ticketView(current), nil
}

// newAgentFailed renders the ticket as it stands with the assignment
// failure attached: the public message only — internal causes stay in the
// log contract, never on the wire.
func newAgentFailed(t *aggregate.Ticket, err error) TicketView {
	view := ticketView(t)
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
	Clear         []string  `json:"clear"`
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

	var t *aggregate.Ticket
	var acts []entity.TicketActivity
	err := func() error {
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
		t, err = a.resolveTicket(ctx, projectID, ref)
		if err != nil {
			return err
		}
		acts, err = t.Apply(patch, by, a.now())
		if err != nil {
			return ruleError(err)
		}
		// A patch that changes nothing is refused before any write or watch:
		// it is almost always a caller that meant to send a field and did
		// not. assignee "new" is exempt — the spawn it triggers is the change.
		if len(acts) == 0 && !newAgent {
			return apperror.NewCoded(400, "board_noop", "the update changes nothing — "+updateRule, nil)
		}
		if len(acts) > 0 {
			if err := a.repo.SaveTicket(ctx, t, acts); err != nil {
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
		if len(acts) > 0 {
			a.queueWake(ctx, t, by, activityLines(t, acts, nil))
		}
		return nil
	}()
	if err != nil {
		return TicketView{}, err
	}
	if !newAgent {
		return ticketView(t), nil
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
	return ticketView(t), nil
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
	return ticketView(t), nil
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
		return ticketView(t), nil
	}
	if err := a.repo.SaveTicket(ctx, t, []entity.TicketActivity{act}); err != nil {
		return TicketView{}, storedTicketError(err)
	}
	committed = true
	ticketID = t.ID()
	a.queueWake(ctx, t, by, activityLines(t, []entity.TicketActivity{act}, nil))
	return ticketView(t), nil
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
	a.queueWakeTargets(t, by, []string{deleteLine(t, by)}, watchers)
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
		comments, err := a.repo.Comments(ctx, t.ID())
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
	a.queueWakeTargets(t, by, lines, watchers)
}

func (a *App) queueWakeTargets(t *aggregate.Ticket, by valueobject.BoardActor, lines []string, watchers []string) {
	if a.waker == nil || len(lines) == 0 {
		return
	}
	for _, target := range t.WakeTargets(watchers, by) {
		a.addWakeLines(target, t.Ref(), lines)
	}
}

func (a *App) addWakeLines(convID, ref string, lines []string) {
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
	if !slices.Contains(batch.refs, ref) {
		batch.refs = append(batch.refs, ref)
	}
	batch.lines = append(batch.lines, lines...)
	if batch.timer == nil {
		batch.timer = time.AfterFunc(a.wakeDelay, func() { a.flushWake(convID) })
	}
}

func (a *App) flushWake(convID string) {
	a.wakeMu.Lock()
	batch := a.pending[convID]
	if batch != nil {
		delete(a.pending, convID)
	}
	a.wakeMu.Unlock()
	if batch == nil || len(batch.lines) == 0 || a.waker == nil {
		return
	}
	// A burst is capped: the first lines in arrival order, one count of what
	// did not fit, and the pointer to the board stays last.
	lines := batch.lines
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
	a.log.Info("board: wake delivered", "thread", convID, "delivery", outcome.Delivery, "reason", outcome.Reason, "tickets", batch.refs)
}

func activityLines(t *aggregate.Ticket, acts []entity.TicketActivity, comment *entity.TicketComment) []string {
	blockedState := false
	for _, act := range acts {
		if act.Kind == enum.TicketActivityBlocked && act.Field == "blocked" {
			blockedState = true
			break
		}
	}
	lines := make([]string, 0, len(acts))
	for _, act := range acts {
		// A blocked/unblocked transition that also clears or sets the reason is
		// one board event, not two lines in a wake.
		if act.Kind == enum.TicketActivityBlocked && act.Field == "blockedReason" && blockedState {
			continue
		}
		// A transition into a closed status ends the ticket's work: the owner
		// treats "review → done" and "anything → canceled" as finished, so a
		// watching thread has nothing left to act on and is not woken for it.
		// A reopen is news again, and any other field the same patch changed
		// still wakes on its own line.
		if act.Kind == enum.TicketActivityStatus && act.Field == "status" {
			if to, ok := enum.ParseTicketStatus(act.To); ok && to.Terminal() {
				continue
			}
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

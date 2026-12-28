// Package skill is the Skills-page HTTP boundary: the joined catalog the
// page lists, the owner's level moves and deletes on it, and the changes the
// loop applied with the owner's revert. The wire carries
// projections only — a move never names the ownership row, just the disk
// digest the page showed, so the owner decides on bytes they have seen.
package skill

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Deps are the ports the Skills page reads, moves, and reverts through. Every
// one is required: a nil catalog, ownership, proposals, decisions, deletions,
// resets, writer, or folders leaves every route unregistered, so a surface
// missing a port never answers half-wired. Folders is the other workspace
// folders a name must be free in: the page must see them, and a test that
// means one workspace passes an explicit empty source (oneWorkspace), never
// nil. Budget is read for each GET /skills response that reports the
// remaining-bytes line, so a settings change is visible without a restart.
// Log receives the revert and reset outcomes that leave files and database
// apart. Library is the shared write gate every use case's write phase runs
// under; nil runs ungated, which only tests do.
type Deps struct {
	Catalog   drepo.Skills
	Ownership drepo.SkillOwnership
	Proposals drepo.SkillProposals
	Decisions drepo.SkillDecisions
	Deletions drepo.SkillDeletions
	// Resets is the learned library's whole-reset port: the GET page's
	// reset summary and the DELETE collection's wipe.
	Resets drepo.SkillResets
	Writer drepo.SkillWriter
	// Resources lists a skill's directory tree and reads one supporting
	// file for the preview's per-file read.
	Resources drepo.SkillResources
	Log       drepo.Logger
	Budget    func() int
	// Library serializes the learned library's write phases and refuses
	// them while a reset's quarantine marker stands. Nil runs ungated.
	Library *appskill.LibraryWrites
	// Folders lists the other workspace folders a name must be free in. It is
	// required: a page that cannot see them would take a name that another
	// workspace already holds.
	Folders appskill.SkillFolders
	// Review is the review pass's cadence state for the page's last-pass
	// line. Optional: nil answers an empty list, which reads the same as a
	// loop that never ran a pass.
	Review drepo.SkillReviewStates
	// Rooms names the source rooms the review progress rows belong to —
	// label, then title, the id when the room is gone or the port is nil.
	// Optional for the same reason Review is.
	Rooms interface {
		Info(context.Context, string) (drepo.ConversationInfo, error)
	}
	// Build starts a skill builder room (#318). Optional: nil leaves
	// POST /api/skill-builds unregistered.
	Build func(ctx context.Context, req appskill.BuildRequest) (string, error)
	// Submit runs a builder room's last refused create again (#484).
	// Optional: nil leaves POST /api/skill-builds/:id/submit unregistered.
	Submit func(ctx context.Context, roomID string) (drepo.SkillBuildOutcome, error)
}

// Register mounts the routes under /api. The workspace query parameter
// selects the workspace skill root the catalog joins — empty means no
// workspace root, which is a page of the other three roots.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Catalog == nil || d.Ownership == nil || d.Proposals == nil || d.Decisions == nil || d.Deletions == nil || d.Resets == nil || d.Writer == nil || d.Folders == nil || d.Resources == nil {
		return
	}
	s := &server{
		listDeps: appskill.ListDeps{Catalog: d.Catalog, Ownership: d.Ownership, Proposals: d.Proposals, Folders: d.Folders, Writer: d.Writer, Deletions: d.Deletions, Library: d.Library},
		readDeps: appskill.ReadDeps{
			ListDeps:  appskill.ListDeps{Catalog: d.Catalog, Ownership: d.Ownership, Proposals: d.Proposals, Folders: d.Folders, Writer: d.Writer},
			Resources: d.Resources,
		},
		moveDeps: appskill.MoveDeps{Catalog: d.Catalog, Ownership: d.Ownership, Library: d.Library},
		applyDeps: appskill.ApplyDeps{
			Proposals: d.Proposals, Decisions: d.Decisions, Ownership: d.Ownership,
			Catalog: d.Catalog, Writer: d.Writer, Log: d.Log, Folders: d.Folders,
			Library: d.Library,
		},
		deleteDeps: appskill.DeleteDeps{
			Catalog: d.Catalog, Ownership: d.Ownership, Deletions: d.Deletions, Log: d.Log,
			Library: d.Library,
		},
		resets:  d.Resets,
		library: d.Library,
		log:     d.Log,
		budget:  d.Budget,
		review:  d.Review,
		rooms:   d.Rooms,
		build:   d.Build,
		submit:  d.Submit,
	}
	// The changes are not under /skills. A literal "changes" segment there
	// would win over :name in gin, so a learned skill named changes could not
	// be moved by level. Their own prefix keeps the level route whole.
	api.GET("/skills", s.list)
	api.DELETE("/skills", s.reset)
	api.GET("/skills/:name", s.readSkill)
	api.GET("/skills/:name/files/*path", s.readSkillFile)
	api.POST("/skills/:name/level", s.move)
	api.DELETE("/skills/:name", s.delete)
	api.GET("/skill-changes", s.changes)
	api.GET("/skill-changes/:id", s.readChange)
	api.POST("/skill-changes/:id/revert", s.revert)
	// The builder route sits outside /skills so the :name routes keep
	// their whole segment.
	if s.build != nil {
		api.POST("/skill-builds", s.startBuild)
	}
	if s.submit != nil {
		api.POST("/skill-builds/:id/submit", s.submitBuild)
	}
}

type server struct {
	listDeps   appskill.ListDeps
	readDeps   appskill.ReadDeps
	moveDeps   appskill.MoveDeps
	applyDeps  appskill.ApplyDeps
	deleteDeps appskill.DeleteDeps
	// resets is the learned library's whole-reset port; library is the
	// shared write gate its wipe and every other write phase run under.
	resets  drepo.SkillResets
	library *appskill.LibraryWrites
	log     drepo.Logger
	// budget is the live catalog byte budget reader for the Skills page.
	budget func() int
	review drepo.SkillReviewStates
	rooms  interface {
		Info(context.Context, string) (drepo.ConversationInfo, error)
	}
	build  func(ctx context.Context, req appskill.BuildRequest) (string, error)
	submit func(ctx context.Context, roomID string) (drepo.SkillBuildOutcome, error)
}

// catalogBudget resolves the budget for one page request. A nil reader
// answers 0, which the page shows as no budget set.
func (s *server) catalogBudget() int {
	if s.budget == nil {
		return 0
	}
	return s.budget()
}

// row is the wire shape of one Skills-page line: the catalog entry the
// owner reads, joined with who may change it. The digest is not on the
// list — it is the whole file on disk, and the detail read carries it as
// the value a level move or a delete must send back unchanged.
type row struct {
	Name        string `json:"name"`
	Command     bool   `json:"command,omitempty"`
	Description string `json:"description"`
	Source      string `json:"source"`
	// Group is the display group the source root belongs to — learned,
	// owner, builtin, or plugin — the value the page's chips filter on.
	Group string `json:"group"`
	Path  string `json:"path"`
	// Level is who may change the skill now: the row's level while the row
	// describes the file on disk, user otherwise.
	Level string `json:"level"`
	// Tracked reports that an ownership row exists for the skill.
	Tracked bool `json:"tracked"`
	// Changed is true exactly when ChangedCause is not empty. The level
	// above is then the owner's.
	Changed bool `json:"changed"`
	// ChangedCause is written on every row, empty when the file is still
	// the one the row describes. When Changed is true it is one of the two
	// contract sentences.
	ChangedCause string `json:"changedCause"`
}

// pageBudget is the wire shape of the learned-skill byte budget: the owner's
// limit, what the learned rows count toward it, and what is left. A zero
// limit means the owner set none.
type pageBudget struct {
	Limit     int `json:"limit"`
	Used      int `json:"used"`
	Remaining int `json:"remaining"`
}

// skillsPage is the GET /api/skills answer: one page of rows, the counts
// the page's filter chrome reads, the diagnostics, the catalog's byte
// budget as the whole catalog leaves it, what a learned-library reset
// would remove, and each review scope's last pass.
type skillsPage struct {
	Data  []row `json:"data"`
	Total int   `json:"total"`
	// Catalog is the row count with no filter; Counts is the per-source
	// breakdown over the text-matched rows, before the source filter.
	Catalog int `json:"catalog"`
	// UserSkills counts the rows that are the owner's own — every root but the
	// learned one. They are listed and never counted toward the budget.
	UserSkills  int                     `json:"userSkills"`
	Counts      map[string]int          `json:"counts"`
	Offset      int                     `json:"offset"`
	Limit       int                     `json:"limit"`
	Diagnostics []string                `json:"diagnostics"`
	Budget      pageBudget              `json:"budget"`
	Reset       drepo.SkillResetSummary `json:"reset"`
	Review      []reviewPass            `json:"review"`
}

// reviewPass is one scope's review cadence row on the wire: when the last
// pass ran, how it ended, the change it applied when there is one, why a
// rejected pass was refused, and whether a pass is in flight right now.
type reviewPass struct {
	Scope      string     `json:"scope"`
	Label      string     `json:"label"`
	RoomID     string     `json:"roomId"`
	LastPassAt *time.Time `json:"lastPassAt"`
	LastResult string     `json:"lastResult"`
	LastReason string     `json:"lastReason,omitempty"`
	LastChange string     `json:"lastChangeId,omitempty"`
	// Progress is each source room's own count toward the next pass, with
	// the room's name — the cadence is per room, so the page shows whose
	// work the number belongs to.
	Progress []reviewRoomProgress `json:"progress"`
	InFlight bool                 `json:"inFlight"`
	// The last pass's own spend, from its telemetry rows: 0 with a reason
	// that says no turn ran, non-zero when the pass ran and then failed.
	LastCalls        int `json:"lastCalls"`
	LastInputTokens  int `json:"lastInputTokens"`
	LastOutputTokens int `json:"lastOutputTokens"`
}

// reviewRoomProgress is one source room's cadence row on the wire: the room
// the count belongs to, its display name (label, title, or the id when the
// room is gone), and its tool iterations since its own last reviewed mark.
type reviewRoomProgress struct {
	RoomID     string `json:"roomId"`
	Name       string `json:"name"`
	Iterations int    `json:"iterations"`
}

// list answers one page of the catalog: the rows matching q and source in
// the server's name order, the filtered and unfiltered counts, the
// diagnostics, the byte budget over the whole catalog, the reset summary,
// and each review scope's last pass. The page read first forgets learned
// skills whose files are gone; it writes no skill file.
func (s *server) list(c *gin.Context) {
	offset, limit, ok := transport.ParsePageParams(c, 100, 200)
	if !ok {
		return
	}
	groups, ok := skillGroupParams(c)
	if !ok {
		return
	}
	deps := s.listDeps
	deps.Budget = s.catalogBudget()
	listing, err := appskill.ListPage(c.Request.Context(), deps, c.Query("workspace"), appskill.SkillQuery{
		Q:      c.Query("q"),
		Groups: groups,
		Offset: offset,
		Limit:  limit,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	rows := make([]row, len(listing.Rows))
	for i, r := range listing.Rows {
		rows[i] = row{
			Name:         r.Name,
			Command:      r.Command,
			Description:  r.Description,
			Source:       r.Source,
			Group:        r.Group,
			Path:         r.Path,
			Level:        r.Level,
			Tracked:      r.Tracked,
			Changed:      r.Changed,
			ChangedCause: r.ChangedCause,
		}
	}
	diagnostics := listing.Diagnostics
	if diagnostics == nil {
		diagnostics = []string{}
	}
	counts := listing.Counts
	if counts == nil {
		counts = map[string]int{}
	}
	review := s.reviewRows(c)
	reset, err := s.resets.ResetSummary(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, skillsPage{
		Data:        rows,
		Total:       listing.Total,
		Catalog:     listing.CatalogRows,
		UserSkills:  listing.UserSkills,
		Counts:      counts,
		Offset:      listing.Offset,
		Limit:       listing.Limit,
		Diagnostics: diagnostics,
		Budget: pageBudget{
			Limit:     listing.Budget.Limit,
			Used:      listing.Budget.Used,
			Remaining: listing.Budget.Remaining,
		},
		Reset:  reset,
		Review: review,
	})
}

// skillGroupParams parses ?group — a comma-separated list of the four
// display groups. Empty is every group; a value outside them is a 400.
func skillGroupParams(c *gin.Context) ([]enum.SkillGroup, bool) {
	raw := c.Query("group")
	if raw == "" {
		return nil, true
	}
	var groups []enum.SkillGroup
	seen := map[enum.SkillGroup]bool{}
	for v := range strings.SplitSeq(raw, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		g, valid := enum.ParseSkillGroup(v)
		if !valid {
			transport.WriteProblem(c, 400, "invalid_argument", "group must be one of learned, owner, builtin, plugin")
			return nil, false
		}
		if !seen[g] {
			seen[g] = true
			groups = append(groups, g)
		}
	}
	return groups, true
}

// reset wipes the whole learned library: every discoverable skill directory
// in the nusashell root — .archive included — and every stored proposal and
// nusashell ownership row, pending and decided alike, as one roll-forward
// decision. Owner, builtin, plugin, and workspace roots are never touched,
// so a name another root holds simply becomes visible again. The answer is
// what the wipe removed; a reset interrupted mid-flight answers 500 and
// stays retryable — the summary on the next page load still reports what
// remains.
func (s *server) reset(c *gin.Context) {
	result, err := appskill.ResetLearned(c.Request.Context(), appskill.ResetDeps{
		Resets:  s.resets,
		Library: s.library,
		Log:     s.log,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, result)
}

// reviewRows projects the cadence state for the page. A scope that never
// ran a pass still lists — its empty lastResult is how the page knows the
// loop exists but has not fired yet.
func (s *server) reviewRows(c *gin.Context) []reviewPass {
	out := []reviewPass{}
	if s.review == nil {
		return out
	}
	states, err := s.review.List(c.Request.Context())
	if err != nil {
		return out
	}
	now := time.Now()
	for _, st := range states {
		// roomId is a link, not state: a review room the retention sweep
		// deleted projects empty so the page does not link a room that is
		// gone. Only a definite not-found clears it — any other read
		// failure keeps the id rather than claiming the room is gone, a
		// nil rooms port keeps it too, and the stored row is never
		// written here.
		roomID := st.RoomID
		if roomID != "" && s.rooms != nil {
			if _, err := s.rooms.Info(c.Request.Context(), roomID); err != nil &&
				(apperror.As(err).StatusCode() == apperror.StatusNotFound || errors.Is(err, os.ErrNotExist)) {
				roomID = ""
			}
		}
		row := reviewPass{
			Scope:            st.Scope,
			Label:            st.Label,
			RoomID:           roomID,
			LastResult:       st.LastResult,
			LastReason:       st.LastReason,
			LastChange:       st.LastChangeID,
			Progress:         s.roomProgress(c.Request.Context(), st.Scope),
			InFlight:         st.InFlightUntil.After(now),
			LastCalls:        st.LastCalls,
			LastInputTokens:  st.LastInput,
			LastOutputTokens: st.LastOutput,
		}
		if !st.LastPassAt.IsZero() {
			at := st.LastPassAt
			row.LastPassAt = &at
		}
		out = append(out, row)
	}
	return out
}

// roomProgress projects one scope's per-room counters for the page. A room
// that still exists names itself by label then title; a deleted room — or a
// missing rooms port — answers its id, which is still a truthful name.
func (s *server) roomProgress(ctx context.Context, scope string) []reviewRoomProgress {
	out := []reviewRoomProgress{}
	if s.review == nil {
		return out
	}
	rooms, err := s.review.RoomProgress(ctx, scope)
	if err != nil {
		return out
	}
	for _, room := range rooms {
		out = append(out, reviewRoomProgress{
			RoomID:     room.RoomID,
			Name:       s.roomName(ctx, room.RoomID),
			Iterations: room.Iterations,
		})
	}
	return out
}

func (s *server) roomName(ctx context.Context, roomID string) string {
	if s.rooms == nil {
		return roomID
	}
	info, err := s.rooms.Info(ctx, roomID)
	if err != nil {
		return roomID
	}
	if info.Label != "" {
		return "@" + info.Label
	}
	if info.Title != "" {
		return info.Title
	}
	return roomID
}

// skillRead is the GET /api/skills/{name} answer: the row's identity fields
// the list endpoint reports, the file's digest — the value a level move or
// a delete sends back — the expanded source body, the declared frontmatter
// keys beyond name and description, and the resolved directory's tree —
// one file for a plugin command row, which sets command.
type skillRead struct {
	Name        string                `json:"name"`
	Command     bool                  `json:"command,omitempty"`
	Description string                `json:"description"`
	Source      string                `json:"source"`
	Digest      string                `json:"digest"`
	Level       string                `json:"level"`
	Body        string                `json:"body"`
	Frontmatter []drepo.SkillField    `json:"frontmatter"`
	Tree        []drepo.SkillResource `json:"tree"`
	Truncated   bool                  `json:"truncated"`
}

// readSkill returns one catalog entry for the Skills page's preview: the
// same row projection the list reports — so level and source mean what the
// list says — the expanded body, the server-parsed extra frontmatter keys,
// and the resolved directory's tree metadata. Reading writes nothing.
func (s *server) readSkill(c *gin.Context) {
	detail, err := appskill.ReadSkill(c.Request.Context(), s.readDeps, c.Query("workspace"), c.Param("name"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	frontmatter := detail.Frontmatter
	if frontmatter == nil {
		frontmatter = []drepo.SkillField{}
	}
	tree := detail.Tree.Resources
	if tree == nil {
		tree = []drepo.SkillResource{}
	}
	c.JSON(200, gin.H{"data": skillRead{
		Name:        detail.Row.Name,
		Command:     detail.Row.Command,
		Description: detail.Row.Description,
		Source:      detail.Row.Source,
		Digest:      detail.Row.Digest,
		Level:       detail.Row.Level,
		Body:        detail.Body,
		Frontmatter: frontmatter,
		Tree:        tree,
		Truncated:   detail.Tree.Truncated,
	}})
}

// skillFileRead is the GET /api/skills/{name}/files/{path} answer: one
// tree-listed text or markdown file's content. truncated is false — the
// resource port refuses anything past the preview bound rather than
// cutting it — and stays on the wire for the contract.
type skillFileRead struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

// readSkillFile returns one supporting file's text. The tree is the
// authority on what may be read; the use case refuses paths the tree does
// not list and files whose preview class is not text.
func (s *server) readSkillFile(c *gin.Context) {
	got, err := appskill.ReadSkillFile(c.Request.Context(), s.readDeps,
		c.Query("workspace"), c.Param("name"), strings.TrimPrefix(c.Param("path"), "/"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": skillFileRead{Path: got.Path, Content: got.Content, Truncated: got.Truncated}})
}

// move records one owner decision: user takes the skill back, agent hands
// it to the loop. The body carries the level and the digest the page
// loaded; a file that moved since answers 409 in the owner's words, and
// the row the page read is never part of the wire.
func (s *server) move(c *gin.Context) {
	var body struct {
		Level  string `json:"level"`
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	in := appskill.MoveInput{
		Name:      c.Param("name"),
		Level:     body.Level,
		Digest:    body.Digest,
		Workspace: c.Query("workspace"),
	}
	if err := appskill.MoveLevel(c.Request.Context(), s.moveDeps, in); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

// delete removes one learned skill. The body carries the digest of the file
// the owner read; the use case resolves ownership before digest freshness,
// and the store adapter commits the ownership removal, name-scoped proposal
// retirements, and coordinated file removal as one decision.
func (s *server) delete(c *gin.Context) {
	var body struct {
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := appskill.DeleteLearned(c.Request.Context(), s.deleteDeps, appskill.DeleteInput{
		Name: c.Param("name"), Digest: body.Digest, Workspace: c.Query("workspace"), Now: time.Now(),
	}); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

// startBuild opens a skill builder room for one class of task and answers
// its id at once — the build itself runs in the room's first turn, in the
// background. The HTTP surface always starts an owner build; a review
// nomination's proposal id never comes through this route.
func (s *server) startBuild(c *gin.Context) {
	var body struct {
		Topic   string `json:"topic"`
		Brief   string `json:"brief"`
		Project string `json:"project"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	roomID, err := s.build(c.Request.Context(), appskill.BuildRequest{
		Topic:   body.Topic,
		Brief:   body.Brief,
		Project: body.Project,
		Source:  valueobject.SkillBuildOwner,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(202, gin.H{"conversationId": roomID})
}

// submitBuild runs a builder room's last refused create again with no model
// call and answers the outcome it left — a second refusal is still a 200,
// because the answer is the result, not a transport failure.
func (s *server) submitBuild(c *gin.Context) {
	outcome, err := s.submit(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"outcome": dtransport.MarshalSkillBuildOutcome(outcome)})
}

// changeRow is one change the loop applied. Status is applied or reverted;
// skill is the skill it wrote (a create's name, a patch's target).
// revertBlock says why it cannot be reverted now, empty when revertable;
// revertReason is the owner's, and revertedAt null, while it stands.
type changeRow struct {
	ID           string         `json:"id"`
	Op           string         `json:"op"`
	Kind         string         `json:"kind"`
	Skill        string         `json:"skill"`
	Description  string         `json:"description"`
	Tool         string         `json:"tool"`
	Reason       string         `json:"reason"`
	Evidence     changeEvidence `json:"evidence"`
	Status       string         `json:"status"`
	AppliedAt    time.Time      `json:"appliedAt"`
	RevertedAt   *time.Time     `json:"revertedAt"`
	RevertReason string         `json:"revertReason"`
	Revertable   bool           `json:"revertable"`
	RevertBlock  string         `json:"revertBlock"`
}

// changeEvidence is what the change rests on: its kind, the owner's words or
// the call, turns, or rewrite it cites, and when that happened. Date is null
// when the turn carried no time.
type changeEvidence struct {
	Kind  string     `json:"kind"`
	Quote string     `json:"quote"`
	Date  *time.Time `json:"date"`
}

func changeRowOf(c appskill.SkillChange) changeRow {
	out := changeRow{
		ID: c.ID, Op: c.Op, Kind: c.Kind, Skill: c.Skill, Description: c.Description,
		Tool: c.Tool, Reason: c.Reason,
		Evidence:     changeEvidence{Kind: c.EvidenceKind, Quote: c.Evidence},
		Status:       c.Status,
		AppliedAt:    c.AppliedAt,
		RevertReason: c.RevertReason,
		Revertable:   c.Revertable,
		RevertBlock:  c.RevertBlock,
	}
	if !c.EvidenceAt.IsZero() {
		at := c.EvidenceAt
		out.Evidence.Date = &at
	}
	if !c.RevertedAt.IsZero() {
		at := c.RevertedAt
		out.RevertedAt = &at
	}
	return out
}

// changes answers the applied changes, newest first. Limit is 50 by default
// and bounded by the use case at 200. Reading writes nothing.
func (s *server) changes(c *gin.Context) {
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			limit = 0 // the use case answers the bounded-limit sentence
		} else {
			limit = n
		}
	}
	got, err := appskill.ListChanges(c.Request.Context(), s.listDeps, c.Query("workspace"), limit)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	rows := make([]changeRow, len(got))
	for i, ch := range got {
		rows[i] = changeRowOf(ch)
	}
	c.JSON(200, gin.H{"data": rows})
}

// changeRead is one change plus the files it moved between: file is the whole
// SKILL.md it wrote, previousFile the one a patch replaced (empty for a
// create). file is omitted when the renderer cannot produce it, and
// unreadableCause is present only then.
type changeRead struct {
	changeRow
	File            string `json:"file,omitempty"`
	PreviousFile    string `json:"previousFile"`
	Unreadable      bool   `json:"unreadable"`
	UnreadableCause string `json:"unreadableCause,omitempty"`
}

// readChange returns one applied change with its files. An id that is not an
// applied change is not_found. Reading writes nothing.
func (s *server) readChange(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	got, err := appskill.ReadChange(c.Request.Context(), s.listDeps, id, c.Query("workspace"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, changeRead{
		changeRow: changeRowOf(got.SkillChange), File: got.File, PreviousFile: got.PreviousFile,
		Unreadable: got.Unreadable, UnreadableCause: got.UnreadableCause,
	})
}

// revert undoes one applied change. The body's reason is optional: it is the
// owner's why, which the loop reads back as a refusal. A change that can no
// longer be reverted answers 409 with the reason; nothing is written.
func (s *server) revert(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	deps := s.applyDeps
	err := appskill.Revert(c.Request.Context(), deps, appskill.RevertInput{
		ID: id, Reason: body.Reason, Workspace: c.Query("workspace"), Now: time.Now(),
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

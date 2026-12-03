// Package skill is the Skills-page HTTP boundary: the joined catalog the
// page lists, and the owner's level moves on it. The wire carries
// projections only — a move never names the ownership row, just the disk
// digest the page showed, so the owner decides on bytes they have seen.
package skill

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Deps are the ports the Skills page reads, moves, and decides through. Every
// one is required: a nil catalog, ownership, proposals, decisions, deletions,
// writer, or folders leaves every route unregistered, so a surface missing a
// port never answers half-wired. Folders is the other workspace folders a name must be
// free in: the page must see them, and a test that means one workspace passes
// an explicit empty source (oneWorkspace), never nil. Budget is the catalog
// byte budget an accept re-checks. Log receives the decision failures that
// leave the file and the database apart.
type Deps struct {
	Catalog   drepo.Skills
	Ownership drepo.SkillOwnership
	Proposals drepo.SkillProposals
	Decisions drepo.SkillDecisions
	Deletions drepo.SkillDeletions
	Writer    drepo.SkillWriter
	Log       drepo.Logger
	Budget    int
	// Folders lists the other workspace folders a name must be free in. It is
	// required: a page that cannot see them would take a name that another
	// workspace already holds.
	Folders appskill.SkillFolders
}

// Register mounts the routes under /api. The workspace query parameter
// selects the workspace skill root the catalog joins — empty means no
// workspace root, which is a page of the other three roots.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Catalog == nil || d.Ownership == nil || d.Proposals == nil || d.Decisions == nil || d.Deletions == nil || d.Writer == nil || d.Folders == nil {
		return
	}
	s := &server{
		listDeps: appskill.ListDeps{Catalog: d.Catalog, Ownership: d.Ownership, Proposals: d.Proposals, Folders: d.Folders, Writer: d.Writer},
		moveDeps: appskill.MoveDeps{Catalog: d.Catalog, Ownership: d.Ownership},
		decideDeps: appskill.DecideDeps{
			Proposals: d.Proposals, Decisions: d.Decisions, Ownership: d.Ownership,
			Catalog: d.Catalog, Writer: d.Writer, Log: d.Log, Budget: d.Budget, Folders: d.Folders,
		},
		deleteDeps: appskill.DeleteDeps{
			Catalog: d.Catalog, Ownership: d.Ownership, Deletions: d.Deletions, Log: d.Log,
		},
		proposalStore: d.Proposals,
	}
	// The queue is not under /skills. A literal "proposals" segment there would
	// win over :name in gin, so POST /skills/proposals/level would answer 404 and
	// a learned skill named proposals could not be moved by level. Its own
	// prefix keeps the level route whole for every name.
	api.GET("/skills", s.list)
	api.GET("/skills/:name", s.readSkill)
	api.POST("/skills/:name/level", s.move)
	api.DELETE("/skills/:name", s.delete)
	api.GET("/skill-decisions", s.decisions)
	api.GET("/skill-proposals", s.proposals)
	api.GET("/skill-proposals/:id", s.read)
	api.PATCH("/skill-proposals/:id", s.edit)
	api.POST("/skill-proposals/:id/decide", s.decide)
}

type server struct {
	listDeps      appskill.ListDeps
	moveDeps      appskill.MoveDeps
	decideDeps    appskill.DecideDeps
	deleteDeps    appskill.DeleteDeps
	proposalStore drepo.SkillProposals
}

// row is the wire shape of one Skills-page line: the catalog entry the
// owner reads, joined with who may change it and what waits on them. The
// digest is the whole file on disk — the value a level move must send
// back unchanged for the move to count.
type row struct {
	Name        string `json:"name"`
	Command     bool   `json:"command,omitempty"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Path        string `json:"path"`
	Digest      string `json:"digest"`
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
	// Pending counts every proposal waiting on the owner for this skill;
	// PendingStale counts those the owner can no longer accept.
	Pending      int `json:"pending"`
	PendingStale int `json:"pendingStale"`
}

// list answers the page: every live catalog row joined with its effective
// level and pending count, the catalog's own diagnostics and one for each
// ownership row whose file no longer reads as a skill, and the total of proposals waiting on the
// owner. The join is one pass whatever the tree
// holds; the transport does not page it, because the catalog is bounded by
// the byte budget the loop enforces. Reading the page writes nothing.
func (s *server) list(c *gin.Context) {
	page, err := appskill.List(c.Request.Context(), s.listDeps, c.Query("workspace"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	rows := make([]row, len(page.Rows))
	for i, r := range page.Rows {
		rows[i] = row{
			Name:         r.Name,
			Command:      r.Command,
			Description:  r.Description,
			Source:       r.Source,
			Path:         r.Path,
			Digest:       r.Digest,
			Level:        r.Level,
			Tracked:      r.Tracked,
			Changed:      r.Changed,
			ChangedCause: r.ChangedCause,
			Pending:      r.Pending,
			PendingStale: r.PendingStale,
		}
	}
	diagnostics := page.Diagnostics
	if diagnostics == nil {
		diagnostics = []string{}
	}
	c.JSON(200, gin.H{"data": rows, "diagnostics": diagnostics, "pending": page.Pending, "pendingStale": page.PendingStale})
}

// readSkill returns one catalog entry's expanded body for CLI inspection.
func (s *server) readSkill(c *gin.Context) {
	name := c.Param("name")
	_, body, err := s.listDeps.Catalog.Read(c.Request.Context(), c.Query("workspace"), name)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": gin.H{"name": name, "body": string(body)}})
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

// decisionRow is one audit row. Decision is accepted or dismissed; target is
// empty for a create, level only for an accept, and reason only for a
// dismissal — including a superseded retirement.
type decisionRow struct {
	ID             string    `json:"id"`
	Decision       string    `json:"decision"`
	Op             string    `json:"op"`
	Name           string    `json:"name"`
	Target         string    `json:"target"`
	Level          string    `json:"level"`
	Reason         string    `json:"reason"`
	Edited         bool      `json:"edited,omitempty"`
	OriginalDigest string    `json:"originalDigest,omitempty"`
	AcceptedDigest string    `json:"acceptedDigest,omitempty"`
	DecidedAt      time.Time `json:"decidedAt"`
	CreatedAt      time.Time `json:"createdAt"`
}

// decisions answers the decision audit, newest decidedAt first. Limit is 50
// by default and bounded by the use case at 200. Reading writes nothing.
func (s *server) decisions(c *gin.Context) {
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			limit = 0 // the use case answers the bounded-limit sentence
		} else {
			limit = n
		}
	}
	decided, err := appskill.ListDecisions(c.Request.Context(), s.proposalStore, limit)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	rows := make([]decisionRow, len(decided))
	for i, d := range decided {
		rows[i] = decisionRow{
			ID: d.ID, Decision: d.Decision, Op: d.Op, Name: d.Name, Target: d.Target,
			Level: d.Level, Reason: d.Reason, Edited: d.Edited,
			OriginalDigest: d.OriginalDigest, AcceptedDigest: d.AcceptedDigest,
			DecidedAt: d.DecidedAt, CreatedAt: d.CreatedAt,
		}
	}
	c.JSON(200, gin.H{"data": rows})
}

// proposalRow is one pending proposal on the wire. Open is whether the owner
// can still accept it, by the same rule the page uses to label a row stale.
// StaleCause says why it cannot: one sentence, empty while open.
type proposalRow struct {
	ID          string           `json:"id"`
	Op          string           `json:"op"`
	Kind        string           `json:"kind"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Target      string           `json:"target"`
	Tool        string           `json:"tool"`
	Reason      string           `json:"reason"`
	Evidence    proposalEvidence `json:"evidence"`
	CreatedAt   time.Time        `json:"createdAt"`
	Open        bool             `json:"open"`
	StaleCause  string           `json:"staleCause"`
}

// proposalEvidence is what the proposal rests on: its kind, the owner's words
// or the call, turns, or rewrite it cites, and when that happened. Date is null
// when the turn carried no time.
type proposalEvidence struct {
	Kind  string     `json:"kind"`
	Quote string     `json:"quote"`
	Date  *time.Time `json:"date"`
}

// proposals lists what is waiting on the owner. A proposal the owner can no
// longer accept stays in the list with open false, so the queue has a door
// even when accept would refuse. Reading writes nothing.
func (s *server) proposals(c *gin.Context) {
	pending, err := appskill.ListPending(c.Request.Context(), s.listDeps, c.Query("workspace"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	rows := make([]proposalRow, len(pending))
	for i, p := range pending {
		row := proposalRow{
			ID: p.ID, Op: p.Op, Kind: p.Kind, Name: p.Name, Description: p.Description,
			Target: p.Target, Tool: p.Tool, Reason: p.Reason,
			Evidence:   proposalEvidence{Kind: p.EvidenceKind, Quote: p.Evidence},
			CreatedAt:  p.CreatedAt,
			Open:       p.Open,
			StaleCause: p.StaleCause,
		}
		if !p.EvidenceAt.IsZero() {
			at := p.EvidenceAt
			row.Evidence.Date = &at
		}
		rows[i] = row
	}
	c.JSON(200, gin.H{"data": rows})
}

// proposalRead is one pending proposal plus the whole file accept would write.
// File and digest are omitted when the renderer cannot produce the file;
// unreadableCause is present only then. An empty file is never sent.
type proposalRead struct {
	ID              string           `json:"id"`
	Op              string           `json:"op"`
	Kind            string           `json:"kind"`
	Name            string           `json:"name"`
	Target          string           `json:"target"`
	Root            string           `json:"root"`
	Level           string           `json:"level"`
	Description     string           `json:"description"`
	File            string           `json:"file,omitempty"`
	Digest          string           `json:"digest,omitempty"`
	Evidence        proposalEvidence `json:"evidence"`
	Reason          string           `json:"reason"`
	Open            bool             `json:"open"`
	StaleCause      string           `json:"staleCause"`
	Unreadable      bool             `json:"unreadable"`
	UnreadableCause string           `json:"unreadableCause,omitempty"`
}

// read returns the proposal the owner must read before accepting it. A missing
// id is not_found. A pending proposal that is no longer open is 409 and the
// detail is its stale cause. Reading writes nothing.
func (s *server) read(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	got, err := appskill.Read(c.Request.Context(), s.listDeps, id, c.Query("workspace"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	body := proposalRead{
		ID: got.ID, Op: got.Op, Kind: got.Kind, Name: got.Name, Target: got.Target,
		Root: got.Root, Level: got.Level, Description: got.Description, Reason: got.Reason,
		Evidence:        proposalEvidence{Kind: got.EvidenceKind, Quote: got.Evidence},
		Open:            got.Open,
		StaleCause:      got.StaleCause,
		Unreadable:      got.Unreadable,
		UnreadableCause: got.UnreadableCause,
	}
	if !got.EvidenceAt.IsZero() {
		at := got.EvidenceAt
		body.Evidence.Date = &at
	}
	if !got.Unreadable {
		body.File = got.File
		body.Digest = got.Digest
	}
	c.JSON(200, body)
}

// edit replaces the exact file of one pending proposal. The body carries the
// whole file and the digest the owner read; the response is the same read shape
// as GET, with the new digest the next edit or accept must echo.
func (s *server) edit(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Digest string `json:"digest"`
		File   string `json:"file"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	got, err := appskill.Edit(c.Request.Context(), appskill.EditDeps{ListDeps: s.listDeps, Budget: s.decideDeps.Budget}, appskill.EditInput{
		ID: id, Digest: body.Digest, File: body.File, Workspace: c.Query("workspace"),
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := proposalRead{
		ID: got.ID, Op: got.Op, Kind: got.Kind, Name: got.Name, Target: got.Target,
		Root: got.Root, Level: got.Level, Description: got.Description, Reason: got.Reason,
		Evidence:        proposalEvidence{Kind: got.EvidenceKind, Quote: got.Evidence},
		Open:            got.Open,
		StaleCause:      got.StaleCause,
		Unreadable:      got.Unreadable,
		UnreadableCause: got.UnreadableCause,
	}
	if !got.EvidenceAt.IsZero() {
		at := got.EvidenceAt
		out.Evidence.Date = &at
	}
	if !got.Unreadable {
		out.File = got.File
		out.Digest = got.Digest
	}
	c.JSON(200, out)
}

// decide carries out one owner decision. Accept writes the skill and requires
// the digest the read returned. Dismiss records only the decision, and it
// needs a reason: that reason is how the owner teaches the loop. A digest on
// a dismissal is ignored. A proposal that was already decided answers 409.
func (s *server) decide(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
		Level  string `json:"level"`
		Reason string `json:"reason"`
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	err := appskill.Decide(c.Request.Context(), s.decideDeps, appskill.DecideInput{
		ID: id, Action: body.Action, Level: body.Level, Reason: body.Reason, Digest: body.Digest,
		Workspace: c.Query("workspace"), Now: time.Now(),
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

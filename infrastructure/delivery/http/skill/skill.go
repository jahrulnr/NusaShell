// Package skill is the Skills-page HTTP boundary: the joined catalog the
// page lists, one skill's preview, and the owner's delete of a learned
// skill or of the whole learned library. The wire carries projections
// only — a delete names the disk digest the page showed, so the owner
// decides on bytes they have seen.
package skill

import (
	"strings"

	"github.com/gin-gonic/gin"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Deps are the ports the Skills page reads and deletes through. Catalog,
// Learned, and Resources are required: a nil one leaves every route
// unregistered, so a surface missing a port never answers half-wired. Log
// is optional — nil answers the deletes without an audit line.
type Deps struct {
	Catalog   drepo.Skills
	Learned   drepo.LearnedSkills
	Resources drepo.SkillResources
	Log       drepo.Logger
}

// Register mounts the routes under /api. The workspace query parameter
// selects the workspace skill root the catalog joins — empty means no
// workspace root, which is a page of the other roots.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Catalog == nil || d.Learned == nil || d.Resources == nil {
		return
	}
	s := &server{
		listDeps: appskill.ListDeps{Catalog: d.Catalog, Learned: d.Learned},
		readDeps: appskill.ReadDeps{
			ListDeps:  appskill.ListDeps{Catalog: d.Catalog, Learned: d.Learned},
			Resources: d.Resources,
		},
		deleteDeps: appskill.DeleteDeps{Catalog: d.Catalog, Learned: d.Learned, Log: d.Log},
		resets:     appskill.ResetDeps{Learned: d.Learned, Log: d.Log},
	}
	api.GET("/skills", s.list)
	api.DELETE("/skills", s.reset)
	api.GET("/skills/:name", s.readSkill)
	api.GET("/skills/:name/files/*path", s.readSkillFile)
	api.DELETE("/skills/:name", s.delete)
}

type server struct {
	listDeps   appskill.ListDeps
	readDeps   appskill.ReadDeps
	deleteDeps appskill.DeleteDeps
	resets     appskill.ResetDeps
}

// row is the wire shape of one Skills-page line: the catalog entry the
// owner reads, joined with the display group its source root belongs to.
// Digest is the whole SKILL.md on disk — the value a delete must send
// back unchanged.
type row struct {
	Name        string `json:"name"`
	Command     bool   `json:"command,omitempty"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Group       string `json:"group"`
	Path        string `json:"path"`
	Digest      string `json:"digest"`
}

// learnedBlock is the wire shape of the learned root's report: its
// absolute path and how many folders it holds — hidden ones excluded.
type learnedBlock struct {
	Dir   string `json:"dir"`
	Count int    `json:"count"`
}

// skillsPage is the GET /api/skills answer: one page of rows, the counts
// the page's filter chrome reads, the diagnostics, and the learned root's
// report.
type skillsPage struct {
	Data        []row          `json:"data"`
	Total       int            `json:"total"`
	Catalog     int            `json:"catalog"`
	Counts      map[string]int `json:"counts"`
	Offset      int            `json:"offset"`
	Limit       int            `json:"limit"`
	Diagnostics []string       `json:"diagnostics"`
	Learned     learnedBlock   `json:"learned"`
}

// list answers one page of the catalog: the rows matching q and group in
// the server's group-then-name order, the filtered and unfiltered counts,
// the diagnostics, and the learned root's report. Reading writes nothing.
func (s *server) list(c *gin.Context) {
	offset, limit, ok := transport.ParsePageParams(c, 100, 200)
	if !ok {
		return
	}
	groups, ok := skillGroupParams(c)
	if !ok {
		return
	}
	listing, err := appskill.ListPage(c.Request.Context(), s.listDeps, c.Query("workspace"), appskill.SkillQuery{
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
			Name:        r.Name,
			Command:     r.Command,
			Description: r.Description,
			Source:      r.Source,
			Group:       r.Group,
			Path:        r.Path,
			Digest:      r.Digest,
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
	c.JSON(200, skillsPage{
		Data:        rows,
		Total:       listing.Total,
		Catalog:     listing.CatalogRows,
		Counts:      counts,
		Offset:      listing.Offset,
		Limit:       listing.Limit,
		Diagnostics: diagnostics,
		Learned: learnedBlock{
			Dir:   listing.Learned.Dir,
			Count: listing.Learned.Count,
		},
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

// reset wipes the whole learned library: every folder in the nusashell
// root. Owner, builtin, plugin, and workspace roots are never touched, so
// a name another root holds simply becomes visible again. The answer is
// how many folders went; an empty library answers 200 and 0.
func (s *server) reset(c *gin.Context) {
	removed, err := appskill.ResetLearned(c.Request.Context(), s.resets)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"removedSkills": removed})
}

// skillRead is the GET /api/skills/{name} answer: the row's identity
// fields the list endpoint reports — digest included, the value a delete
// sends back — the expanded source body, the declared frontmatter keys
// beyond name and description, and the resolved directory's tree — one
// file for a plugin command row, which sets command.
type skillRead struct {
	Name        string                `json:"name"`
	Command     bool                  `json:"command,omitempty"`
	Description string                `json:"description"`
	Source      string                `json:"source"`
	Digest      string                `json:"digest"`
	Body        string                `json:"body"`
	Frontmatter []drepo.SkillField    `json:"frontmatter"`
	Tree        []drepo.SkillResource `json:"tree"`
	Truncated   bool                  `json:"truncated"`
}

// readSkill returns one catalog entry for the Skills page's preview: the
// same row projection the list reports, the expanded body, the
// server-parsed extra frontmatter keys, and the resolved directory's tree
// metadata. Reading writes nothing.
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

// delete removes one learned skill. The body carries the digest of the
// file the owner read; the use case resolves the effective row first —
// an unknown name is 404, a skill of another root 400, a file that moved
// since the page loaded 409 — and the learned root removes the folder.
func (s *server) delete(c *gin.Context) {
	var body struct {
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := appskill.DeleteLearned(c.Request.Context(), s.deleteDeps, appskill.DeleteInput{
		Name: c.Param("name"), Digest: body.Digest, Workspace: c.Query("workspace"),
	}); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

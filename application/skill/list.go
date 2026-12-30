package skill

import (
	"context"
	"fmt"
	"sort"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ListDeps are the reads the Skills page joins: the effective catalog and
// the learned root's own report. Both are read once per page.
type ListDeps struct {
	Catalog repository.Skills
	Learned repository.LearnedSkills
}

// SkillRow is one line of the Skills page.
type SkillRow struct {
	Name        string
	Command     bool
	Description string
	Source      string
	// Group is the catalog display group the source root belongs to —
	// learned, owner, builtin, or plugin — derived by enum.SkillRoot.Group.
	Group string
	Path  string
	// Digest is the digest of the whole SKILL.md on disk — the bytes the
	// page is showing the owner, and the one a delete must send back.
	Digest string
}

// SkillPage is the whole page: every live catalog row, sorted by group rank
// then name, plus the catalog's own diagnostics and the learned root's
// report.
type SkillPage struct {
	Rows        []SkillRow
	Diagnostics []string
	Learned     LearnedInfo
}

// List joins the page. A failed read fails the page: a half-joined list
// would show rows the owner would act on as if they were true.
func List(ctx context.Context, deps ListDeps, workspace string) (SkillPage, error) {
	catalog, err := deps.Catalog.List(ctx, workspace)
	if err != nil {
		return SkillPage{}, err
	}
	learned, err := learnedInfo(ctx, deps.Learned)
	if err != nil {
		return SkillPage{}, err
	}
	page := SkillPage{Rows: make([]SkillRow, 0, len(catalog.Skills)), Diagnostics: catalog.Diagnostics, Learned: learned}
	for _, s := range catalog.Skills {
		page.Rows = append(page.Rows, SkillRow{
			Name:        s.Name,
			Command:     s.Command,
			Description: s.Description,
			Source:      s.Source,
			Group:       string(enum.SkillRoot(s.Source).Group()),
			Path:        s.Path,
			Digest:      s.Digest,
		})
	}
	// The catalog port does not promise an order; the page and its tests get
	// one anyway: group rank, then name, so a page is never a mix of groups
	// out of order.
	sort.Slice(page.Rows, func(i, j int) bool {
		a, b := page.Rows[i], page.Rows[j]
		if ra, rb := enum.SkillGroup(a.Group).Rank(), enum.SkillGroup(b.Group).Rank(); ra != rb {
			return ra < rb
		}
		return a.Name < b.Name
	})
	return page, nil
}

// ReadDeps are the reads one skill preview needs on top of the page join:
// the same ListDeps List uses — so the row is the projection the list
// endpoint reports — plus the resource port that lists the resolved
// directory's tree.
type ReadDeps struct {
	ListDeps
	Resources repository.SkillResources
}

// SkillDetail is one catalog entry as the Skills page's preview reads it:
// the row List would show for it, the expanded source the catalog read
// returns (plugin variables expanded, sensitive values as the catalog
// expands them), the declared frontmatter keys beyond name and description,
// and the resolved directory's tree — one file for a plugin command row.
type SkillDetail struct {
	Row         SkillRow
	Body        string
	Frontmatter []repository.SkillField
	Tree        repository.SkillResourceList
}

// ReadSkill answers one skill's preview. The row comes from the same join
// List runs; a name the catalog does not carry is not found. Reading writes
// nothing.
func ReadSkill(ctx context.Context, deps ReadDeps, workspace, name string) (SkillDetail, error) {
	page, err := List(ctx, deps.ListDeps, workspace)
	if err != nil {
		return SkillDetail{}, err
	}
	var row *SkillRow
	for i := range page.Rows {
		if page.Rows[i].Name == name {
			row = &page.Rows[i]
			break
		}
	}
	if row == nil {
		return SkillDetail{}, apperror.NewNotFoundError("skill "+name, nil)
	}
	skill, body, err := deps.Catalog.Read(ctx, workspace, name)
	if err != nil {
		return SkillDetail{}, err
	}
	tree, err := deps.Resources.ListResources(ctx, workspace, name)
	if err != nil {
		return SkillDetail{}, err
	}
	return SkillDetail{Row: *row, Body: body, Frontmatter: skill.Frontmatter, Tree: tree}, nil
}

// SkillFileRead is one supporting file's content for the preview: the tree
// path it answered for, the UTF-8 text, and whether the content was cut.
// A file the tree marks text or markdown always reads whole — the resource
// port refuses anything past the preview bound — so Truncated is false
// today and stays on the wire for the contract.
type SkillFileRead struct {
	Path      string
	Content   string
	Truncated bool
}

// ReadSkillFile answers one supporting file's text. The tree is the
// authority on what may be read: a path the tree does not list is not
// found — a symlink escape never reaches it — and a file whose preview
// class is binary or oversize, or a directory, is refused as an invalid
// argument rather than served. Only then does the resource port read,
// which confines the path inside the resolved skill directory again.
func ReadSkillFile(ctx context.Context, deps ReadDeps, workspace, name, path string) (SkillFileRead, error) {
	detail, err := ReadSkill(ctx, deps, workspace, name)
	if err != nil {
		return SkillFileRead{}, err
	}
	var node *repository.SkillResource
	for i := range detail.Tree.Resources {
		if detail.Tree.Resources[i].Path == path {
			node = &detail.Tree.Resources[i]
			break
		}
	}
	if node == nil {
		return SkillFileRead{}, apperror.NewNotFoundError("skill file "+path, nil)
	}
	if node.Kind != repository.SkillResourceFile ||
		(node.Preview != repository.SkillPreviewText && node.Preview != repository.SkillPreviewMarkdown) {
		return SkillFileRead{}, apperror.New(apperror.StatusBadRequest,
			fmt.Sprintf("skill file %q is not a readable text file", path), nil)
	}
	// A plugin command row's one file is the command itself: it has no
	// directory for the resource port to confine to, and the read endpoint
	// already serves its expanded source as the body.
	if detail.Row.Command {
		return SkillFileRead{Path: node.Path, Content: detail.Body}, nil
	}
	content, err := deps.Resources.ReadResource(ctx, workspace, name, path)
	if err != nil {
		return SkillFileRead{}, err
	}
	return SkillFileRead{Path: node.Path, Content: content}, nil
}

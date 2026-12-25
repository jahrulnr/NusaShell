package skill

import (
	"context"
	"fmt"
	"sort"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ListDeps are the reads the Skills page joins. The catalog, the ownership
// rows, and the changes still pending — an apply in flight, or one a crash
// left — are each read once — the join lives in
// memory. Folders, when set, is read once beside them so a name live in
// another workspace is stale here too. The catalog read covers every
// workspace root without repeating the fixed roots.
type ListDeps struct {
	Catalog   repository.Skills
	Ownership repository.SkillOwnership
	Proposals repository.SkillProposals
	Folders   SkillFolders
	// Writer renders a pending create's document, so a leftover of the loop's
	// own write reads as open. Nil means no file is read that way.
	Writer repository.SkillWriter
	// Budget is the learned-skill byte budget — the owner's
	// skills.catalog_max_bytes, the value validation and apply enforce. The page
	// reports what the learned rows it shows leave of it.
	Budget int
	// Deletions drops the ownership rows of learned skills whose files were
	// deleted outside NusaShell before the page joins; nil skips the cleanup.
	Deletions repository.SkillDeletions
	// Library is the shared write gate the cleanup runs under; nil runs it
	// ungated.
	Library *LibraryWrites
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
	// Digest is the digest of the whole file on disk — the bytes the page is
	// showing the owner, and the ones MoveLevel compares a move against.
	Digest string
	// Level is who may change the skill now, user or agent: the row's level
	// while the row describes the file on disk, user otherwise (see
	// aggregate.SkillStandingOf). A skill with no ownership row is the
	// owner's, and a row never speaks for an entry of another root: a
	// builtin, global or workspace file is the owner's whatever a doctored
	// or stale row says, because the loop cannot write it there.
	Level string
	// Tracked reports that an ownership row exists for the skill.
	Tracked bool
	// Changed is true exactly when ChangedCause is not empty: the file is
	// not the one the row describes, so the row's level no longer applies.
	Changed bool
	// ChangedCause is empty when Changed is false. When Changed is true it
	// is one of the two contract sentences: the loop wrote the file and the
	// change was not recorded, or the file changed since the row was written.
	ChangedCause string
}

// SkillCatalogBudget is what the page says about the learned-skill byte budget.
// Limit is the owner's, Used what the learned rows on the page count toward it,
// and Remaining what is left. A zero Limit means the owner set none: the
// validator then refuses every draft, and the page says so instead of showing a
// remainder against a budget that does not exist.
type SkillCatalogBudget struct {
	Limit     int
	Used      int
	Remaining int
}

// SkillPage is the whole page: every live catalog row joined with its level,
// sorted by group rank then name, plus the catalog's own diagnostics, one
// for each ownership row whose file no longer reads as a skill, the learned-skill
// byte budget as the rows shown leave it, and how many rows are the owner's own
// skills — listed, but not counted toward the budget.
type SkillPage struct {
	Rows        []SkillRow
	Diagnostics []string
	Catalog     SkillCatalogBudget
	UserSkills  int
}

// List joins the page. A failed read fails the page: a half-joined list would
// show levels or counts the owner would act on as if they were true.
func List(ctx context.Context, deps ListDeps, workspace string) (SkillPage, error) {
	catalog, taken, err := catalogView(ctx, deps.Catalog, deps.Folders, workspace)
	if err != nil {
		return SkillPage{}, err
	}
	rows, err := deps.Ownership.List(ctx)
	if err != nil {
		return SkillPage{}, err
	}
	pending, err := deps.Proposals.Pending(ctx)
	if err != nil {
		return SkillPage{}, err
	}
	// An applying row's file is the loop's write too — the page names it the
	// same way a pending leftover is named while recovery settles it.
	applying, err := deps.Proposals.Applying(ctx, recordedChangesScan)
	if err != nil {
		return SkillPage{}, err
	}
	open := append(pending, applying...)
	state, err := newLearnedState(catalog.Skills, rows, taken).withOwnDocs(deps.Writer, open)
	if err != nil {
		return SkillPage{}, err
	}
	page := SkillPage{Rows: make([]SkillRow, 0, len(catalog.Skills)), Diagnostics: catalog.Diagnostics}
	for _, s := range catalog.Skills {
		standing := aggregate.SkillStanding{Level: enum.SkillLevelUser}
		if s.Source == string(enum.SkillRootNusashell) {
			standing = aggregate.SkillStandingOf(state.rows[s.Name], s.Digest)
		}
		page.Rows = append(page.Rows, SkillRow{
			Name:         s.Name,
			Command:      s.Command,
			Description:  s.Description,
			Source:       s.Source,
			Group:        string(enum.SkillRoot(s.Source).Group()),
			Path:         s.Path,
			Digest:       s.Digest,
			Level:        string(standing.Level),
			Tracked:      standing.Tracked,
			Changed:      standing.Changed,
			ChangedCause: skillChangedCause(standing, s.Name, open, state.own),
		})
	}
	// A row whose file no longer reads as a skill is listed nowhere else, and
	// the owner could not see that the loop still holds the name. Only a name
	// no skill carries counts: a builtin, global, or workspace file of the
	// same name, including one in another workspace folder, is the live
	// skill, and the validator refuses that name either way.
	var orphans []string
	for _, name := range learnedNames(rows) {
		if _, carried := taken[name]; !carried {
			orphans = append(orphans, name)
		}
	}
	sort.Strings(orphans)
	for _, name := range orphans {
		page.Diagnostics = append(page.Diagnostics, fmt.Sprintf("the name %q is still owned by the loop, but its file no longer reads as a skill", name))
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
	// Only learned rows count toward the budget — the same rule the validator
	// applies — so the remainder the page shows is the one the next draft is
	// judged against. The owner's own rows are counted apart, not budgeted.
	used := 0
	for _, r := range page.Rows {
		used += aggregate.LearnedCatalogBytes(enum.SkillRoot(r.Source), r.Name, r.Description)
		if enum.SkillRoot(r.Source) != enum.SkillRootNusashell {
			page.UserSkills++
		}
	}
	page.Catalog = SkillCatalogBudget{Limit: deps.Budget, Used: used, Remaining: max(0, deps.Budget-used)}
	return page, nil
}

// The two sentences a skills row may write in changedCause. The loop sentence
// is the same fact staleCause uses when the file is the loop's own leftover.
const (
	changedCauseLoop = "the loop wrote this skill's file, but the change was not recorded"
	changedCauseRow  = "the skill's file changed since its row was written"
)

// ReadDeps are the reads one skill preview needs on top of the page join:
// the same ListDeps List uses — so the row's level is the projection the
// list endpoint reports, not a second rule — plus the resource port that
// lists the resolved directory's tree.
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
// List runs, so level, tracked, and changed mean exactly what the list
// shows; a name the catalog does not carry is not found. Reading writes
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

// skillChangedCause is empty exactly when the row still describes the file.
// A changed file that is the loop's unrecorded write takes that sentence;
// every other change takes the row sentence and does not say who edited it.
func skillChangedCause(standing aggregate.SkillStanding, name string, pending []*aggregate.SkillProposal, own map[string]bool) string {
	if !standing.Changed {
		return ""
	}
	for _, p := range pending {
		if p.Name() == name && own[p.ID()] {
			return changedCauseLoop
		}
	}
	return changedCauseRow
}

// learnedNow reads the catalog and the ownership rows once and joins them the way
// the page and the queue do, so a decision is judged by the rule the owner sees.
// pending is the proposals the caller is judging; each create among them is
// checked for the loop's own leftover.
func learnedNow(ctx context.Context, skills repository.Skills, folders SkillFolders, owners repository.SkillOwnership, writer repository.SkillWriter, workspace string, pending []*aggregate.SkillProposal) (learnedState, error) {
	catalog, taken, err := catalogView(ctx, skills, folders, workspace)
	if err != nil {
		return learnedState{}, err
	}
	rows, err := owners.List(ctx)
	if err != nil {
		return learnedState{}, err
	}
	return newLearnedState(catalog.Skills, rows, taken).withOwnDocs(writer, pending)
}

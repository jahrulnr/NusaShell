package skill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The doubles count their reads: the join is a constant number of queries
// whatever the catalog holds, and the counts are what prove it — a join that
// went one-per-row would show up here as ownership calls tracking the number
// of skills.
type fixedCatalog struct {
	skills      []repository.Skill
	diagnostics []string
	calls       int
	// elsewhere names a skill live only in some other workspace folder.
	elsewhere map[string]string
	// readSkill/readBody are what Read answers for the preview tests.
	readSkill repository.Skill
	readBody  string
}

func (f *fixedCatalog) List(ctx context.Context, workspace string) (repository.SkillCatalog, error) {
	f.calls++
	return repository.SkillCatalog{Skills: f.skills, Diagnostics: f.diagnostics}, nil
}
func (f *fixedCatalog) ListAcross(ctx context.Context, focus string, others []string) (repository.SkillCatalog, map[string]string, error) {
	cat, err := f.List(ctx, focus)
	if err != nil {
		return cat, nil, err
	}
	taken := map[string]string{}
	for _, s := range cat.Skills {
		if _, ok := taken[s.Name]; !ok {
			taken[s.Name] = s.Source
		}
	}
	for name, root := range f.elsewhere {
		if _, ok := taken[name]; !ok {
			taken[name] = root
		}
	}
	return cat, taken, nil
}
func (f *fixedCatalog) Read(ctx context.Context, workspace, name string) (repository.Skill, string, error) {
	for _, s := range f.skills {
		if s.Name == name {
			return f.readSkill, f.readBody, nil
		}
	}
	return repository.Skill{}, "", nil
}

// fixedResources answers the tree and one file read the preview tests
// script; calls and lastPath prove which path the use case asked for.
type fixedResources struct {
	list     repository.SkillResourceList
	text     string
	err      error
	calls    int
	lastPath string
}

func (f *fixedResources) ReadResource(_ context.Context, _, _, path string) (string, error) {
	f.calls++
	f.lastPath = path
	return f.text, f.err
}
func (f *fixedResources) ListResources(context.Context, string, string) (repository.SkillResourceList, error) {
	return f.list, nil
}

type countedOwnership struct {
	w     *decideWorld
	calls int
}

func (c *countedOwnership) Get(ctx context.Context, root enum.SkillRoot, name string) (*aggregate.SkillOwnership, error) {
	return decideOwnership{c.w}.Get(ctx, root, name)
}
func (c *countedOwnership) List(ctx context.Context) ([]*aggregate.SkillOwnership, error) {
	c.calls++
	return decideOwnership{c.w}.List(ctx)
}
func (c *countedOwnership) Save(ctx context.Context, o *aggregate.SkillOwnership, expectDigest string) error {
	return decideOwnership{c.w}.Save(ctx, o, expectDigest)
}

type countedProposals struct {
	w     *decideWorld
	calls int
}

func (c *countedProposals) Add(ctx context.Context, p *aggregate.SkillProposal) error {
	return decideProposals{c.w}.Add(ctx, p)
}
func (c *countedProposals) Get(ctx context.Context, id string) (*aggregate.SkillProposal, error) {
	return decideProposals{c.w}.Get(ctx, id)
}
func (c *countedProposals) Pending(ctx context.Context) ([]*aggregate.SkillProposal, error) {
	c.calls++
	return decideProposals{c.w}.Pending(ctx)
}
func (c *countedProposals) Applying(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	return decideProposals{c.w}.Applying(ctx, limit)
}
func (c *countedProposals) Changes(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	return decideProposals{c.w}.Changes(ctx, limit)
}
func (c *countedProposals) Seen(ctx context.Context, name string, op enum.SkillProposalOp, since time.Time) (bool, error) {
	return decideProposals{c.w}.Seen(ctx, name, op, since)
}
func (c *countedProposals) Declined(ctx context.Context, since time.Time, limit int) ([]*aggregate.SkillProposal, error) {
	return decideProposals{c.w}.Declined(ctx, since, limit)
}

func listSetup() (*decideWorld, *fixedCatalog, *countedOwnership, *countedProposals, ListDeps) {
	w := &decideWorld{
		proposals: map[string]*aggregate.SkillProposal{},
		rows:      map[string]*aggregate.SkillOwnership{},
		files:     map[string]string{},
	}
	catalog := &fixedCatalog{}
	ownership := &countedOwnership{w: w}
	proposals := &countedProposals{w: w}
	deps := ListDeps{Catalog: catalog, Ownership: ownership, Proposals: proposals}
	return w, catalog, ownership, proposals, deps
}

func listProposal(t *testing.T, id, name string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: name, Description: "Use when writing " + name,
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal %s: %v", id, err)
	}
	return p
}

func TestListJoinsLevelsInOnePass(t *testing.T) {
	w, catalog, ownership, proposals, deps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell", Path: "/n/release-notes/SKILL.md", Digest: "rd1"},
		{Name: "deploy-day", Description: "Use when deploying", Source: "nusashell", Path: "/n/deploy-day/SKILL.md", Digest: "dd1"},
		{Name: "coding-workflow", Description: "Use when changing code", Source: "builtin", Path: "/b/coding-workflow/SKILL.md", Digest: "bd1"},
	}
	catalog.diagnostics = []string{"/broken/root: unreadable"}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "rd1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/release-notes"] = row
	// A row planted on a builtin's name must not speak for it: the loop
	// cannot write a builtin whatever the database says.
	doctored, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "coding-workflow", enum.SkillLevelAgent, "bd1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/coding-workflow"] = doctored
	w.proposals["p1"] = listProposal(t, "p1", "release-notes")
	w.proposals["p2"] = listProposal(t, "p2", "release-notes")
	w.proposals["p3"] = listProposal(t, "p3", "fresh-idea")

	page, err := List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if catalog.calls != 1 || ownership.calls != 1 || proposals.calls != 1 {
		t.Fatalf("the join reads: catalog %d, ownership %d, proposals %d; want 1 each — one per row is the shape the page forbids",
			catalog.calls, ownership.calls, proposals.calls)
	}
	if len(page.Diagnostics) != 1 || page.Diagnostics[0] != "/broken/root: unreadable" {
		t.Errorf("diagnostics did not pass through: %v", page.Diagnostics)
	}
	if len(page.Rows) != 3 {
		t.Fatalf("rows = %d, want the 3 live skills", len(page.Rows))
	}
	// The page orders by display group — learned before builtin — and by
	// name inside each group.
	if page.Rows[0].Name != "deploy-day" || page.Rows[1].Name != "release-notes" || page.Rows[2].Name != "coding-workflow" {
		t.Errorf("the page is not sorted by group then name: %s, %s, %s", page.Rows[0].Name, page.Rows[1].Name, page.Rows[2].Name)
	}
	byName := map[string]SkillRow{}
	for _, r := range page.Rows {
		byName[r.Name] = r
	}
	if r := byName["release-notes"]; r.Level != "agent" || r.Digest != "rd1" || r.Source != "nusashell" || r.Path != "/n/release-notes/SKILL.md" || r.Description != "Use when writing release notes" {
		t.Errorf("release-notes joined as %+v", r)
	}
	if r := byName["deploy-day"]; r.Level != "user" {
		t.Errorf("a learned skill with no row must show user: %+v", r)
	}
	if r := byName["coding-workflow"]; r.Level != "user" {
		t.Errorf("a doctored row made a builtin answer as agent: %+v", r)
	}
	if _, ok := byName["fresh-idea"]; ok {
		t.Error("a pending proposal for a name that is not live grew a page row")
	}
}

// An ownership row whose file no longer reads as a skill is no page row: the owner could not act on
// it there, so the page says in a diagnostic that the loop still holds the name.
// A row planted on a name a builtin carries is not one; the builtin is the skill.
func TestAnOrphanRowIsADiagnosticNotARow(t *testing.T) {
	w, catalog, _, _, deps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell", Path: "/n/release-notes/SKILL.md", Digest: "rd1"},
		{Name: "coding-workflow", Description: "Use when changing code", Source: "builtin", Path: "/b/coding-workflow/SKILL.md", Digest: "bd1"},
	}
	for _, name := range []string{"release-notes", "ghost-skill", "coding-workflow"} {
		row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, "rd1")
		if err != nil {
			t.Fatal(err)
		}
		w.rows["nusashell/"+name] = row
	}
	page, err := List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := `the name "ghost-skill" is still owned by the loop, but its file no longer reads as a skill`
	if len(page.Diagnostics) != 1 || page.Diagnostics[0] != want {
		t.Errorf("diagnostics = %q, want exactly %q", page.Diagnostics, want)
	}
	if len(page.Rows) != 2 {
		t.Errorf("rows = %d, want the two live skills and no row for the orphan", len(page.Rows))
	}
}

// A create whose name is live only in another workspace is not a row of this
// page — that folder's skill is not the skill here.
func TestListLabelsACreateTakenOnlyInAnotherWorkspace(t *testing.T) {
	w, catalog, _, _, deps := listSetup()
	catalog.skills = []repository.Skill{{
		Name: "coding-workflow", Description: "Use when changing code", Source: "builtin",
		Path: "/b/coding-workflow/SKILL.md", Digest: "bd1",
	}}
	catalog.elsewhere = map[string]string{"release-notes": "workspace"}
	w.proposals["p"] = listProposal(t, "p", "release-notes")

	page, err := List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Name != "coding-workflow" {
		t.Fatalf("rows = %+v, want only this workspace's catalog", page.Rows)
	}
	if len(page.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %q, want none: the name is live in another workspace", page.Diagnostics)
	}
}

// An ownership row whose file is gone is not an orphan when another workspace
// folder still has a skill of that name. The file here is not the skill.
func TestANameLiveInAnotherWorkspaceIsNotAnOrphan(t *testing.T) {
	w, catalog, _, _, deps := listSetup()
	catalog.elsewhere = map[string]string{"release-notes": "workspace"}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "rd1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/release-notes"] = row
	page, err := List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %q, want none", page.Diagnostics)
	}
}

// The page counts only the learned rows toward the learned-skill budget and
// reports what the owner's limit leaves; the owner's own rows are listed apart
// and counted by number only. An unset budget reports a zero limit and a zero
// remainder, never a negative one.
func TestListReportsTheCatalogBudget(t *testing.T) {
	_, catalog, _, _, deps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell"},
		{Name: "deploy-day", Description: "Use when deploying", Source: "nusashell"},
		{Name: "coding-workflow", Description: strings.Repeat("c", 3000), Source: "builtin"},
	}
	used := len("release-notes") + len("Use when writing release notes") +
		len("deploy-day") + len("Use when deploying")
	deps.Budget = used + 100
	page, err := List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if page.Catalog.Limit != used+100 || page.Catalog.Used != used || page.Catalog.Remaining != 100 {
		t.Errorf("catalog = %+v, want limit %d, used %d, remaining 100", page.Catalog, used+100, used)
	}
	if page.UserSkills != 1 {
		t.Errorf("user skills = %d, want the one builtin row counted apart", page.UserSkills)
	}
	deps.Budget = 0
	page, err = List(context.Background(), deps, "/ws")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if page.Catalog.Limit != 0 || page.Catalog.Remaining != 0 {
		t.Errorf("an unset budget reported %+v, want limit 0 and remaining 0", page.Catalog)
	}
}

// The preview read joins the same page projection List runs, so the row's
// level is the list's answer, and adds the catalog's expanded body, the
// parsed extra frontmatter keys, and the resolved tree.
func TestReadSkillAssemblesThePreview(t *testing.T) {
	w, catalog, _, _, listDeps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell", Path: "/n/release-notes/SKILL.md", Digest: "rd1"},
	}
	catalog.readSkill = repository.Skill{
		Name: "release-notes", Frontmatter: []repository.SkillField{{Key: "metadata", Value: `{"a":1}`}},
	}
	catalog.readBody = "---\nname: release-notes\n---\nbody"
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "rd1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/release-notes"] = row
	resources := &fixedResources{list: repository.SkillResourceList{Resources: []repository.SkillResource{
		{Path: "SKILL.md", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewMarkdown},
		{Path: "references", Kind: repository.SkillResourceDir},
	}}}
	detail, err := ReadSkill(context.Background(), ReadDeps{ListDeps: listDeps, Resources: resources}, "", "release-notes")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if detail.Row.Level != "agent" || detail.Row.Name != "release-notes" {
		t.Errorf("the row is not the list's: %+v", detail.Row)
	}
	if detail.Body != catalog.readBody || len(detail.Frontmatter) != 1 || detail.Frontmatter[0].Key != "metadata" {
		t.Errorf("detail = %+v", detail)
	}
	if len(detail.Tree.Resources) != 2 {
		t.Errorf("tree = %+v", detail.Tree.Resources)
	}
	// A name the catalog does not carry is not found.
	if _, err := ReadSkill(context.Background(), ReadDeps{ListDeps: listDeps, Resources: resources}, "", "ghost"); apperror.As(err).StatusCode() != 404 {
		t.Errorf("an unknown skill answered %v, want 404", err)
	}
}

// The tree is the authority on what a file read may serve: only a listed
// text or markdown file reads through the resource port; a path the tree
// does not list — traversal included — is not found, and a directory or a
// binary/oversize node is an invalid argument.
func TestReadSkillFileReadsOnlyListedText(t *testing.T) {
	_, catalog, _, _, listDeps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "demo", Description: "d", Source: "nusashell", Path: "/n/demo/SKILL.md", Digest: "d1"},
	}
	catalog.readSkill = repository.Skill{Name: "demo"}
	catalog.readBody = "body"
	resources := &fixedResources{
		list: repository.SkillResourceList{Resources: []repository.SkillResource{
			{Path: "SKILL.md", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewMarkdown},
			{Path: "references", Kind: repository.SkillResourceDir},
			{Path: "references/guide.md", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewMarkdown},
			{Path: "references/blob.bin", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewBinary},
			{Path: "references/big.txt", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewOversize},
		}},
		text: "guide text",
	}
	deps := ReadDeps{ListDeps: listDeps, Resources: resources}

	got, err := ReadSkillFile(context.Background(), deps, "", "demo", "references/guide.md")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Content != "guide text" || got.Path != "references/guide.md" || got.Truncated {
		t.Errorf("file read = %+v", got)
	}
	if resources.lastPath != "references/guide.md" {
		t.Errorf("the resource port was asked for %q", resources.lastPath)
	}
	for _, c := range []struct {
		path string
		code int
	}{
		{"references/blob.bin", 400},
		{"references/big.txt", 400},
		{"references", 400},
		{"references/missing.md", 404},
		{"references/../../SKILL.md", 404},
		{"../SKILL.md", 404},
	} {
		if _, err := ReadSkillFile(context.Background(), deps, "", "demo", c.path); apperror.As(err).StatusCode() != c.code {
			t.Errorf("path %q answered %v, want %d", c.path, err, c.code)
		}
	}
	// A refused read never reaches the resource port.
	if resources.calls != 1 {
		t.Errorf("the resource port ran %d times, want only the one allowed read", resources.calls)
	}
}

// A plugin command row's one tree file is the command itself: there is no
// directory for the resource port, so the read answers the same expanded
// source the preview's body carries.
func TestReadSkillFileOfACommandRowAnswersItsBody(t *testing.T) {
	_, catalog, _, _, listDeps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "demo:deploy", Description: "d", Source: "plugin", Command: true, Path: "/p/deploy.md", Digest: "d1"},
	}
	catalog.readSkill = repository.Skill{Name: "demo:deploy"}
	catalog.readBody = "the command body"
	resources := &fixedResources{list: repository.SkillResourceList{Resources: []repository.SkillResource{
		{Path: "deploy.md", Kind: repository.SkillResourceFile, Preview: repository.SkillPreviewMarkdown},
	}}}
	deps := ReadDeps{ListDeps: listDeps, Resources: resources}
	got, err := ReadSkillFile(context.Background(), deps, "", "demo:deploy", "deploy.md")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Content != "the command body" {
		t.Errorf("command file content = %q", got.Content)
	}
	if resources.calls != 0 {
		t.Error("a command row reached the resource port, which has no directory to confine to")
	}
}

package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The paged list's contract, end to end: the filter, the counts, the
// window, and the budget all read the way docs/api/contract.md says.

type pageDoc struct {
	Data        []map[string]any `json:"data"`
	Total       int              `json:"total"`
	Catalog     int              `json:"catalog"`
	Counts      map[string]int   `json:"counts"`
	Offset      int              `json:"offset"`
	Limit       int              `json:"limit"`
	Diagnostics []string         `json:"diagnostics"`
	Budget      pageBudget       `json:"budget"`
}

func pageOf(t *testing.T, rec *httptest.ResponseRecorder) pageDoc {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the page answered %d: %s", rec.Code, rec.Body)
	}
	var doc pageDoc
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the page is not JSON: %v — %s", err, rec.Body)
	}
	if doc.Data == nil {
		t.Error("data must be an array, not null")
	}
	if doc.Counts == nil {
		t.Error("counts must be an object, not null")
	}
	return doc
}

func rowNames(rows []map[string]any) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row["name"].(string)
	}
	return names
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// writeCatalogSkills drops n skills named prefix-000… into root, each a
// real SKILL.md the catalog scan reads.
func writeCatalogSkills(t *testing.T, root, prefix string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		writeSkillFile(t, root, fmt.Sprintf("%s-%03d", prefix, i), "Use when testing", "## Steps")
	}
}

func TestListDefaultsToTheFirstPage(t *testing.T) {
	nusashell := t.TempDir()
	r, _ := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	writeCatalogSkills(t, nusashell, "s", 105)

	doc := pageOf(t, get(t, r, "/api/skills"))
	want := make([]string, 100)
	for i := range want {
		want[i] = fmt.Sprintf("s-%03d", i)
	}
	if got := rowNames(doc.Data); !equalStrings(got, want) {
		t.Fatalf("the default page is not the first 100 rows by name: %d rows, first %v", len(got), got[:min(3, len(got))])
	}
	if doc.Total != 105 || doc.Catalog != 105 {
		t.Errorf("total/catalog = %d/%d, want 105/105", doc.Total, doc.Catalog)
	}
	if doc.Offset != 0 || doc.Limit != 100 {
		t.Errorf("offset/limit = %d/%d, want the defaults 0/100", doc.Offset, doc.Limit)
	}
}

func TestListWindowsTheNameOrder(t *testing.T) {
	nusashell := t.TempDir()
	r, _ := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	writeCatalogSkills(t, nusashell, "s", 105)

	doc := pageOf(t, get(t, r, "/api/skills?offset=2&limit=2"))
	if got, want := rowNames(doc.Data), []string{"s-002", "s-003"}; !equalStrings(got, want) {
		t.Fatalf("offset 2 limit 2 = %v, want the third and fourth rows %v", got, want)
	}
	if doc.Total != 105 || doc.Offset != 2 || doc.Limit != 2 {
		t.Errorf("the window did not echo: total %d offset %d limit %d", doc.Total, doc.Offset, doc.Limit)
	}
}

func TestListQueryMatchesNameDescriptionAndPath(t *testing.T) {
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	r, _ := skillsRouter(t, home, nusashell, builtin)
	writeSkillFile(t, nusashell, "alpha-skill", "Use when testing", "## Steps")
	writeSkillFile(t, nusashell, "beta-skill", "Handles QUARTERLY reports", "## Steps")
	// A directory name that is not the declared name: the query hits the
	// path alone.
	dir := filepath.Join(nusashell, "zz-path-dir")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: gamma-skill\ndescription: Use when path matching\n---\n\n## Steps\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	for _, q := range []struct{ query, want string }{
		{"ALPHA", "alpha-skill"},       // name, case-insensitive
		{"quarterly", "beta-skill"},    // description, case-insensitive
		{"ZZ-PATH-DIR", "gamma-skill"}, // path only, uppercased
	} {
		doc := pageOf(t, get(t, r, "/api/skills?q="+q.query))
		if len(doc.Data) != 1 || doc.Data[0]["name"] != q.want {
			t.Errorf("q=%q returned %v, want only %q", q.query, rowNames(doc.Data), q.want)
		}
		if doc.Total != 1 {
			t.Errorf("q=%q total = %d, want 1", q.query, doc.Total)
		}
	}

	doc := pageOf(t, get(t, r, "/api/skills?q=zzz-nothing-matches"))
	if len(doc.Data) != 0 || doc.Total != 0 {
		t.Errorf("a query nothing matches = %d rows total %d, want an empty page", len(doc.Data), doc.Total)
	}
}

// groupFixture wires one skill per display group — two learned, one
// global and one workspace (both owner), one builtin, one plugin command
// — every description carrying "grp" so one query matches all six. It
// answers the router and the workspace base path.
func groupFixture(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	wsBase := t.TempDir()
	pluginDir := t.TempDir()
	cmdPath := filepath.Join(pluginDir, "epsilon.md")
	if err := os.WriteFile(cmdPath, []byte("---\nname: epsilon\ndescription: grp plugin\n---\n\nbody\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plugins := func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "demo", Dir: pluginDir, Commands: []string{cmdPath}}}, nil
	}
	r, _ := previewRouter(t, home, nusashell, builtin, plugins)
	writeSkillFile(t, nusashell, "zed-learned", "grp learned zed", "## Steps")
	writeSkillFile(t, nusashell, "alpha-learned", "grp learned alpha", "## Steps")
	writeSkillFile(t, filepath.Join(home, ".agents", "skills"), "beta-owner", "grp owner beta", "## Steps")
	writeSkillFile(t, filepath.Join(wsBase, ".agents", "skills"), "gamma-owner", "grp owner gamma", "## Steps")
	writeSkillFile(t, builtin, "delta-builtin", "grp builtin", "## Steps")
	return r, wsBase
}

func TestListPagesByGroupThenName(t *testing.T) {
	r, wsBase := groupFixture(t)

	doc := pageOf(t, get(t, r, "/api/skills?workspace="+wsBase+"&q=grp"))
	want := []string{"alpha-learned", "zed-learned", "beta-owner", "gamma-owner", "delta-builtin", "demo:epsilon"}
	if got := rowNames(doc.Data); !equalStrings(got, want) {
		t.Fatalf("the page order = %v, want group rank then name %v", got, want)
	}
	wantGroups := map[string]string{
		"alpha-learned": "learned", "zed-learned": "learned",
		"beta-owner": "owner", "gamma-owner": "owner",
		"delta-builtin": "builtin", "demo:epsilon": "plugin",
	}
	for _, row := range doc.Data {
		if row["group"] != wantGroups[row["name"].(string)] {
			t.Errorf("row %v group = %v, want %v", row["name"], row["group"], wantGroups[row["name"].(string)])
		}
		if _, present := row["digest"]; present {
			t.Errorf("row %v still carries digest", row["name"])
		}
	}
	if doc.Total != 6 || doc.Catalog != 6 {
		t.Errorf("total/catalog = %d/%d, want 6/6", doc.Total, doc.Catalog)
	}
}

func TestListGroupFilterKeepsCountsWhole(t *testing.T) {
	r, wsBase := groupFixture(t)

	doc := pageOf(t, get(t, r, "/api/skills?workspace="+wsBase+"&q=grp&group=owner"))
	if got, want := rowNames(doc.Data), []string{"beta-owner", "gamma-owner"}; !equalStrings(got, want) {
		t.Fatalf("group=owner = %v, want only the owner rows %v", got, want)
	}
	if doc.Total != 2 || doc.Catalog != 6 {
		t.Errorf("total/catalog = %d/%d, want 2/6", doc.Total, doc.Catalog)
	}
	// The chips' counts ignore the group filter: every group the query
	// matched still reports.
	for _, group := range []string{"learned", "owner", "builtin", "plugin"} {
		want := map[string]int{"learned": 2, "owner": 2, "builtin": 1, "plugin": 1}[group]
		if doc.Counts[group] != want {
			t.Errorf("counts[%q] = %d, want %d — counts must not shrink under the group filter", group, doc.Counts[group], want)
		}
	}
}

func TestListGroupFilterTakesCommaSeparatedGroups(t *testing.T) {
	r, wsBase := groupFixture(t)

	doc := pageOf(t, get(t, r, "/api/skills?workspace="+wsBase+"&q=grp&group=learned,plugin"))
	if got, want := rowNames(doc.Data), []string{"alpha-learned", "zed-learned", "demo:epsilon"}; !equalStrings(got, want) {
		t.Fatalf("group=learned,plugin = %v, want %v in group order", got, want)
	}
	if doc.Total != 3 {
		t.Errorf("total = %d, want 3", doc.Total)
	}
}

func TestListRejectsSourceValuesAsGroups(t *testing.T) {
	r, wsBase := groupFixture(t)

	for _, group := range []string{"global", "nusashell", "bogus"} {
		if rec := get(t, r, "/api/skills?workspace="+wsBase+"&group="+group); rec.Code != 400 {
			t.Errorf("group=%s answered %d, want 400 — only the four groups are valid", group, rec.Code)
		}
	}
}

func TestListTotalCountsQueryAndGroupTogether(t *testing.T) {
	r, wsBase := groupFixture(t)

	// q=grp matches all six rows; group=builtin narrows the page to one.
	doc := pageOf(t, get(t, r, "/api/skills?workspace="+wsBase+"&q=grp&group=builtin"))
	if doc.Total != 1 || len(doc.Data) != 1 || doc.Data[0]["name"] != "delta-builtin" {
		t.Errorf("q=grp&group=builtin = %v total %d, want only delta-builtin", rowNames(doc.Data), doc.Total)
	}
}

func TestListRejectsBadWindows(t *testing.T) {
	r, _ := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	for _, path := range []string{
		"/api/skills?limit=0",
		"/api/skills?limit=201",
		"/api/skills?limit=abc",
		"/api/skills?offset=-1",
		"/api/skills?offset=abc",
	} {
		if rec := get(t, r, path); rec.Code != 400 {
			t.Errorf("%s answered %d, want 400 — %s", path, rec.Code, rec.Body)
		}
	}
}

func TestListBudgetStaysWholeCatalogUnderFilters(t *testing.T) {
	nusashell := t.TempDir()
	r, _ := skillsRouterBudget(t, t.TempDir(), nusashell, t.TempDir(), 1000)
	writeSkillFile(t, nusashell, "alpha-skill", "Use when testing alpha", "## Steps")
	writeSkillFile(t, nusashell, "beta-skill", "Use when testing beta", "## Steps")
	want := len("alpha-skill") + len("Use when testing alpha") +
		len("beta-skill") + len("Use when testing beta")

	unfiltered := pageOf(t, get(t, r, "/api/skills"))
	filtered := pageOf(t, get(t, r, "/api/skills?q=zzz"))
	if filtered.Budget.Used != unfiltered.Budget.Used || filtered.Budget.Used != want {
		t.Errorf("budget.used = %d filtered / %d unfiltered, want the whole catalog's %d",
			filtered.Budget.Used, unfiltered.Budget.Used, want)
	}
	if filtered.Total != 0 || len(filtered.Data) != 0 {
		t.Errorf("q=zzz = %d rows total %d, want an empty page", len(filtered.Data), filtered.Total)
	}
}

func TestListRowsCarryNoDigestAndTheDetailDoes(t *testing.T) {
	nusashell := t.TempDir()
	r, _ := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	content := writeSkillFile(t, nusashell, "release-notes", "Use when writing release notes", "## Steps")
	writeSkillFile(t, nusashell, "deploy-day", "Use when deploying", "## Steps")

	doc := pageOf(t, get(t, r, "/api/skills"))
	for _, row := range doc.Data {
		if _, present := row["digest"]; present {
			t.Errorf("row %v still carries digest", row["name"])
		}
	}
	data := readSkillDoc(t, get(t, r, "/api/skills/release-notes"))
	if data["digest"] != valueobject.SkillDigest(content) {
		t.Errorf("the detail digest = %v, want the file's %q", data["digest"], valueobject.SkillDigest(content))
	}
}

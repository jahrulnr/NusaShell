package appconversation

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Place names where the owner is composing: an existing room, or a draft
// that will open in a project or a workspace ("" for none).
type Place struct {
	ConversationID string
	ProjectID      string
	Workspace      string
}

// placeBinding resolves what a place binds its turns to: the room's
// aggregate when it names one (nil for a draft), the environment, and
// the project — the room's own when it has one, else the draft's pick.
// Roots and the reference candidates share it, so both see the same
// project.
func placeBinding(ctx context.Context, deps appjob.Deps, p Place) (*aggregate.Conversation, enum.Environment, string, error) {
	if p.ConversationID == "" {
		return nil, enum.EnvironmentLocal, p.ProjectID, nil
	}
	conv, err := deps.Convs.Load(ctx, p.ConversationID)
	if err != nil {
		return nil, "", "", err
	}
	return conv, conv.Environment(), conv.ProjectID(), nil
}

// Roots resolves the folders a turn at the place works in, primary first,
// and the workspace storage that reaches them — the same resolution a
// turn makes, so what the owner can pick is what the turn can open.
func (app *ConversationApp) Roots(ctx context.Context, p Place) (drepo.Workspace, []string, error) {
	deps := app.depsSnapshot()
	conv, env, projectID, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, nil, err
	}
	return placeRoots(ctx, deps, p, conv, env, projectID)
}

// placeRoots is the folder half of Roots over an already-bound place:
// the room's turn workspace or the draft's own, the project's folders,
// then the driver's fallback.
func placeRoots(ctx context.Context, deps appjob.Deps, p Place, conv *aggregate.Conversation, env enum.Environment, projectID string) (drepo.Workspace, []string, error) {
	var roots []string
	if conv != nil {
		driver, ok := deps.Environments[env]
		if !ok || driver == nil {
			return nil, nil, apperror.New(400, "conversation environment unavailable", nil)
		}
		if projectID == "" {
			if dir := appjob.TurnWorkspace(conv, driver); dir != "" {
				roots = []string{dir}
			}
		}
	} else if dir := strings.TrimSpace(p.Workspace); dir != "" && projectID == "" {
		if !filepath.IsAbs(dir) {
			return nil, nil, apperror.New(400, "workspace must be an absolute path", nil)
		}
		roots = []string{filepath.Clean(dir)}
	}
	driver, ok := deps.Environments[env]
	if !ok || driver == nil {
		return nil, nil, apperror.New(400, "conversation environment unavailable", nil)
	}
	if projectID != "" && deps.Projects != nil {
		proj, err := deps.Projects.Get(ctx, projectID)
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return nil, nil, err
		}
		if err == nil {
			roots = proj.Folders()
		}
	}
	if len(roots) == 0 {
		if dir := driver.FallbackRoot(); dir != "" {
			roots = []string{dir}
		}
	}
	return driver.Workspace(), roots, nil
}

// ReferenceCandidate is something the owner can select in a message.
type ReferenceCandidate struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

const (
	referencesPerKind = 25
	referencesTotal   = 100
	referenceWalk     = 50000
)

// UseReferenceSources sets where skills, MCP server names, memories, and
// automations come from.
func (app *ConversationApp) UseReferenceSources(skills drepo.Skills, mcpNames func(context.Context) []string, memories drepo.Memories, automations drepo.Automation) {
	app.mu.Lock()
	app.skills, app.mcpNames, app.memories, app.automations = skills, mcpNames, memories, automations
	app.mu.Unlock()
}

// ReferenceCandidates searches the files and folders under the place's
// roots, the skills its workspace sees, the MCP servers, the memories its
// scopes see, and the automations, for names containing query. Results
// favour names that start with it, capped per kind and in total;
// truncated reports that some were left out.
func (app *ConversationApp) ReferenceCandidates(ctx context.Context, p Place, query string) ([]ReferenceCandidate, bool, error) {
	deps := app.depsSnapshot()
	conv, env, projectID, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, false, err
	}
	ws, roots, err := placeRoots(ctx, deps, p, conv, env, projectID)
	if err != nil {
		return nil, false, err
	}
	app.mu.Lock()
	skills, mcpNames, memories, automations := app.skills, app.mcpNames, app.memories, app.automations
	app.mu.Unlock()

	q := strings.ToLower(query)
	var items []ReferenceCandidate
	seen := map[string]bool{}
	add := func(c ReferenceCandidate) {
		key := c.Kind + "\x00" + c.ID
		if !seen[key] && strings.Contains(strings.ToLower(c.Name+" "+c.Detail), q) {
			seen[key] = true
			items = append(items, c)
		}
	}
	if mcpNames != nil {
		for _, name := range mcpNames(ctx) {
			add(ReferenceCandidate{Kind: enum.ReferenceMCP.String(), ID: name, Name: name, Detail: "MCP server"})
		}
	}
	// The room's live browser tabs are referenceable by their server id;
	// a tab with no id has nothing the send could resolve.
	if p.ConversationID != "" && deps.Browser != nil {
		for _, t := range deps.Browser.Tabs(p.ConversationID) {
			if t.ID == "" {
				continue
			}
			add(ReferenceCandidate{Kind: enum.ReferenceBrowserTab.String(), ID: t.ID, Name: t.Title, Detail: t.URL})
		}
	}
	if skills != nil && len(roots) > 0 {
		catalog, err := skills.List(ctx, roots[0])
		if err != nil {
			return nil, false, err
		}
		for _, s := range catalog.Skills {
			add(ReferenceCandidate{Kind: enum.ReferenceSkill.String(), ID: s.Path, Name: s.Name, Detail: s.Description})
		}
	}
	truncated := false
	// Memories and automations are repository reads the query already
	// filtered, so they join items without passing the substring add —
	// a memory can match on its body, which name+detail would not see.
	if memories != nil {
		hits, total, err := memories.List(ctx, drepo.MemoryFilter{
			Scopes:   valueobject.MemoryScopes(p.ConversationID, projectID),
			Statuses: []enum.MemoryStatus{enum.MemoryStatusActive, enum.MemoryStatusStale},
			Query:    query,
			Limit:    referencesPerKind,
		})
		if err != nil {
			return nil, false, err
		}
		if total > len(hits) {
			truncated = true
		}
		for _, hit := range hits {
			m := hit.Memory
			key := enum.ReferenceMemory.String() + "\x00" + m.ID()
			if seen[key] {
				continue
			}
			seen[key] = true
			items = append(items, ReferenceCandidate{Kind: enum.ReferenceMemory.String(), ID: m.ID(), Name: m.Name(), Detail: m.Description()})
		}
	}
	if automations != nil {
		// One past the cap tells whether the name order had more.
		found, err := automations.Search(ctx, query, referencesPerKind+1)
		if err != nil {
			return nil, false, err
		}
		for _, a := range found {
			key := enum.ReferenceAutomation.String() + "\x00" + a.ID()
			if seen[key] {
				continue
			}
			seen[key] = true
			items = append(items, ReferenceCandidate{Kind: enum.ReferenceAutomation.String(), ID: a.ID(), Name: a.Name()})
		}
	}
	visited := 0
	for _, root := range roots {
		err := ws.Entries(ctx, root, func(rel string, isDir bool) error {
			visited++
			if visited > referenceWalk {
				truncated = true
				return fs.SkipAll
			}
			kind := enum.ReferenceFile
			if isDir {
				kind = enum.ReferenceFolder
			}
			add(ReferenceCandidate{Kind: kind.String(), ID: filepath.Join(root, rel), Name: filepath.Base(rel), Detail: filepath.ToSlash(rel)})
			return nil
		})
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if err != nil {
			truncated = true
		}
		if visited > referenceWalk {
			break
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if ai, bi := strings.HasPrefix(a, q), strings.HasPrefix(b, q); ai != bi {
			return ai
		}
		if a != b {
			return a < b
		}
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].ID < items[j].ID
	})
	counts := map[string]int{}
	out := make([]ReferenceCandidate, 0, min(len(items), referencesTotal))
	for _, it := range items {
		if counts[it.Kind] >= referencesPerKind || len(out) >= referencesTotal {
			truncated = true
			continue
		}
		counts[it.Kind]++
		out = append(out, it)
	}
	return out, truncated, nil
}

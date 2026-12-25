package appconversation

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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

	ws, roots, _, err := placeRoots(ctx, deps, p, conv, env, projectID)
	return ws, roots, err
}

// placeRoots is the folder half of Roots over an already-bound place:
// the room's turn workspace or the draft's own, the project's folders,
// then the driver's fallback.
func placeRoots(ctx context.Context, deps appjob.Deps, p Place, conv *aggregate.Conversation, env enum.Environment, projectID string) (drepo.Workspace, []string, *aggregate.Project, error) {
	var roots []string
	if conv != nil {
		driver, ok := deps.Environments[env]
		if !ok || driver == nil {
			return nil, nil, nil, apperror.New(400, "conversation environment unavailable", nil)
		}
		if projectID == "" {
			if dir := appjob.TurnWorkspace(conv, driver); dir != "" {
				roots = []string{dir}
			}
		}
	} else if dir := strings.TrimSpace(p.Workspace); dir != "" && projectID == "" {
		if !filepath.IsAbs(dir) {
			return nil, nil, nil, apperror.New(400, "workspace must be an absolute path", nil)
		}
		roots = []string{filepath.Clean(dir)}
	}
	driver, ok := deps.Environments[env]
	if !ok || driver == nil {
		return nil, nil, nil, apperror.New(400, "conversation environment unavailable", nil)
	}
	var proj *aggregate.Project
	if projectID != "" {
		if deps.Projects == nil {
			return nil, nil, nil, apperror.New(503, "projects are unavailable", nil)
		}
		got, err := deps.Projects.Get(ctx, projectID)
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return nil, nil, nil, err
		}
		if err == nil {
			proj = got
			roots = proj.Folders()
		}
	}
	if len(roots) == 0 {
		if dir := driver.FallbackRoot(); dir != "" {
			roots = []string{dir}
		}
	}
	return driver.Workspace(), roots, proj, nil
}

// ReferenceCandidate is something the owner can select in a message.
type ReferenceCandidate struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

const (
	referencesPerKind  = 25
	referencesTotal    = 100
	referenceWalk      = 50000
	referenceTicketMax = referencesPerKind + 1
)

// referenceKindRank is the order the picker lists candidate kinds — the
// owner-confirmed "/" order. command leads the list but only the web emits
// it today; the server never produces one. Kinds outside the list sort
// after every ranked kind.
var referenceKindRank = []string{
	enum.ReferenceCommand.String(),
	enum.ReferenceSkill.String(),
	enum.ReferenceMCP.String(),
	enum.ReferenceBrowserTab.String(),
	enum.ReferenceMemory.String(),
	enum.ReferenceAutomation.String(),
	enum.ReferenceFolder.String(),
	enum.ReferenceFile.String(),
	enum.ReferenceTicket.String(),
}

// referenceFilterKinds are the kind names the kinds= filter accepts: every
// kind the server can emit. command is not one — the web adds it itself —
// and conversation/project are not reference candidates at all.
var referenceFilterKinds = []string{
	enum.ReferenceSkill.String(),
	enum.ReferenceMCP.String(),
	enum.ReferenceBrowserTab.String(),
	enum.ReferenceMemory.String(),
	enum.ReferenceAutomation.String(),
	enum.ReferenceFolder.String(),
	enum.ReferenceFile.String(),
	enum.ReferenceTicket.String(),
}

// TicketSource finds a project's board tickets for reference candidates:
// the live tickets the query names, capped by limit, with total the whole
// match count so a caller can tell a full page from the entire set.
// *appboard.App satisfies it.
type TicketSource interface {
	Tickets(ctx context.Context, projectID, query string, limit int) ([]aggregate.Ticket, int, error)
}

// UseReferenceSources sets where skills, MCP server names, memories,
// automations, and board tickets come from.
func (app *ConversationApp) UseReferenceSources(skills drepo.Skills, mcpNames func(context.Context) []string, memories drepo.Memories, automations drepo.Automation, tickets TicketSource) {
	app.mu.Lock()
	app.skills, app.mcpNames, app.memories, app.automations, app.tickets = skills, mcpNames, memories, automations, tickets
	app.mu.Unlock()
}

// ReferenceCandidates searches the files and folders under the place's
// roots, the skills its workspace sees, the MCP servers, the memories its
// scopes see, the automations, and — when the kinds filter names it — the
// project board's tickets, for names containing query. kinds nil asks for
// the default set: every kind but ticket, so the "/" and "@" callers see
// no change; a list names exactly the kinds wanted, and an unknown name is
// a 400. Results are ordered by kind rank, then favour names that start
// with the query, capped per kind and in total; truncated reports that
// some were left out.
func (app *ConversationApp) ReferenceCandidates(ctx context.Context, p Place, query string, kinds []string) ([]ReferenceCandidate, bool, error) {
	deps := app.depsSnapshot()
	conv, env, projectID, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, false, err
	}
	ws, roots, proj, err := placeRoots(ctx, deps, p, conv, env, projectID)
	if err != nil {
		return nil, false, err
	}
	app.mu.Lock()
	skills, mcpNames, memories, automations, tickets := app.skills, app.mcpNames, app.memories, app.automations, app.tickets
	app.mu.Unlock()

	want := map[string]bool{}
	if len(kinds) == 0 {
		for _, k := range referenceFilterKinds {
			if k != enum.ReferenceTicket.String() {
				want[k] = true
			}
		}
	} else {
		for _, k := range kinds {
			if !slices.Contains(referenceFilterKinds, k) {
				return nil, false, apperror.New(400, fmt.Sprintf("reference kind %q is unknown", k), nil)
			}
			want[k] = true
		}
	}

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
	if mcpNames != nil && want[enum.ReferenceMCP.String()] {
		for _, name := range mcpNames(ctx) {
			add(ReferenceCandidate{Kind: enum.ReferenceMCP.String(), ID: name, Name: name, Detail: "MCP server"})
		}
	}
	// The room's live browser tabs are referenceable by their server id;
	// a tab with no id has nothing the send could resolve.
	if p.ConversationID != "" && deps.Browser != nil && want[enum.ReferenceBrowserTab.String()] {
		for _, t := range deps.Browser.Tabs(p.ConversationID) {
			if t.ID == "" {
				continue
			}
			add(ReferenceCandidate{Kind: enum.ReferenceBrowserTab.String(), ID: t.ID, Name: t.Title, Detail: t.URL})
		}
	}
	if skills != nil && len(roots) > 0 && want[enum.ReferenceSkill.String()] {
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
	if memories != nil && want[enum.ReferenceMemory.String()] {
		memoryGlobal, memoryProject := true, true
		memoryProjectID := projectID
		if proj != nil {
			memoryGlobal = proj.MemoryGlobalEnabled()
			memoryProject = proj.MemoryProjectEnabled()
		} else {
			memoryProjectID = ""
		}
		scopes := valueobject.EnabledMemoryScopes(p.ConversationID, memoryProjectID, memoryGlobal, memoryProject)
		// A draft can validly have no visible memory scope. Skip the read
		// explicitly rather than relying on filter representation alone.
		if len(scopes) > 0 {
			hits, total, err := memories.List(ctx, drepo.MemoryFilter{
				Scopes:   scopes,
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
	}
	if automations != nil && want[enum.ReferenceAutomation.String()] {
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
	// Board tickets join only when the filter names them: the candidate
	// carries the title as its name and the board ref ("#12") as detail —
	// the text a picked row inserts. Tickets need a project to belong to.
	if tickets != nil && projectID != "" && want[enum.ReferenceTicket.String()] {
		hits, total, err := tickets.Tickets(ctx, projectID, query, referenceTicketMax)
		if err != nil {
			return nil, false, err
		}
		if total > len(hits) {
			truncated = true
		}
		for i := range hits {
			t := &hits[i]
			if t.Archived() {
				continue
			}
			add(ReferenceCandidate{Kind: enum.ReferenceTicket.String(), ID: t.ID(), Name: t.Title(), Detail: t.Ref()})
		}
	}
	walkFiles := want[enum.ReferenceFile.String()]
	walkFolders := want[enum.ReferenceFolder.String()]
	if walkFiles || walkFolders {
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
				if !want[kind.String()] {
					return nil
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
	}
	// A query that is exactly a ticket number names that ticket: it leads
	// the ticket kind whatever the name rule says.
	leadTicket := ""
	if num, ok := drepo.TicketQueryRef(query); ok {
		ref := "#" + strconv.Itoa(num)
		for _, it := range items {
			if it.Kind == enum.ReferenceTicket.String() && it.Detail == ref {
				leadTicket = it.ID
				break
			}
		}
	}
	kindRank := make(map[string]int, len(referenceKindRank))
	for i, k := range referenceKindRank {
		kindRank[k] = i
	}
	rankOf := func(kind string) int {
		if r, ok := kindRank[kind]; ok {
			return r
		}
		return len(referenceKindRank)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if ri, rj := rankOf(items[i].Kind), rankOf(items[j].Kind); ri != rj {
			return ri < rj
		}
		if leadTicket != "" && items[i].Kind == enum.ReferenceTicket.String() && items[j].Kind == enum.ReferenceTicket.String() {
			if (items[i].ID == leadTicket) != (items[j].ID == leadTicket) {
				return items[i].ID == leadTicket
			}
		}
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

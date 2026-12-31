package appconversation

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
	// TargetID is the SSH target a draft will run on, "" for this machine.
	// A room's own binding wins.
	TargetID string
	// BrowserID is the browser a draft opened before its thread exists — the
	// conversation id its first send will carry. Only the browser tab
	// candidates read it; a room's own id wins.
	BrowserID string
}

// binding is what a place's turns are bound to.
type binding struct {
	conv        *aggregate.Conversation // nil for a draft
	environment enum.Environment
	targetID    string
	projectID   string
}

// placeBinding resolves what a place binds its turns to: the room's own
// binding when it names one, the draft's picks otherwise. Roots and the
// reference candidates share it, so both see the same machine and project.
func placeBinding(ctx context.Context, deps appjob.Deps, p Place) (binding, error) {
	if p.ConversationID == "" {
		if p.ProjectID != "" && p.TargetID != "" {
			return binding{}, appjob.RoomMoveError(aggregate.ErrProjectNeedsLocal, "")
		}
		b := binding{environment: enum.EnvironmentLocal, targetID: p.TargetID, projectID: p.ProjectID}
		if p.TargetID != "" {
			b.environment = enum.EnvironmentSSH
		}
		return b, nil
	}
	conv, err := deps.Convs.Load(ctx, p.ConversationID)
	if err != nil {
		return binding{}, err
	}
	return binding{conv: conv, environment: conv.Environment(), targetID: conv.EnvironmentTargetID(), projectID: conv.ProjectID()}, nil
}

// Roots resolves the folders a turn at the place works in, primary first,
// and the workspace storage that reaches them — the same resolution a
// turn makes, so what the owner can pick is what the turn can open.
func (app *ConversationApp) Roots(ctx context.Context, p Place) (drepo.Workspace, []string, error) {
	deps := app.depsSnapshot()
	b, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, nil, err
	}
	ws, roots, _, err := placeRoots(ctx, deps, p, b)
	return ws, roots, err
}

// HostRoots is Roots for what works on this machine's own disk — the Git
// tab, the owner's terminal. A place on another machine is refused: the
// same path here is another folder.
func (app *ConversationApp) HostRoots(ctx context.Context, p Place) ([]string, error) {
	roots, _, err := app.hostPlace(ctx, p)
	return roots, err
}

// hostPlace is HostRoots keeping the project the place resolves to: the
// owner's terminal keys its command history by it.
func (app *ConversationApp) hostPlace(ctx context.Context, p Place) ([]string, *aggregate.Project, error) {
	deps := app.depsSnapshot()
	b, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, nil, err
	}
	if b.environment != enum.EnvironmentLocal {
		return nil, nil, apperror.NewCoded(400, "remote_thread", "this thread works on another machine", nil)
	}
	_, roots, proj, err := placeRoots(ctx, deps, p, b)
	return roots, proj, err
}

// placeRoots is the folder half of Roots over an already-bound place: the
// project's folders when the place works in them, the room's turn
// workspace or the draft's own otherwise, then the driver's fallback.
func placeRoots(ctx context.Context, deps appjob.Deps, p Place, b binding) (drepo.Workspace, []string, *aggregate.Project, error) {
	driver, err := deps.Environment(ctx, b.environment, b.targetID)
	if err != nil {
		return nil, nil, nil, err
	}
	var proj *aggregate.Project
	if b.projectID != "" {
		if deps.Projects == nil {
			return nil, nil, nil, apperror.New(503, "projects are unavailable", nil)
		}
		if proj, err = deps.Projects.Get(ctx, b.projectID); err != nil {
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return nil, nil, nil, err
			}
			proj = nil
		}
	}
	var roots []string
	switch {
	case b.projectID != "":
		if proj != nil {
			roots = proj.Folders()
		}
	case b.conv != nil:
		if dir := appjob.TurnWorkspace(b.conv, driver); dir != "" {
			roots = []string{dir}
		}
	case strings.TrimSpace(p.Workspace) != "":
		paths := driver.Workspace().Paths()
		dir, err := paths.Expand(ctx, strings.TrimSpace(p.Workspace))
		if err != nil || !paths.IsAbs(dir) {
			return nil, nil, nil, apperror.New(400, "workspace must be an absolute path", err)
		}
		roots = []string{paths.Clean(dir)}
	}
	if len(roots) == 0 {
		if dir := driver.FallbackRoot(); dir != "" {
			roots = []string{dir}
		}
	}
	// A machine's default folder is written ~ until someone asks it for the
	// real path. An unreachable one keeps the spelling: what needs its files
	// reports that itself.
	for i, root := range roots {
		if ws := driver.Workspace(); ws != nil && !ws.Paths().IsAbs(root) {
			if full, err := ws.Paths().Expand(ctx, root); err == nil {
				roots[i] = full
			}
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

// referenceWalkBudget bounds the filesystem walk behind the file and folder
// candidates: a root that cannot be walked within it answers what it visited
// and sets truncated.
var referenceWalkBudget = 500 * time.Millisecond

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
// scopes and machine see, the automations, and — when the kinds filter names it — the
// project board's tickets, for names containing query. kinds nil asks for
// the default set: every kind but ticket, so the "/" and "@" callers see
// no change; a list names exactly the kinds wanted, and an unknown name is
// a 400. Results are ordered by kind rank, then favour names that start
// with the query, capped per kind and in total; truncated reports that
// some were left out.
func (app *ConversationApp) ReferenceCandidates(ctx context.Context, p Place, query string, kinds []string) ([]ReferenceCandidate, bool, error) {
	deps := app.depsSnapshot()
	b, err := placeBinding(ctx, deps, p)
	if err != nil {
		return nil, false, err
	}
	projectID := b.projectID
	ws, roots, proj, err := placeRoots(ctx, deps, p, b)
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
	// a tab with no id has nothing the send could resolve. A thread not
	// started yet has no id of its own, so the browser it opened stands in.
	if browserID := cmp.Or(p.ConversationID, p.BrowserID); browserID != "" && deps.Browser != nil && want[enum.ReferenceBrowserTab.String()] {
		for _, t := range deps.Browser.Tabs(browserID) {
			if t.ID == "" {
				continue
			}
			add(ReferenceCandidate{Kind: enum.ReferenceBrowserTab.String(), ID: t.ID, Name: t.Title, Detail: t.URL})
		}
	}
	if skills != nil && len(roots) > 0 && want[enum.ReferenceSkill.String()] {
		// Workspace skills are read from this machine's disk.
		folder := roots[0]
		if b.environment != enum.EnvironmentLocal {
			folder = ""
		}
		catalog, err := skills.List(ctx, folder)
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
			machine, err := valueobject.MemoryMachineOf(b.environment, b.targetID)
			if err != nil {
				return nil, false, err
			}
			hits, total, err := memories.List(ctx, drepo.MemoryFilter{
				Scopes:   scopes,
				Machines: valueobject.MemoryMachines(machine),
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
		walkCtx, cancel := context.WithTimeout(ctx, referenceWalkBudget)
		defer cancel()
		for i, root := range roots {
			paths := ws.Paths()
			err := ws.Entries(walkCtx, root, func(rel string, isDir bool) error {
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
				add(ReferenceCandidate{Kind: kind.String(), ID: paths.Join(root, rel), Name: paths.Base(rel), Detail: paths.ToSlash(rel)})
				return nil
			})
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			if err != nil {
				truncated = true
			}
			if walkCtx.Err() != nil {
				// The budget is spent: roots still queued went unwalked,
				// so the answer is truncated even when this root's own
				// walk reported no error.
				if i < len(roots)-1 {
					truncated = true
				}
				break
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

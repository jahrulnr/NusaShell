package valueobject

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// PolicyID names an access policy: one of the built-ins or an
// owner-defined record. Custom ids are lowercase slug-like.
type PolicyID string

const (
	// ContactPolicyOwner is the installation owner's policy.
	ContactPolicyOwner PolicyID = "owner"
	// ContactPolicyTrusted is the known-person policy.
	ContactPolicyTrusted PolicyID = "trusted"
	// ContactPolicyGuest is the narrowed stranger policy.
	ContactPolicyGuest PolicyID = "guest"
	// ContactPolicyBlocked never admits.
	ContactPolicyBlocked PolicyID = "blocked"
)

// String returns the stored policy id.
func (p PolicyID) String() string { return string(p) }

// ParseContactPolicy validates the syntax of a policy id, built-in or
// custom. Whether the id names a known policy is the repository's answer.
func ParseContactPolicy(v string) (PolicyID, bool) {
	if len(v) == 0 || len(v) > 80 || v[0] < 'a' || v[0] > 'z' {
		return "", false
	}
	for _, c := range v[1:] {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return "", false
		}
	}
	return PolicyID(v), true
}

// AccessCategory is one grantable capability class. Every category is
// default-deny: a rule must name it.
type AccessCategory string

const (
	AccessReadWorkspace  AccessCategory = "read_workspace"
	AccessWriteWorkspace AccessCategory = "write_workspace"
	AccessExec           AccessCategory = "exec"
	AccessNetwork        AccessCategory = "network_egress"
	AccessSendFiles      AccessCategory = "send_files"
	AccessBrowser        AccessCategory = "browser"
	AccessMemory         AccessCategory = "memory"
)

// AccessMemoryScope is whether a policy may read the owner's memories.
// It is distinct from MemoryScope, which places a memory record.
type AccessMemoryScope string

const (
	// MemoryScopeNone never reads owner memory.
	MemoryScopeNone AccessMemoryScope = "none"
	// MemoryScopeOwner reads owner memory; the owner policy alone may hold it.
	MemoryScopeOwner AccessMemoryScope = "owner"
)

// AccessRoomFolder is the folder grant that means "the channel room's own
// chat workspace" — resolved per turn by ForRoom, never a literal path.
const AccessRoomFolder = "@room"

// AccessRules is a policy's grant set: every list is a default-deny
// allowlist where "*" admits all of that kind, folders are exact roots the
// runtime later confines tool operations within, and TurnsPerDay 0 is
// unbounded.
type AccessRules struct {
	Tools       []AccessCategory  `json:"tools"`
	MCPServers  []string          `json:"mcpServers"`
	Folders     []string          `json:"folders"`
	Projects    []string          `json:"projects"`
	Runtimes    []enum.Runtime    `json:"runtimes"`
	MemoryScope AccessMemoryScope `json:"memoryScope"`
	TurnsPerDay int               `json:"turnsPerDay"`
	// Guard is the policy's guard block (ADR-0015 §4). It never widens or
	// narrows the grants above; Unrestricted and AllowsHostExec ignore it.
	Guard GuardRules `json:"guard"`
}

// AccessOverride is a contact's per-field deviation from its policy: a nil
// field inherits, a present one replaces — an empty list denies all.
type AccessOverride struct {
	Tools       *[]AccessCategory  `json:"tools,omitempty"`
	MCPServers  *[]string          `json:"mcpServers,omitempty"`
	Folders     *[]string          `json:"folders,omitempty"`
	Projects    *[]string          `json:"projects,omitempty"`
	Runtimes    *[]enum.Runtime    `json:"runtimes,omitempty"`
	MemoryScope *AccessMemoryScope `json:"memoryScope,omitempty"`
	TurnsPerDay *int               `json:"turnsPerDay,omitempty"`
	// Guard, when present, replaces the policy's whole guard block.
	Guard *GuardRules `json:"guard,omitempty"`
}

// Clone copies the rules so a snapshot never aliases its source.
func (r AccessRules) Clone() AccessRules {
	r.Tools = slices.Clone(r.Tools)
	r.MCPServers = slices.Clone(r.MCPServers)
	r.Folders = slices.Clone(r.Folders)
	r.Projects = slices.Clone(r.Projects)
	r.Runtimes = slices.Clone(r.Runtimes)
	r.Guard = r.Guard.Clone()
	return r
}

// Clone copies the override, dereferencing each present field.
func (o AccessOverride) Clone() AccessOverride {
	out := AccessOverride{}
	if o.Tools != nil {
		v := slices.Clone(*o.Tools)
		out.Tools = &v
	}
	if o.MCPServers != nil {
		v := slices.Clone(*o.MCPServers)
		out.MCPServers = &v
	}
	if o.Folders != nil {
		v := slices.Clone(*o.Folders)
		out.Folders = &v
	}
	if o.Projects != nil {
		v := slices.Clone(*o.Projects)
		out.Projects = &v
	}
	if o.Runtimes != nil {
		v := slices.Clone(*o.Runtimes)
		out.Runtimes = &v
	}
	if o.MemoryScope != nil {
		v := *o.MemoryScope
		out.MemoryScope = &v
	}
	if o.TurnsPerDay != nil {
		v := *o.TurnsPerDay
		out.TurnsPerDay = &v
	}
	if o.Guard != nil {
		v := o.Guard.Clone()
		out.Guard = &v
	}
	return out
}

// Apply returns rules with every field the override sets replaced. The
// result never aliases the override's slices.
func (o AccessOverride) Apply(r AccessRules) AccessRules {
	r = r.Clone()
	if o.Tools != nil {
		r.Tools = slices.Clone(*o.Tools)
	}
	if o.MCPServers != nil {
		r.MCPServers = slices.Clone(*o.MCPServers)
	}
	if o.Folders != nil {
		r.Folders = slices.Clone(*o.Folders)
	}
	if o.Projects != nil {
		r.Projects = slices.Clone(*o.Projects)
	}
	if o.Runtimes != nil {
		r.Runtimes = slices.Clone(*o.Runtimes)
	}
	if o.MemoryScope != nil {
		r.MemoryScope = *o.MemoryScope
	}
	if o.TurnsPerDay != nil {
		r.TurnsPerDay = *o.TurnsPerDay
	}
	if o.Guard != nil {
		r.Guard = o.Guard.Clone()
	}
	return r
}

// AllowsTool reports whether the category is granted.
func (r AccessRules) AllowsTool(c AccessCategory) bool { return slices.Contains(r.Tools, c) }

// AllowsMCP reports whether the named MCP server is granted.
func (r AccessRules) AllowsMCP(name string) bool { return accessContains(r.MCPServers, name) }

// ForRoom resolves the @room grant against the room's chat workspace:
// "@room" becomes roomDir, or is dropped when roomDir is "" (a room with
// no chat workspace gets nothing from it). Other entries are untouched; "*"
// still covers everything. A set that names no @room is returned as it is,
// so a caller that mutates the result clones it first.
func (r AccessRules) ForRoom(roomDir string) AccessRules {
	if !slices.Contains(r.Folders, AccessRoomFolder) {
		return r
	}
	r = r.Clone()
	resolved := make([]string, 0, len(r.Folders))
	for _, folder := range r.Folders {
		if folder != AccessRoomFolder {
			resolved = append(resolved, folder)
		}
	}
	if roomDir != "" {
		resolved = append(resolved, roomDir)
	}
	r.Folders = resolved
	return r
}

// AllowsRoomRoot reports whether a contact's turn may run in a room whose
// bound root is root: the room's own chat workspace (roomDir) never needs a
// folder grant to host the turn — the tool gates still decide what the
// contact may do in it — any other root must be a granted folder.
func (r AccessRules) AllowsRoomRoot(root, roomDir string) bool {
	return (root != "" && root == roomDir) || r.AllowsFolder(root)
}

// AllowsFolder reports whether the path is a granted folder root.
func (r AccessRules) AllowsFolder(path string) bool {
	return path != "" && accessContains(r.Folders, filepath.Clean(path))
}

// AllowsProject reports whether the project is granted; an empty project
// id is unscoped and always allowed.
func (r AccessRules) AllowsProject(id string) bool {
	return id == "" || accessContains(r.Projects, id)
}

// AllowsRuntime reports whether the runtime kind is granted.
func (r AccessRules) AllowsRuntime(kind enum.Runtime) bool {
	return slices.Contains(r.Runtimes, kind)
}

// AllowsOwnerMemory reports whether owner memory is in scope and the
// memory tool category is granted.
func (r AccessRules) AllowsOwnerMemory() bool {
	return r.MemoryScope == MemoryScopeOwner && r.AllowsTool(AccessMemory)
}

// AllowsHostExec reports whether the grant covers the whole host: every
// tool category, wildcard MCP/folder/project reach, and owner memory. It
// is the exec delegation boundary — independent of the turn quota and
// runtime narrowing Unrestricted adds on top.
func (r AccessRules) AllowsHostExec() bool {
	for _, c := range []AccessCategory{
		AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork,
		AccessSendFiles, AccessBrowser, AccessMemory,
	} {
		if !r.AllowsTool(c) {
			return false
		}
	}
	if !slices.Contains(r.MCPServers, "*") || !slices.Contains(r.Folders, "*") || !slices.Contains(r.Projects, "*") {
		return false
	}
	return r.AllowsOwnerMemory()
}

// AllowsExec reports whether a scoped grant may run the local terminal: a
// grant covering the whole host, or an explicit exec grant held under every
// guard checkpoint. The terminal is unconfined, so below the whole host the
// guard judging input, each command, and the reply is the only gate; a
// checkpoint turned off leaves the exec grant inert.
func (r AccessRules) AllowsExec() bool {
	if r.AllowsHostExec() {
		return true
	}
	return r.AllowsTool(AccessExec) && r.Guard.Input && r.Guard.Tool && r.Guard.Reply
}

// Unrestricted reports whether the rules grant everything the owner policy
// does: every tool category, wildcard MCP/folder/project reach, owner
// memory, every runtime kind, and no daily turn cap. A confined contact's
// rules never satisfy it; the owner's builtin does.
func (r AccessRules) Unrestricted() bool {
	if !r.AllowsHostExec() || r.TurnsPerDay != 0 {
		return false
	}
	for _, kind := range []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio} {
		if !r.AllowsRuntime(kind) {
			return false
		}
	}
	return true
}

func accessContains(allowed []string, value string) bool {
	return value != "" && (slices.Contains(allowed, "*") || slices.Contains(allowed, value))
}

// Within reports whether r grants nothing c does not (ADR-0015 §7): every
// tool category, MCP server, folder, project and runtime r allows, c allows
// too ("*" in r needs "*" in c); owner memory only when c holds it; and every
// guard checkpoint c turns on, r turns on as well. Quotas and guard
// instructions are not compared.
func (r AccessRules) Within(c AccessRules) bool {
	for _, t := range r.Tools {
		if !slices.Contains(c.Tools, t) {
			return false
		}
	}
	for _, list := range []struct{ mine, yours []string }{
		{r.MCPServers, c.MCPServers},
		{r.Folders, c.Folders},
		{r.Projects, c.Projects},
	} {
		for _, name := range list.mine {
			if name == "*" {
				if !slices.Contains(list.yours, "*") {
					return false
				}
				continue
			}
			if !accessContains(list.yours, name) {
				return false
			}
		}
	}
	for _, kind := range r.Runtimes {
		if !slices.Contains(c.Runtimes, kind) {
			return false
		}
	}
	if r.MemoryScope == MemoryScopeOwner && c.MemoryScope != MemoryScopeOwner {
		return false
	}
	if c.Guard.Input && !r.Guard.Input {
		return false
	}
	if c.Guard.Tool && !r.Guard.Tool {
		return false
	}
	if c.Guard.Reply && !r.Guard.Reply {
		return false
	}
	return true
}

// Intersect narrows two grant sets to what both allow: list grants keep
// only shared entries with "*" absorbing the other side, owner memory
// scope survives only when both hold it, and the daily limit is the
// smaller positive one (0 is unbounded). The guard block narrows the
// other way: a checkpoint either side guards stays guarded, sensitive
// servers union, and the prompt is the receiver's — the sender's contact
// rules speak to the guard, the ceiling only adds checkpoints.
func (r AccessRules) Intersect(c AccessRules) AccessRules {
	limit := r.TurnsPerDay
	if limit == 0 || (c.TurnsPerDay > 0 && c.TurnsPerDay < limit) {
		limit = c.TurnsPerDay
	}
	scope := MemoryScopeNone
	if r.MemoryScope == MemoryScopeOwner && c.MemoryScope == MemoryScopeOwner {
		scope = MemoryScopeOwner
	}
	sensitive := slices.Clone(r.Guard.SensitiveMCP)
	for _, name := range c.Guard.SensitiveMCP {
		if !slices.Contains(sensitive, name) {
			sensitive = append(sensitive, name)
		}
	}
	return AccessRules{
		Tools:       intersectAccess(r.Tools, c.Tools),
		MCPServers:  intersectNamedAccess(r.MCPServers, c.MCPServers),
		Folders:     intersectNamedAccess(r.Folders, c.Folders),
		Projects:    intersectNamedAccess(r.Projects, c.Projects),
		Runtimes:    intersectAccess(r.Runtimes, c.Runtimes),
		MemoryScope: scope,
		TurnsPerDay: limit,
		Guard: GuardRules{
			GuardCheckpoints: GuardCheckpoints{
				Input: r.Guard.Input || c.Guard.Input,
				Tool:  r.Guard.Tool || c.Guard.Tool,
				Reply: r.Guard.Reply || c.Guard.Reply,
			},
			Prompt:       r.Guard.Prompt,
			SensitiveMCP: sensitive,
		},
	}
}

func intersectAccess[T comparable](left, right []T) []T {
	var out []T
	for _, v := range left {
		if slices.Contains(right, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func intersectNamedAccess(left, right []string) []string {
	if slices.Contains(left, "*") {
		return slices.Clone(right)
	}
	if slices.Contains(right, "*") {
		return slices.Clone(left)
	}
	return intersectAccess(left, right)
}

// Validate checks a rule set against the policy id it belongs to: unknown
// tool categories and runtimes, a negative daily limit, blank or
// whitespace-padded names, folders that are neither "*" nor a clean
// absolute path, a guard prompt over its bound, and a memory scope
// outside "", "none", or "owner" all fail. Owner memory scope belongs to
// the owner policy alone.
func (r AccessRules) Validate(id PolicyID) error {
	for _, t := range r.Tools {
		switch t {
		case AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork, AccessSendFiles, AccessBrowser, AccessMemory:
		default:
			return fmt.Errorf("unknown access tool category %q", t)
		}
	}
	for _, kind := range r.Runtimes {
		switch kind {
		case enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio:
		default:
			return fmt.Errorf("unknown access runtime %q", kind)
		}
	}
	if r.TurnsPerDay < 0 {
		return errors.New("turns per day cannot be negative")
	}
	for _, name := range r.MCPServers {
		if name == "" || name != strings.TrimSpace(name) {
			return errors.New("mcp server names must be non-empty and free of surrounding whitespace")
		}
	}
	for _, project := range r.Projects {
		if project == "" || project != strings.TrimSpace(project) {
			return errors.New("project ids must be non-empty and free of surrounding whitespace")
		}
	}
	for _, folder := range r.Folders {
		if folder == "*" || folder == AccessRoomFolder {
			continue
		}
		if !filepath.IsAbs(folder) || filepath.Clean(folder) != folder {
			return fmt.Errorf("folder %q must be \"*\", %q, or a clean absolute path", folder, AccessRoomFolder)
		}
	}
	switch r.MemoryScope {
	case "", MemoryScopeNone, MemoryScopeOwner:
	default:
		return fmt.Errorf("unknown memory scope %q", r.MemoryScope)
	}
	if r.MemoryScope == MemoryScopeOwner && id != ContactPolicyOwner {
		return errors.New("owner memory scope requires the owner policy")
	}
	if utf8.RuneCountInString(r.Guard.Prompt) > GuardPromptRunes {
		return errors.New("guard prompt is at most 4000 characters")
	}
	for _, name := range r.Guard.SensitiveMCP {
		if name == "" || name != strings.TrimSpace(name) {
			return errors.New("sensitive mcp server names must be non-empty and free of surrounding whitespace")
		}
	}
	return nil
}

// AllowsPath reports whether path — a file the request would touch —
// sits beneath one of the session's roots that the grant names. A
// relative path resolves against primary first. The decision is lexical:
// the mediated filesystem already confines every open to the root.
func (r AccessRules) AllowsPath(primary string, roots []string, path string) bool {
	if path == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		if primary == "" {
			return false
		}
		path = filepath.Join(primary, path)
	}
	clean := filepath.Clean(path)
	for _, root := range roots {
		if root == "" || !r.AllowsFolder(root) {
			continue
		}
		rel, err := filepath.Rel(root, clean)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		return true
	}
	return false
}

// ApprovalAnswer is the contact policy's verdict on one permission
// request: the first allow-once option when the request's action and
// every path it names sit inside the grant, else the request's own
// rejection. "" means the request offered no answer at all — the caller
// cancels. allow_always and unknown actions never grant.
func (r AccessRules) ApprovalAnswer(q ApprovalRequest, primary string, roots []string) (string, error) {
	var cat AccessCategory
	switch q.Action() {
	case enum.ToolActionRead, enum.ToolActionSearch:
		cat = AccessReadWorkspace
	case enum.ToolActionEdit, enum.ToolActionDelete, enum.ToolActionMove:
		cat = AccessWriteWorkspace
	case enum.ToolActionFetch:
		cat = AccessNetwork
	}
	allowed := cat != "" && r.AllowsTool(cat)
	if q.Action() == enum.ToolActionExecute {
		// Execute is delegated to the whole host, or to an explicit exec
		// grant held under every guard checkpoint (AllowsExec).
		allowed = r.AllowsExec()
	}
	if cat == AccessReadWorkspace || cat == AccessWriteWorkspace {
		minPaths := 1
		if q.Action() == enum.ToolActionMove {
			minPaths = 2
		}
		allowed = allowed && len(q.paths) >= minPaths
		for _, p := range q.paths {
			allowed = allowed && r.AllowsPath(primary, roots, p)
		}
	}
	if allowed {
		for _, opt := range q.Options() {
			if opt.Choice == enum.ApprovalAllowOnce {
				return opt.ID, nil
			}
		}
	}
	if opt, ok := q.RejectAnswer(); ok {
		return opt.ID, nil
	}
	return "", nil
}

// AllowsMCPServer decides whether a scoped contact's turn may attach the
// named MCP server. builtin marks a NusaShell-bundled server (stdio or
// the local relay): only the explicitly delegable ones pass — memory
// needs owner memory, browser needs both grants, and every other bundled
// server can act with ambient owner privileges. An external server passes
// only over a remote transport with network granted; an owner-configured
// local executable is never handed to a restricted contact.
func (r AccessRules) AllowsMCPServer(name string, builtin bool, transport enum.MCPTransport) bool {
	if !r.AllowsMCP(name) {
		return false
	}
	if r.Unrestricted() {
		return true
	}
	if !builtin {
		return transport.Remote() && r.AllowsTool(AccessNetwork)
	}
	switch name {
	case "memory":
		return r.AllowsOwnerMemory()
	case "browser":
		// The browser server exposes the owner's persistent profiles,
		// vault fill, and evaluate — a named grant alone is not an
		// isolated capability, so it delegates only with the whole host.
		return r.AllowsHostExec() && r.AllowsTool(AccessBrowser) && r.AllowsTool(AccessNetwork)
	default:
		return false
	}
}

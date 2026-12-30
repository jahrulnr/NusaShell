package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// PluginSkillDir is one enabled plugin's skill scan root. Dir is absolute.
// Single marks the root-SKILL.md package whose Dir itself is the skill;
// otherwise Dir contains skill subdirectories. Commands are absolute command
// files projected with this scan unit; the application attaches each plugin's
// commands once, so several skill roots never duplicate them. Vars expand
// plugin references in the skill and command text at read time.
type PluginSkillDir struct {
	Plugin   string
	Dir      string
	Single   bool
	Commands []string
	Vars     valueobject.PluginVars
}

// SkillField is one frontmatter key a SKILL.md declares beyond name and
// description, with its value rendered for display: a scalar as its plain
// text, null as empty, a nested map or list as compact JSON. The catalog
// parses frontmatter once; the page shows what it parsed and never re-reads
// YAML itself.
type SkillField struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Skill is the discovery projection of a SKILL.md frontmatter and its location.
// Digest covers the whole file, frontmatter included — it is what a delete is
// compared against.
type Skill struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Path        string                 `json:"path"`
	Source      string                 `json:"source"`
	Digest      string                 `json:"digest"`
	Vars        valueobject.PluginVars `json:"-"`
	// Frontmatter is every declared key other than name and description,
	// sorted by key. A plugin command row declares none.
	Frontmatter []SkillField `json:"frontmatter,omitempty"`
	// Command marks a plugin command file folded into the skill catalog.
	Command bool `json:"-"`
}

type SkillCatalog struct {
	Skills      []Skill  `json:"skills"`
	Diagnostics []string `json:"diagnostics,omitempty"`
}

// Skills resolves the effective catalog for one workspace in root precedence:
// builtin, then nusashell — the learned skills — then global, then workspace,
// each overriding the same declared name of the roots before it. Read returns
// complete source, including frontmatter; supporting paths resolve from Path.
// Missing roots are empty; malformed entries remain diagnostics.
type Skills interface {
	List(ctx context.Context, workspace string) (SkillCatalog, error)
	Read(ctx context.Context, workspace, name string) (Skill, string, error)
}

// LearnedSkills removes from the learned root. Agents write it with their own
// file tools; the owner deletes from it here.
type LearnedSkills interface {
	// Dir is the learned root's absolute path.
	Dir() string
	// Delete removes the folder that holds skill. digest is the one the
	// caller read: a file that changed since answers a conflict.
	Delete(ctx context.Context, skill Skill, digest string) error
	// Reset removes every learned skill and answers how many folders went.
	Reset(ctx context.Context) (int, error)
	// Count answers how many learned skill folders there are, hidden ones
	// excluded; a missing root is 0.
	Count(ctx context.Context) (int, error)
}

// Skill resource tree vocabulary: the node kinds a listing reports and the
// preview class a file's head sample earns. A directory's Preview is empty;
// a file's is one of the four classes.
const (
	SkillResourceFile = "file"
	SkillResourceDir  = "dir"

	SkillPreviewText     = "text"
	SkillPreviewMarkdown = "markdown"
	SkillPreviewBinary   = "binary"
	SkillPreviewOversize = "oversize"
)

// SkillResource is one node of a skill's directory tree: Path is
// slash-separated and relative to the skill directory, SKILL.md at the
// root. Kind is SkillResourceFile or SkillResourceDir; Size is the file's
// bytes (0 for a directory); Preview is the file's preview class — empty
// for a directory. A plugin command row lists as a single file named by
// the command file's base name.
type SkillResource struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Size    int64  `json:"size"`
	Preview string `json:"preview"`
}

// SkillResourceList is one skill's tree: the nodes in directory-walk
// order, and Truncated when the directory held more entries than the
// listing bound — the nodes are then the first bound the walk reached, a
// prefix rather than a sample.
type SkillResourceList struct {
	Resources []SkillResource `json:"resources"`
	Truncated bool            `json:"truncated"`
}

// SkillResources reads a supporting text file from the directory of the
// skill named, selected through the same effective catalog as Skills.Read
// (including its precedence and plugin expansion rules). The path is
// confined inside that skill directory, and the file must be UTF-8 text.
// It is read-only: no write or mutation operation is exposed.
type SkillResources interface {
	ReadResource(ctx context.Context, workspace, name, path string) (string, error)
	// ListResources lists the resolved skill directory's entries as
	// metadata — path, size, kind, preview class — without reading file
	// bodies beyond the head sample the class needs. The walk is confined
	// to the effective skill Path the catalog resolved, so a shadowed skill
	// lists its winner's tree, and a symlink resolving outside the
	// directory is not listed.
	ListResources(ctx context.Context, workspace, name string) (SkillResourceList, error)
}

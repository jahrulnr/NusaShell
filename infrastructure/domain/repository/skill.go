package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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

// Skill is the discovery projection of a SKILL.md frontmatter and its location.
// Digest covers the whole file, frontmatter included — it is what a patch is
// read against and what the writer's compare-and-swap compares.
type Skill struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Path        string                 `json:"path"`
	Source      string                 `json:"source"`
	Digest      string                 `json:"digest"`
	Vars        valueobject.PluginVars `json:"-"`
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
	// ListAcross reads the fixed roots — builtin, nusashell, global — once,
	// then each workspace root once. The catalog is the effective one for
	// focus: later fixed roots replace earlier ones, and only focus's own
	// workspace root is applied on top. Taken names every declared name and a
	// root that holds it; where nusashell and another root both hold a name,
	// taken names the other root, since nusashell is the one root the loop may
	// replace. A name live only in one of the other workspace
	// folders is taken as workspace and does not enter the focus catalog, so
	// a page for focus still shows focus's own skills. focus is always read,
	// even when others already contains it, and it is read once.
	ListAcross(ctx context.Context, focus string, others []string) (SkillCatalog, map[string]string, error)
	Read(ctx context.Context, workspace, name string) (Skill, string, error)
}

// SkillResources reads a supporting text file from the directory of the
// skill named, selected through the same effective catalog as Skills.Read
// (including its precedence and plugin expansion rules). The path is
// confined inside that skill directory, and the file must be UTF-8 text.
// It is read-only: no write or mutation operation is exposed.
type SkillResources interface {
	ReadResource(ctx context.Context, workspace, name, path string) (string, error)
}

// SkillProposals keeps learned-skill proposals until the owner decides them.
// A missing proposal is not found, reported with a stable error identity.
type SkillProposals interface {
	// Add stores a new pending proposal; an id already stored is a conflict, and so
	// is a second pending proposal of the same skill name — two open rows for
	// one class would decide against each other in the owner's queue, so the
	// store, not the caller's discipline, enforces it.
	Add(ctx context.Context, p *aggregate.SkillProposal) error
	Get(ctx context.Context, id string) (*aggregate.SkillProposal, error)
	Pending(ctx context.Context) ([]*aggregate.SkillProposal, error)
	// Seen answers the candidate's cooldown: a pending proposal of this name holds
	// it whatever its op, a proposal of this op the owner accepted since the cutoff
	// holds it too, and so does one the owner dismissed while it was still open, so
	// the pass does not ask the owner twice about the same skill. A retirement the
	// pass wrote, and a dismissal of a proposal that had already gone stale, hold
	// nothing.
	Seen(ctx context.Context, name string, op enum.SkillProposalOp, since time.Time) (bool, error)
	// Declined lists the owner's refusals the candidate prompt shows: dismissals of
	// proposals that were still open, decided since the cutoff, newest first, at
	// most limit. A retirement and a stale close are not refusals, as in Seen.
	Declined(ctx context.Context, since time.Time, limit int) ([]*aggregate.SkillProposal, error)
	// Changes is the audit list of applied changes, standing or reverted,
	// newest apply first, capped at limit. It never reads or mutates a file.
	Changes(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error)
}

// SkillDecisions is the one write that decides a proposal. Commit stores the
// proposal's decision and the ownership row it leaves behind in one transaction,
// or neither. row is nil for a dismissal and must be present for an accept.
// A proposal decided meanwhile is a conflict, and so is a row whose precondition no
// longer holds: the name taken on a create, or the digest or level moved on a
// patch. The file write happens before the commit, and a failed commit is what
// the caller compensates, so a refused commit must not leave either write behind.
type SkillDecisions interface {
	Commit(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error
	// CommitRevert records the owner's revert of an applied change together
	// with the ownership row it leaves: row is the restored skill's row for a
	// patch, and nil for a create, whose row is removed. A change that is no
	// longer applied is a conflict and writes nothing.
	CommitRevert(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error
}

// SkillOwnership keeps the ownership row of each learned skill, keyed by its
// root and name: a same-named skill of another root must never answer for a
// learned one. A missing row is not found, reported with a stable error identity.
type SkillOwnership interface {
	Get(ctx context.Context, root enum.SkillRoot, name string) (*aggregate.SkillOwnership, error)
	// List returns every ownership row in one read: the skills page joins the
	// catalog with levels and pending counts in a constant number of queries,
	// never one per row.
	List(ctx context.Context) ([]*aggregate.SkillOwnership, error)
	// Save records an observed change; it never decides a proposal, so an
	// accept's row goes through SkillDecisions.Commit and never through here.
	// It is a compare-and-swap, like the writer's: an empty expectDigest writes
	// only when no row exists, and a non-empty one writes only while the stored
	// row's digest still equals it — a stale read must not overwrite a row a
	// commit moved meanwhile. A mismatched write is a conflict, a conditional
	// write against no row is not found.
	Save(ctx context.Context, o *aggregate.SkillOwnership, expectDigest string) error
}

// SkillDocument is the learned skill a writer renders: the domain values, never
// the file bytes. The adapter owns the SKILL.md format — frontmatter, escaping,
// layout — because the format written and the format read must live in one
// place, and the application must not know that YAML exists.
type SkillDocument struct {
	Name        string
	Description string
	Body        string
}

// SkillWritten is what a write left on disk: the path it was written to, which
// the proposal records, and the digest of the rendered bytes, which the
// ownership row records — the digest a later read compares against.
type SkillWritten struct {
	Path   string
	Digest string
}

// SkillFileDelete is one quarantined file removal. PrepareDelete hides the
// file behind this handle before the database decision commits; Finish makes
// the removal permanent, and Restore puts the bytes back when that decision
// is not recorded. Both are idempotent where the filesystem state already
// matches their outcome.
type SkillFileDelete interface {
	Name() string
	// LiveExists reports whether SKILL.md is present again at the live path.
	// Recovery uses it to tell a restorable rollback from debris left behind
	// by a newer file of the same name.
	LiveExists(ctx context.Context) (bool, error)
	Finish(ctx context.Context) error
	Restore(ctx context.Context) error
}

// SkillWriter writes learned skills into the nusashell root, the only root they
// live in. It renders the document itself and every digest covers the rendered
// whole file, frontmatter included. An empty expectDigest is create-only: the
// write is refused when the file already exists with other content. A non-empty
// expectDigest replaces the file only while its digest on disk still equals it.
// Either way, a file that already holds exactly the rendered bytes is a
// successful no-op rather than a conflict: it is what a retry of an accept whose
// commit failed finds, and the retry is how that row gets finished. A refused
// write is a conflict; archiving a missing skill is not found, and archiving
// one that no longer holds the digest the caller read is a conflict that
// moves nothing.
type SkillWriter interface {
	Write(ctx context.Context, root enum.SkillRoot, doc SkillDocument, expectDigest string) (SkillWritten, error)
	// Render is the exact SKILL.md Write would publish for doc, and the digest
	// Write records for those bytes. It writes nothing. The error is why the
	// file cannot be produced. An empty file is not a document.
	Render(doc SkillDocument) (file, digest string, err error)
	// Digest is the digest the document renders to: the value Write records for
	// it, and the one a catalog read of the same file reports. It writes nothing,
	// so the application can tell whether a file on disk is this document.
	Digest(doc SkillDocument) (string, error)
	// ValidateFile parses one exact SKILL.md and applies the domain's skill-file
	// rules. It returns the document the file carries and the digest of those
	// exact bytes; it writes nothing.
	ValidateFile(file string) (SkillDocument, string, error)
	// DigestFile is the digest of exact file bytes. It writes nothing.
	DigestFile(file string) string
	// WriteFile publishes exact validated bytes under the parsed skill's name with
	// the same compare-and-swap contract as Write. The application never re-renders
	// owner-edited bytes.
	WriteFile(ctx context.Context, root enum.SkillRoot, file string, expectDigest string) (SkillWritten, error)
	// Archive moves the skill out of the root only while its file still holds
	// expectDigest.
	Archive(ctx context.Context, root enum.SkillRoot, name, expectDigest string) error
	// PrepareDelete hides the skill's SKILL.md behind a restorable handle only
	// while the file still holds expectDigest. The digest is checked again after
	// the hiding rename, and a live file reappearing during the prepare is a
	// conflict. An editor can still publish a replacement after that check; no
	// local rename protocol can close that final window without a lock every
	// editor honors. Finish also removes the directory when empty;
	// supporting files keep it, since they are the owner's bytes.
	PrepareDelete(ctx context.Context, root enum.SkillRoot, name, expectDigest string) (SkillFileDelete, error)
	// PendingDeletes lists interrupted prepared deletions still restorable or
	// finishable. Recovery decides each one from whether its ownership row
	// survived; the writer itself does not know database state.
	PendingDeletes(ctx context.Context, root enum.SkillRoot) ([]SkillFileDelete, error)
}

// SkillDeletions removes a learned skill as one store decision: the ownership
// row goes away and every still-pending proposal for the name is retired in
// the same transaction. The retirement carries the decision values; completeness
// is the transaction's name-scoped write, never the caller's timing. The
// implementation coordinates the file removal so a stale file or ownership row
// refuses before either side is written.
type SkillDeletions interface {
	DeleteLearned(ctx context.Context, ownership *aggregate.SkillOwnership, retirement *aggregate.SkillProposalRetirement, expectDigest string) error
}

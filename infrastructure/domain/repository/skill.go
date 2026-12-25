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
// Digest covers the whole file, frontmatter included — it is what a patch is
// read against and what the writer's compare-and-swap compares.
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
	// Applying lists the proposals whose write-ahead record is stored but
	// whose decision never committed — the rows startup recovery settles.
	// Newest first is not promised; the order is storage order.
	Applying(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error)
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

// SkillDecisions is the one write that decides a proposal. BeginApply stores
// the write-ahead record — the applying status and the pre-image — before the
// first filesystem write, so a crash mid-write leaves enough to recover.
// ReleaseApply returns such a row to pending when recovery rolled its write
// back. Commit stores the proposal's decision and the ownership row it leaves
// behind in one transaction, or neither: an accept commits only a row still
// marked applying — proof the pre-image was recorded before the write — and a
// dismissal only a pending one. row is nil for a dismissal and for a delete —
// whose commit removes the target's row — and must be present for every other
// accept. A proposal decided meanwhile is a conflict, and so is a row whose
// precondition no longer holds: the name taken on a create, the digest or
// level moved on a patch or merge survivor, or a merge source's or delete
// target's row moved. The file write happens before the commit,
// and a failed commit is what the caller compensates, so a refused commit
// must not leave either write behind.
type SkillDecisions interface {
	// BeginApply marks a pending proposal applying and stores its pre-image,
	// compare-and-swapped on the pending status and the digest the caller
	// read. A patch's pre-image must already be on the proposal.
	BeginApply(ctx context.Context, p *aggregate.SkillProposal) error
	// ReleaseApply returns an applying proposal to pending with its pre-image
	// cleared, compare-and-swapped on the applying status. Recovery calls it
	// after rolling the interrupted write back.
	ReleaseApply(ctx context.Context, p *aggregate.SkillProposal) error
	Commit(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error
	// CommitRevert records the owner's revert of an applied change together
	// with the ownership rows it leaves: row is the restored skill's row for a
	// patch, merge survivor, or delete target — a merge also restores each
	// removed source's row from the proposal's own record — and nil for a
	// create, whose row is removed. A change that is no longer applied is a
	// conflict and writes nothing.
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
// place, and the application must not know that YAML exists. Files is the
// manifest's supporting files beside SKILL.md, empty for a SKILL.md-only skill.
type SkillDocument struct {
	Name        string
	Description string
	Body        string
	Files       []valueobject.SkillFile
}

// SkillWritten is what a write left on disk: the path it was written to, which
// the proposal records, and the manifest digest of what is now there — the
// rendered SKILL.md plus its supporting files — which the ownership row
// records and a later read compares against. For a skill with no supporting
// files the manifest digest is the SKILL.md digest.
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
// live in. It renders the document itself and every digest covers the whole
// manifest — the rendered SKILL.md plus the supporting files under
// references/, templates/, assets/, and scripts/ — so a change to one supporting file
// moves the identity a change and an ownership row record. expectDigest is the
// manifest digest the caller read: empty is create-only, refused when the skill
// already exists with other content; non-empty replaces only while the manifest
// on disk still digests to it. Either way, a manifest already holding exactly
// the written state is a successful no-op rather than a conflict: it is what a
// retry of an accept whose commit failed finds, and the retry is how that row
// gets finished. A refused write is a conflict; archiving a missing skill is
// not found, and archiving one that no longer holds the digest the caller read
// is a conflict that moves nothing.
type SkillWriter interface {
	Write(ctx context.Context, root enum.SkillRoot, doc SkillDocument, expectDigest string) (SkillWritten, error)
	// Render is the exact SKILL.md Write would publish for doc, and the digest
	// Write records for those bytes. It writes nothing. The error is why the
	// file cannot be produced. An empty file is not a document.
	Render(doc SkillDocument) (file, digest string, err error)
	// Digest is the digest the document's SKILL.md renders to: the value a
	// catalog read of the same file reports for a skill with no supporting
	// files. It writes nothing, so the application can tell whether a file on
	// disk is this document.
	Digest(doc SkillDocument) (string, error)
	// DigestManifest is the manifest digest Write records for doc: the
	// rendered SKILL.md plus doc.Files, canonically ordered. It writes
	// nothing. With no Files it equals Digest.
	DigestManifest(doc SkillDocument) (string, error)
	// WriteManifest publishes doc's whole manifest: the supporting files
	// first, SKILL.md last, then the paths in remove — and only those whose
	// bytes on disk still equal the content remove records — are deleted, so
	// a file the owner keeps in a class directory, or one whose content moved
	// since it was recorded, is never touched. remove is the recorded sweep
	// set keyed by path with the bytes each path must still hold for the
	// sweep to take it (see valueobject.ManifestRemovals for the set itself):
	// paths the previous manifest recorded that this one does not. Paths are
	// validated like manifest paths, missing ones are ignored, and a path the
	// new manifest names is never removed. The compare-and-swap contract is
	// Write's, on the manifest digest — which covers the manifest the write
	// leaves on disk, owner files included.
	WriteManifest(ctx context.Context, root enum.SkillRoot, doc SkillDocument, remove map[string]string, expectDigest string) (SkillWritten, error)
	// WriteManifestFile publishes exact SKILL.md bytes plus the supporting
	// files map under the same contract and the same remove set. The revert
	// and recovery paths use it to restore a stored pre-image byte for byte;
	// the supporting files' text is the caller's responsibility — path, size,
	// and count limits still apply.
	WriteManifestFile(ctx context.Context, root enum.SkillRoot, file string, files map[string]string, remove map[string]string, expectDigest string) (SkillWritten, error)
	// RemoveManifestFiles deletes exactly the paths in remove — each removed
	// only while its bytes on disk still equal the content the map records —
	// inside the named skill's directory, then drops the directory when
	// nothing remains. It never touches SKILL.md: the caller has already
	// proven the commit point does not hold the change's bytes. It is the
	// rollback half of an interrupted create, whose pre-image is "no skill".
	RemoveManifestFiles(ctx context.Context, root enum.SkillRoot, name string, remove map[string]string) error
	// ReadFiles reads the supporting files of the named skill — every regular
	// file under references/, templates/, assets/, and scripts/ that is not a dotfile —
	// keyed by slash-separated path relative to the skill directory. It
	// applies the manifest's size limits and refuses symlinks and paths that
	// would leave the skill directory. A skill with none reads as an empty
	// map, not an error.
	ReadFiles(ctx context.Context, root enum.SkillRoot, name string) (map[string]string, error)
	// ValidateFile parses one exact SKILL.md and applies the domain's skill-file
	// rules. It returns the document the file carries and the digest of those
	// exact bytes; it writes nothing.
	ValidateFile(file string) (SkillDocument, string, error)
	// DigestFile is the digest of exact file bytes. It writes nothing.
	DigestFile(file string) string
	// WriteFile publishes exact validated SKILL.md bytes under the parsed
	// skill's name with the same compare-and-swap contract as Write, on the
	// manifest digest: the supporting files already on disk stay untouched and
	// count toward the identity. The application never re-renders
	// owner-edited bytes.
	WriteFile(ctx context.Context, root enum.SkillRoot, file string, expectDigest string) (SkillWritten, error)
	// Archive moves the skill's whole directory — SKILL.md and supporting
	// files — out of the root only while its manifest still holds
	// expectDigest.
	Archive(ctx context.Context, root enum.SkillRoot, name, expectDigest string) error
	// PrepareDelete hides the skill's SKILL.md and its manifest-class
	// directories behind a restorable handle only while the manifest still
	// holds expectDigest. The digest is checked again after the hiding
	// renames, and a live file reappearing during the prepare is a conflict.
	// An editor can still publish a replacement after that check; no local
	// rename protocol can close that final window without a lock every editor
	// honors. Finish removes the quarantined bytes and then the directory when
	// nothing else remains; files outside the manifest classes are the
	// owner's bytes and keep it.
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
	// ForgetMissing drops the ownership row of every learned skill whose file
	// is gone from the learned root, and retires that name's still-open
	// proposals in the same transaction. It answers the names it dropped. A
	// file that is present but does not parse keeps its row, and so does a name
	// an interrupted delete still hides. A learned root that is itself missing
	// drops nothing. No file is written.
	ForgetMissing(ctx context.Context, retirement *aggregate.SkillProposalRetirement) ([]string, error)
}

// SkillResetResult is what a learned-library reset removed: the discoverable
// skill directories the quarantine held, and every proposal row the decision
// transaction deleted — pending, applying, and decided alike.
type SkillResetResult struct {
	RemovedSkills    int `json:"removedSkills"`
	RemovedProposals int `json:"removedProposals"`
}

// SkillResetSummary is what a reset would remove, for the confirm dialog.
// LearnedSkills counts the discoverable skill directories directly in the
// learned root — unfiltered by shadowing, because the reset takes the whole
// root — not the effective catalog. Proposals counts every stored proposal
// row. Available is true while anything remains to remove: residual
// ownership or proposal rows, learned-root debris such as .archive, or an
// interrupted wipe's quarantine — so a history-only library still offers
// the reset that empties it.
type SkillResetSummary struct {
	LearnedSkills int  `json:"learnedSkills"`
	Proposals     int  `json:"proposals"`
	Available     bool `json:"available"`
}

// SkillResets is the learned library's whole-reset port. ResetLearned wipes
// the nusashell root and every stored proposal and nusashell ownership row
// as one roll-forward decision: the root is renamed to a reserved hidden
// quarantine — the intent marker — the database deletes commit, and only
// then are the quarantined bytes removed permanently. A failure after the
// rename leaves the marker, ordinary writes fail closed on
// CheckResetPending until a retry or boot recovery settles it, and
// ResetSummary still answers so the owner can retry. ResetSummary and
// CheckResetPending write nothing.
type SkillResets interface {
	ResetLearned(ctx context.Context) (SkillResetResult, error)
	ResetSummary(ctx context.Context) (SkillResetSummary, error)
	// CheckResetPending fails while an interrupted wipe's quarantine marker
	// exists — the state ordinary library writes must refuse rather than
	// race the settlement.
	CheckResetPending(ctx context.Context) error
}

// SkillDraftDir is a skill directory staged outside the catalog, read the
// way the validator needs it.
type SkillDraftDir struct {
	Name            string                  // frontmatter name
	Description     string                  // frontmatter description
	FrontmatterKeys []string                // every top-level frontmatter key, in file order
	Body            string                  // SKILL.md after the frontmatter
	Files           []valueobject.SkillFile // every regular file under dir except SKILL.md: slash path relative to dir, UTF-8 content, Evidence nil
}

// SkillDrafts reads a staged skill directory. dir is absolute. A missing
// SKILL.md, unparsable frontmatter, a non-UTF-8 file, or more than 1 MiB in total is an error.
type SkillDrafts interface {
	ReadDraft(ctx context.Context, dir string) (SkillDraftDir, error)
}

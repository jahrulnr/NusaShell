package aggregate

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrSkillProposalDecided reports that the proposal already has its decision.
var ErrSkillProposalDecided = errors.New("this proposal was already decided")

// SkillProposal is one learned-skill change the loop made: a new skill
// (create) or a rewrite of one the library holds (patch). The pass admits it
// and applies it at once; the owner may revert it afterwards. A patch is read
// against the digest of the whole SKILL.md it rewrites, so applying it never
// lands on a file that changed since.
type SkillProposal struct {
	id            string
	op            enum.SkillProposalOp
	kind          enum.SkillKind
	name          string
	description   string
	body          string
	reason        string
	evidence      string
	evidenceKind  enum.SkillEvidenceKind
	tool          string
	targetName    string
	targetDigest  string
	targetLevel   enum.SkillLevel
	status        enum.SkillProposalStatus
	acceptedPath  string
	acceptedLevel enum.SkillLevel
	dismissReason string
	// originalDigest is the digest of the file as admitted. currentFile holds
	// exact replacement bytes only on rows from the retired edit lane;
	// currentDigest is the digest of the file applying would write.
	// acceptedDigest is the digest the apply recorded.
	originalDigest string
	currentFile    string
	currentDigest  string
	acceptedDigest string
	// previousFile is the exact SKILL.md a patch replaced, kept so a revert can
	// put it back; empty for a create. revertedAt is when the owner reverted
	// the applied change; zero while it stands.
	previousFile string
	revertedAt   time.Time
	createdAt    time.Time
	decidedAt    time.Time
	// evidenceAt is when the cited evidence happened, for the owner to read beside
	// it; zero when the turn carried no time.
	evidenceAt time.Time
	// decidedOpen records whether the proposal was still open when it was
	// dismissed. Closing one that had already gone stale only clears it from the
	// queue, so such a dismissal holds no name and no refusal. Read for a
	// dismissal only.
	decidedOpen bool
}

// SkillProposalInput is what a skill proposal says it would do. TargetLevel is the
// level of the target as the caller read it; only an agent-level skill may be patched.
// EvidenceAt is when the evidence happened; zero when the turn carries no time.
type SkillProposalInput struct {
	Op                enum.SkillProposalOp
	Kind              enum.SkillKind
	Tool              string
	Name, Description string
	Body, Evidence    string
	EvidenceKind      enum.SkillEvidenceKind
	EvidenceAt        time.Time
	Reason            string
	TargetName        string
	TargetDigest      string
	TargetLevel       enum.SkillLevel
}

// NewSkillProposal refuses a draft that breaks a skill rule, with every broken
// rule in the error. The op, kind, and evidence kind must parse first.
func NewSkillProposal(id string, in SkillProposalInput, now time.Time) (*SkillProposal, error) {
	vo, err := valueobject.NewID("sprop", id)
	if err != nil {
		return nil, err
	}
	op, ok := enum.ParseSkillProposalOp(string(in.Op))
	if !ok {
		return nil, fmt.Errorf("skill proposal op %q is not one of create, patch", in.Op)
	}
	kind, ok := enum.ParseSkillKind(string(in.Kind))
	if !ok {
		return nil, fmt.Errorf("skill kind %q is not one of tool, method", in.Kind)
	}
	evidenceKind, ok := enum.ParseSkillEvidenceKind(string(in.EvidenceKind))
	if !ok {
		return nil, fmt.Errorf("evidence kind %q is not one of quote, rewrite, repeat, call", in.EvidenceKind)
	}
	if now.IsZero() {
		return nil, errors.New("a proposal carries when it was created")
	}
	if vs := CheckSkillDraft(in); len(vs) > 0 {
		msgs := make([]string, len(vs))
		for i, v := range vs {
			msgs[i] = v.Message
		}
		return nil, errors.New(strings.Join(msgs, "; "))
	}
	return &SkillProposal{id: vo.String(), op: op, kind: kind, name: in.Name, description: in.Description, body: in.Body, evidence: in.Evidence, evidenceKind: evidenceKind, evidenceAt: in.EvidenceAt, tool: in.Tool, reason: in.Reason, targetName: in.TargetName, targetDigest: in.TargetDigest, targetLevel: in.TargetLevel, status: enum.SkillProposalPending, createdAt: now}, nil
}

// SetStored restores a proposal from storage. Each status carries only its own
// decision: an accepted proposal keeps the path and level it was written to, a
// dismissed one keeps its reason, a reverted one keeps both — the owner's
// reason may be empty — and a pending one keeps neither. decidedOpen is
// restored as stored; only a dismissal's value means anything.
func (p *SkillProposal) SetStored(status enum.SkillProposalStatus, acceptedPath string, acceptedLevel enum.SkillLevel, dismissReason string, createdAt, decidedAt time.Time, decidedOpen bool) error {
	acceptedPath, dismissReason = strings.TrimSpace(acceptedPath), strings.TrimSpace(dismissReason)
	if createdAt.IsZero() {
		return errors.New("a stored proposal carries when it was created")
	}
	switch status {
	case enum.SkillProposalPending:
		if acceptedPath != "" || acceptedLevel != "" || dismissReason != "" || !decidedAt.IsZero() {
			return errors.New("a pending proposal has no decision to restore")
		}
	case enum.SkillProposalAccepted, enum.SkillProposalReverted:
		if acceptedPath == "" || decidedAt.IsZero() || (status == enum.SkillProposalAccepted && dismissReason != "") {
			return errors.New("an applied proposal names the path it was written to and when it was applied")
		}
		if _, ok := enum.ParseSkillLevel(string(acceptedLevel)); !ok {
			return fmt.Errorf("skill level %q is not one of user, agent", acceptedLevel)
		}
		// A stored state must be one Accept could produce — enforcement ahead
		// of advertisement: a patch is accepted only at agent level, so no
		// row hydrating one at the owner's level may come back to life.
		if p.op == enum.SkillProposalPatch && acceptedLevel != enum.SkillLevelAgent {
			return errors.New("an accepted patch is stored at agent level")
		}
	case enum.SkillProposalDismissed:
		if dismissReason == "" || decidedAt.IsZero() || acceptedPath != "" || acceptedLevel != "" {
			return errors.New("a dismissed proposal says why and when it was decided")
		}
	default:
		return fmt.Errorf("skill proposal status %q is not one of pending, accepted, dismissed, reverted", status)
	}
	p.status, p.acceptedPath, p.acceptedLevel, p.dismissReason = status, acceptedPath, acceptedLevel, dismissReason
	p.createdAt, p.decidedAt, p.decidedOpen = createdAt, decidedAt, decidedOpen
	return nil
}

// SetFileState stamps the digest of the file as admitted. The original digest
// never moves; currentFile stays empty, and the
// current digest starts as the original one.
func (p *SkillProposal) SetFileState(originalDigest string) error {
	if p.status != enum.SkillProposalPending {
		return ErrSkillProposalDecided
	}
	if strings.TrimSpace(originalDigest) == "" {
		return errors.New("a proposal carries the digest of the file it was admitted with")
	}
	if p.originalDigest != "" {
		return errors.New("the admitted digest of a proposal is immutable")
	}
	p.originalDigest, p.currentDigest = originalDigest, originalDigest
	return nil
}

// AcceptWithDigest is Accept plus the digest of the exact bytes the write
// published. The decision row stores it so history never has to trust the
// mutable ownership row for what was accepted.
func (p *SkillProposal) AcceptWithDigest(path string, level enum.SkillLevel, now time.Time, digest string) error {
	if strings.TrimSpace(digest) == "" {
		return errors.New("an accepted skill records the digest it wrote")
	}
	if err := p.Accept(path, level, now); err != nil {
		return err
	}
	p.acceptedDigest = digest
	return nil
}

// SetStoredHistory restores what a revert needs and what it left: the file a
// patch replaced and when the owner reverted the change. revertedAt is set
// exactly when the status is reverted, so call it after SetStored.
func (p *SkillProposal) SetStoredHistory(previousFile string, revertedAt time.Time) error {
	if (p.status == enum.SkillProposalReverted) == revertedAt.IsZero() {
		return errors.New("a reverted proposal, and only a reverted one, carries when it was reverted")
	}
	if previousFile != "" && p.op != enum.SkillProposalPatch {
		return errors.New("only a patch replaces a file")
	}
	p.previousFile, p.revertedAt = previousFile, revertedAt
	return nil
}

// SetPreviousFile records the exact SKILL.md a patch is about to replace, so
// a revert can put those bytes back. It is set before the change is applied.
func (p *SkillProposal) SetPreviousFile(file string) error {
	if p.status != enum.SkillProposalPending {
		return ErrSkillProposalDecided
	}
	if p.op != enum.SkillProposalPatch {
		return errors.New("a create replaces no file")
	}
	if strings.TrimSpace(file) == "" {
		return errors.New("a patch records the file it replaces")
	}
	p.previousFile = file
	return nil
}

// Revert records that the owner reverted an applied change. The reason is the
// owner's and may be empty; it is kept where a dismissal keeps its reason and
// holds the name the same way, so the loop does not apply the change again
// inside the cooldown. It may not open with SupersededReasonPrefix.
func (p *SkillProposal) Revert(reason string, now time.Time) error {
	if p.status != enum.SkillProposalAccepted {
		return errors.New("only an applied change can be reverted")
	}
	reason = strings.TrimSpace(reason)
	if strings.HasPrefix(reason, SupersededReasonPrefix) {
		return errors.New(`a revert reason may not open with "superseded:", the reason the pass writes for the proposals it retires`)
	}
	if now.IsZero() {
		return errors.New("a revert carries when it was made")
	}
	p.status, p.dismissReason, p.revertedAt = enum.SkillProposalReverted, reason, now
	return nil
}

// SetStoredFileState restores the exact-file digests. Empty values hydrate rows
// written before exact-file editing existed; new rows stamp them before Add.
func (p *SkillProposal) SetStoredFileState(originalDigest, currentFile, currentDigest, acceptedDigest string) {
	p.originalDigest, p.currentFile, p.currentDigest, p.acceptedDigest = originalDigest, currentFile, currentDigest, acceptedDigest
}

// Accept records that the owner took the proposal, at the path it was written
// to and the level the owner chose. A patch keeps the skill's level, so it is
// accepted only at agent level; accepting it as the owner's would record a
// decision the write path cannot carry out.
func (p *SkillProposal) Accept(path string, level enum.SkillLevel, now time.Time) error {
	if p.status != enum.SkillProposalPending {
		return ErrSkillProposalDecided
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("an accepted skill is written to a path")
	}
	if _, ok := enum.ParseSkillLevel(string(level)); !ok {
		return fmt.Errorf("skill level %q is not one of user, agent", level)
	}
	if p.op == enum.SkillProposalPatch && level != enum.SkillLevelAgent {
		return errors.New("a patch keeps the skill's level, so it is accepted at agent level")
	}
	if now.IsZero() {
		return errors.New("a decision carries when it was made")
	}
	p.status, p.acceptedPath, p.acceptedLevel, p.decidedAt = enum.SkillProposalAccepted, path, level, now
	return nil
}

// SupersededReasonPrefix opens the reason the pass writes when it retires a
// pending proposal the owner can no longer accept. A retirement is not the
// owner's decision, so the cooldown does not hold a name for it; the store reads
// this prefix to tell the two apart. The owner's own reasons may not open with it.
const SupersededReasonPrefix = "superseded: "

// SkillProposalRetirement is the decision a retirement writes to every
// still-pending row of one name. It carries values rather than a mutated
// proposal because a delete must retire rows the transaction can see, not
// only rows the caller happened to read before it began. Reason includes
// SupersededReasonPrefix, and the retirement is never an open dismissal.
type SkillProposalRetirement struct {
	reason    string
	decidedAt time.Time
}

// NewSkillProposalRetirement validates the same cause and timestamp rules as
// Supersede without needing a proposal row to mutate.
func NewSkillProposalRetirement(cause string, decidedAt time.Time) (*SkillProposalRetirement, error) {
	cause = strings.TrimSpace(cause)
	if cause == "" {
		return nil, errors.New("a superseded proposal says what changed")
	}
	if decidedAt.IsZero() {
		return nil, errors.New("a decision carries when it was made")
	}
	return &SkillProposalRetirement{reason: SupersededReasonPrefix + cause, decidedAt: decidedAt}, nil
}

func (r *SkillProposalRetirement) Reason() string       { return r.reason }
func (r *SkillProposalRetirement) DecidedAt() time.Time { return r.decidedAt }

// Dismiss records that the owner turned the proposal down, and why. The reason
// may not open with SupersededReasonPrefix, the prefix the pass writes itself.
// open says whether the proposal was still one the owner could accept when it
// was closed. Closing one that had already gone stale clears it from the queue;
// it is not a refusal of the procedure, so it holds no name and no refusal.
func (p *SkillProposal) Dismiss(reason string, now time.Time, open bool) error {
	if p.status != enum.SkillProposalPending {
		return ErrSkillProposalDecided
	}
	if strings.HasPrefix(strings.TrimSpace(reason), SupersededReasonPrefix) {
		return errors.New(`a dismissal may not open with "superseded:", the reason the pass writes for the proposals it retires`)
	}
	return p.dismiss(reason, now, open)
}

// Supersede retires a pending proposal the pass has proved the owner can no
// longer accept: the state it was read against is no longer the state on disk,
// so accept would refuse it. The row stays, dismissed with the cause, so the
// owner can read what was proposed and why it fell away.
func (p *SkillProposal) Supersede(cause string, now time.Time) error {
	retirement, err := NewSkillProposalRetirement(cause, now)
	if err != nil {
		return err
	}
	// A retirement is only ever of a proposal that is no longer open.
	return p.dismiss(retirement.reason, retirement.decidedAt, false)
}

func (p *SkillProposal) dismiss(reason string, now time.Time, open bool) error {
	if p.status != enum.SkillProposalPending {
		return ErrSkillProposalDecided
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("a dismissal says why")
	}
	if now.IsZero() {
		return errors.New("a decision carries when it was made")
	}
	p.status, p.dismissReason, p.decidedAt, p.decidedOpen = enum.SkillProposalDismissed, reason, now, open
	return nil
}

// Changes reports whether a patch's target, as the last observed ownership row
// records it, is no longer the file the patch was read against, or is no longer
// an agent-level skill the loop may rewrite. The row moves only when the owner's
// file is observed, so a change the row has not seen yet is not reported here.
// A create has no target and never changes.
func (p *SkillProposal) Changes(target *SkillOwnership) bool {
	if p.op != enum.SkillProposalPatch {
		return false
	}
	return target == nil || target.Root() != enum.SkillRootNusashell || target.Level() != enum.SkillLevelAgent || target.Name() != p.targetName || target.Digest() != p.targetDigest
}

func (p *SkillProposal) Tool() string { return p.tool }

func (p *SkillProposal) ID() string                           { return p.id }
func (p *SkillProposal) Op() enum.SkillProposalOp             { return p.op }
func (p *SkillProposal) Kind() enum.SkillKind                 { return p.kind }
func (p *SkillProposal) Name() string                         { return p.name }
func (p *SkillProposal) Description() string                  { return p.description }
func (p *SkillProposal) Body() string                         { return p.body }
func (p *SkillProposal) Reason() string                       { return p.reason }
func (p *SkillProposal) Evidence() string                     { return p.evidence }
func (p *SkillProposal) EvidenceKind() enum.SkillEvidenceKind { return p.evidenceKind }
func (p *SkillProposal) TargetName() string                   { return p.targetName }
func (p *SkillProposal) TargetDigest() string                 { return p.targetDigest }
func (p *SkillProposal) TargetLevel() enum.SkillLevel         { return p.targetLevel }
func (p *SkillProposal) Status() enum.SkillProposalStatus     { return p.status }
func (p *SkillProposal) AcceptedPath() string                 { return p.acceptedPath }
func (p *SkillProposal) AcceptedLevel() enum.SkillLevel       { return p.acceptedLevel }

// DismissReason is the reason of a dismissal, or the owner's reason for a revert.
func (p *SkillProposal) DismissReason() string { return p.dismissReason }
func (p *SkillProposal) CreatedAt() time.Time  { return p.createdAt }
func (p *SkillProposal) DecidedAt() time.Time  { return p.decidedAt }
func (p *SkillProposal) DecidedOpen() bool     { return p.decidedOpen }
func (p *SkillProposal) EvidenceAt() time.Time { return p.evidenceAt }

func (p *SkillProposal) OriginalDigest() string { return p.originalDigest }
func (p *SkillProposal) CurrentFile() string    { return p.currentFile }
func (p *SkillProposal) CurrentDigest() string  { return p.currentDigest }
func (p *SkillProposal) AcceptedDigest() string { return p.acceptedDigest }
func (p *SkillProposal) PreviousFile() string   { return p.previousFile }
func (p *SkillProposal) RevertedAt() time.Time  { return p.revertedAt }

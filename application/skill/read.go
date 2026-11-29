package skill

import (
	"context"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ProposalRead is one pending proposal the owner reads before accepting it.
// File is the whole SKILL.md accept would write, never a patch against the
// live file, and Digest is the digest accept must echo. When the renderer
// cannot produce that file, Unreadable is true, UnreadableCause says why,
// and File and Digest are empty — never an empty file presented as the body.
type ProposalRead struct {
	ID              string
	Op              string
	Kind            string
	Name            string
	Target          string
	Root            string
	Level           string
	Description     string
	File            string
	Digest          string
	Reason          string
	EvidenceKind    string
	Evidence        string
	EvidenceAt      time.Time
	Open            bool
	StaleCause      string
	Unreadable      bool
	UnreadableCause string
}

// Read returns one pending proposal and the file accept would write. A missing
// id, or one that is no longer pending, is not found. A pending proposal the
// owner can no longer accept is a conflict whose message is the queue's
// stale cause; the proposal stays pending. Reading writes nothing.
func Read(ctx context.Context, deps ListDeps, id, workspace string) (ProposalRead, error) {
	p, err := deps.Proposals.Get(ctx, id)
	if err != nil {
		return ProposalRead{}, err
	}
	if p.Status() != enum.SkillProposalPending {
		return ProposalRead{}, apperror.New(404, "no such skill proposal", nil)
	}
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, workspace, []*aggregate.SkillProposal{p})
	if err != nil {
		return ProposalRead{}, err
	}
	out := proposalReadOf(p)
	if !st.open(p) {
		return ProposalRead{}, apperror.New(409, st.supersedeCause(p), nil)
	}
	out.Open = true
	file, digest, cause, unreadable := proposalExactFile(deps.Writer, p)
	if unreadable {
		out.Unreadable = true
		out.UnreadableCause = cause
		return out, nil
	}
	out.File = file
	out.Digest = digest
	return out, nil
}

func proposalReadOf(p *aggregate.SkillProposal) ProposalRead {
	return ProposalRead{
		ID:           p.ID(),
		Op:           string(p.Op()),
		Kind:         string(p.Kind()),
		Name:         p.Name(),
		Target:       p.TargetName(),
		Root:         string(enum.SkillRootNusashell),
		Level:        string(enum.SkillLevelAgent),
		Description:  p.Description(),
		Reason:       p.Reason(),
		EvidenceKind: string(p.EvidenceKind()),
		Evidence:     p.Evidence(),
		EvidenceAt:   p.EvidenceAt(),
	}
}

func proposalDocument(p *aggregate.SkillProposal) repository.SkillDocument {
	return repository.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body()}
}

// proposalExactFile is the whole file accept would write now: the owner's exact
// edit when one exists, otherwise the writer's rendering of the admitted
// document. A stored exact file is never re-rendered.
func proposalExactFile(writer repository.SkillWriter, p *aggregate.SkillProposal) (file, digest, cause string, unreadable bool) {
	if writer == nil {
		return "", "", "the skill file cannot be rendered", true
	}
	if p.CurrentFile() != "" {
		return p.CurrentFile(), writer.DigestFile(p.CurrentFile()), "", false
	}
	return skillFile(writer, proposalDocument(p))
}

// skillFile is the whole file accept would write. A renderer that fails, or
// that returns an empty file or no digest, is unreadable: the cause is set
// and the file is not returned.
func skillFile(writer repository.SkillWriter, doc repository.SkillDocument) (file, digest, cause string, unreadable bool) {
	if writer == nil {
		return "", "", "the skill file cannot be rendered", true
	}
	file, digest, err := writer.Render(doc)
	if err != nil {
		cause = strings.TrimSpace(err.Error())
		if cause == "" {
			cause = "the skill file cannot be rendered"
		}
		return "", "", cause, true
	}
	if strings.TrimSpace(file) == "" {
		return "", "", "the renderer produced an empty file", true
	}
	if digest == "" {
		return "", "", "the renderer produced no digest", true
	}
	return file, digest, "", false
}

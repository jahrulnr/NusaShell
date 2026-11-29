package skill

import (
	"context"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// EditDeps are the proposal read dependencies plus the catalog byte budget.
type EditDeps struct {
	ListDeps
	Budget int
}

// EditInput is one owner replacement of a pending proposal's exact file.
// Digest is the digest the owner read; the store uses it as the compare-and-swap
// token. File is the whole SKILL.md, never a diff.
type EditInput struct {
	ID        string
	Digest    string
	File      string
	Workspace string
}

// Edit replaces a pending proposal's file before the owner accepts it. The
// writer owns parsing and the file rules; application refreshes only the
// description and body that reads and budget accounting use. Name, op, target,
// root, and path are not editable. The compare-and-swap itself is one store
// statement, so a concurrent edit or decision cannot be overwritten by this
// one's stale read.
func Edit(ctx context.Context, deps EditDeps, in EditInput) (ProposalRead, error) {
	p, err := deps.Proposals.Get(ctx, in.ID)
	if err != nil {
		return ProposalRead{}, err
	}
	if p.Status() != enum.SkillProposalPending {
		return ProposalRead{}, apperror.New(409, "this proposal was already decided", nil)
	}
	if deps.Writer == nil {
		return ProposalRead{}, apperror.New(400, "the skill file cannot be validated", nil)
	}
	doc, digest, err := deps.Writer.ValidateFile(in.File)
	if err != nil {
		return ProposalRead{}, err
	}
	if doc.Name != p.Name() {
		return ProposalRead{}, apperror.New(400, "an edit keeps the proposal's skill name; name, root, and path are locked", nil)
	}
	if strings.TrimSpace(in.Digest) == "" {
		return ProposalRead{}, apperror.New(400, "an edit carries the digest of the file it replaces", nil)
	}

	catalog, _, err := catalogView(ctx, deps.Catalog, deps.Folders, in.Workspace)
	if err != nil {
		return ProposalRead{}, err
	}
	rowName := p.Name()
	total := len(doc.Name) + len(doc.Description)
	for _, s := range catalog.Skills {
		if p.Op() == enum.SkillProposalPatch && s.Source == string(enum.SkillRootNusashell) && s.Name == rowName {
			continue
		}
		total += len(s.Name) + len(s.Description)
	}
	if deps.Budget <= 0 {
		return ProposalRead{}, apperror.New(409, "no catalog budget is set; the owner sets it", nil)
	}
	if total > deps.Budget {
		over := total - deps.Budget
		return ProposalRead{}, apperror.NewCatalogOverage(fmt.Sprintf("the catalog would be over its byte budget by %s bytes; make room before editing", withCommas(over)), over)
	}

	expect := p.CurrentDigest()
	if expect == "" {
		// Rows admitted before exact-file editing carry no token. The first edit
		// stamps the writer's rendering as their original digest; because the
		// stored CAS token is still empty, the client digest itself must be
		// checked here before the one-statement update uses that empty legacy
		// token. Any edit that lands first fills the token and this one conflicts.
		_, renderedDigest, cause, unreadable := skillFile(deps.Writer, proposalDocument(p))
		if unreadable {
			return ProposalRead{}, apperror.New(409, cause, nil)
		}
		if strings.TrimSpace(in.Digest) != renderedDigest {
			return ProposalRead{}, apperror.New(409, "the proposal changed since it was read", nil)
		}
		if err := p.SetFileState(renderedDigest); err != nil {
			return ProposalRead{}, apperror.New(409, err.Error(), nil)
		}
	}
	if expect != "" && strings.TrimSpace(in.Digest) != expect {
		return ProposalRead{}, apperror.New(409, "the proposal changed since it was read", nil)
	}
	if err := p.EditFile(doc.Description, doc.Body, in.File, digest); err != nil {
		return ProposalRead{}, apperror.New(409, err.Error(), nil)
	}
	if err := deps.Proposals.UpdateEdit(ctx, p, expect); err != nil {
		return ProposalRead{}, err
	}
	return Read(ctx, deps.ListDeps, in.ID, in.Workspace)
}

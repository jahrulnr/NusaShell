package skill

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The doubles record their call order, because the orchestration is the
// contract: preconditions before the write, the write before the commit, no
// commit when any check refuses.
type decideWorld struct {
	proposals map[string]*aggregate.SkillProposal
	rows      map[string]*aggregate.SkillOwnership
	files     map[string]string
	// support holds each fake skill's manifest files by skill-relative path,
	// keyed like files. Worlds built before manifests leave it nil; the
	// writer seeds it on first use.
	support    map[string]map[string]string
	catalog    []repository.Skill
	calls      []string
	commitFail bool
	// The hooks cancel a request at the exact step a client disconnect can
	// reach, so the doubles can prove what still commits afterwards.
	afterWrite        func()
	afterArchive      func()
	afterOwnershipGet func()
	renderErr         error
	renderBlank       bool
	// elsewhere names a skill that is live only in some other workspace
	// folder, so the focus catalog does not carry it.
	elsewhere map[string]string
}

func decideDoc() repository.SkillDocument {
	return repository.SkillDocument{Name: "release-notes", Description: "Use when writing release notes", Body: "## Steps\n1. read the log\n2. group by area"}
}

func decideRender(doc repository.SkillDocument) string {
	return doc.Name + "\n" + doc.Description + "\n" + doc.Body
}

func (w *decideWorld) Get(ctx context.Context, id string) (*aggregate.SkillProposal, error) {
	if p, ok := w.proposals[id]; ok {
		return p, nil
	}
	return nil, apperror.NewNotFoundError("proposal", nil)
}

func (w *decideWorld) GetOwnership() {}

func (w *decideWorld) writeOrder(mark string) { w.calls = append(w.calls, mark) }

type decideProposals struct{ w *decideWorld }

// snapshot rebuilds a proposal the way a fresh read would hand it out: the
// stored state, never the caller's in-memory mutations.
func (d decideProposals) snapshot(p *aggregate.SkillProposal) (*aggregate.SkillProposal, error) {
	in := aggregate.SkillProposalInput{
		Op: p.Op(), Kind: p.Kind(), Tool: p.Tool(),
		Name: p.Name(), Description: p.Description(), Body: p.Body(),
		Evidence: p.Evidence(), EvidenceKind: p.EvidenceKind(), Reason: p.Reason(),
		EvidenceAt: p.EvidenceAt(),
		TargetName: p.TargetName(), TargetDigest: p.TargetDigest(), TargetLevel: p.TargetLevel(),
		Files: p.Files(), Sources: p.Sources(),
	}
	q, err := aggregate.NewSkillProposal(p.ID(), in, p.CreatedAt())
	if err != nil {
		return nil, err
	}
	if err := q.SetStored(p.Status(), p.AcceptedPath(), p.AcceptedLevel(), p.DismissReason(), p.CreatedAt(), p.DecidedAt(), p.DecidedOpen()); err != nil {
		return nil, err
	}
	q.SetStoredFileState(p.OriginalDigest(), p.CurrentFile(), p.CurrentDigest(), p.AcceptedDigest())
	if err := q.SetStoredHistory(p.PreviousFile(), p.RevertedAt()); err != nil {
		return nil, err
	}
	if err := q.SetStoredManifest(p.Files(), p.PreviousFiles()); err != nil {
		return nil, err
	}
	return q, nil
}

func (d decideProposals) Add(ctx context.Context, p *aggregate.SkillProposal) error {
	// The store keeps the state Add saw: later in-memory decisions on the
	// caller's copy are not the database's until a commit writes them.
	snap, err := d.snapshot(p)
	if err != nil {
		return err
	}
	d.w.proposals[p.ID()] = snap
	return nil
}
func (d decideProposals) Get(ctx context.Context, id string) (*aggregate.SkillProposal, error) {
	p, err := d.w.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return d.snapshot(p)
}

// Declined mirrors the store's read: the owner's reverts, and dismissals of
// proposals that were open when they closed, newest refusal first, within the
// window. A retirement is not a refusal.
func (d decideProposals) Declined(ctx context.Context, since time.Time, limit int) ([]*aggregate.SkillProposal, error) {
	var out []*aggregate.SkillProposal
	for _, p := range d.w.proposals {
		revert := p.Status() == enum.SkillProposalReverted && !p.RevertedAt().Before(since)
		dismissal := p.Status() == enum.SkillProposalDismissed && p.DecidedOpen() && !p.DecidedAt().Before(since) &&
			!strings.HasPrefix(p.DismissReason(), aggregate.SupersededReasonPrefix)
		if !revert && !dismissal {
			continue
		}
		q, err := d.Get(ctx, p.ID())
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].DecidedAt().Equal(out[j].DecidedAt()) {
			return out[i].DecidedAt().After(out[j].DecidedAt())
		}
		return out[i].ID() > out[j].ID()
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Changes mirrors the store's audit read: every applied row, standing or
// reverted, newest apply first.
func (d decideProposals) Changes(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	var out []*aggregate.SkillProposal
	for _, p := range d.w.proposals {
		if p.Status() != enum.SkillProposalAccepted && p.Status() != enum.SkillProposalReverted {
			continue
		}
		q, err := d.Get(ctx, p.ID())
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].DecidedAt().Equal(out[j].DecidedAt()) {
			return out[i].DecidedAt().After(out[j].DecidedAt())
		}
		return out[i].ID() > out[j].ID()
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (d decideProposals) Pending(ctx context.Context) ([]*aggregate.SkillProposal, error) {
	var out []*aggregate.SkillProposal
	for _, p := range d.w.proposals {
		if p.Status() != enum.SkillProposalPending {
			continue
		}
		q, err := d.Get(ctx, p.ID())
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

// Applying mirrors the store's write-ahead read: every row marked applying,
// as the copies a fresh read would hand out.
func (d decideProposals) Applying(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	var out []*aggregate.SkillProposal
	for _, p := range d.w.proposals {
		if p.Status() != enum.SkillProposalApplying {
			continue
		}
		q, err := d.Get(ctx, p.ID())
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

func (d decideProposals) Seen(ctx context.Context, name string, op enum.SkillProposalOp, since time.Time) (bool, error) {
	for _, p := range d.w.proposals {
		if p.Name() != name {
			continue
		}
		// Mirrors the store: a pending or applying proposal holds the name
		// whatever its op; an owner revert, or an owner dismissal while open,
		// holds it for its op. An applied change and a retirement hold nothing.
		if p.Status() == enum.SkillProposalPending || p.Status() == enum.SkillProposalApplying {
			return true, nil
		}
		if p.Op() != op {
			continue
		}
		if p.Status() == enum.SkillProposalReverted && !p.RevertedAt().Before(since) {
			return true, nil
		}
		superseded := strings.HasPrefix(p.DismissReason(), aggregate.SupersededReasonPrefix)
		if p.Status() == enum.SkillProposalDismissed && p.DecidedOpen() && !superseded && !p.DecidedAt().Before(since) {
			return true, nil
		}
	}
	return false, nil
}

type decideOwnership struct{ w *decideWorld }

func (d decideOwnership) Get(ctx context.Context, root enum.SkillRoot, name string) (*aggregate.SkillOwnership, error) {
	if row, ok := d.w.rows[string(root)+"/"+name]; ok {
		// a copy, as the proposals double does: the database knows nothing of
		// in-memory mutation, and a double that aliases cannot detect it
		copied, err := aggregate.NewSkillOwnership(row.Root(), row.Name(), row.Level(), row.Digest())
		if d.w.afterOwnershipGet != nil {
			d.w.afterOwnershipGet()
		}
		return copied, err
	}
	return nil, apperror.NewNotFoundError("row", nil)
}
func (d decideOwnership) List(ctx context.Context) ([]*aggregate.SkillOwnership, error) {
	out := []*aggregate.SkillOwnership{}
	for _, row := range d.w.rows {
		c, err := aggregate.NewSkillOwnership(row.Root(), row.Name(), row.Level(), row.Digest())
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
func (d decideOwnership) Save(ctx context.Context, o *aggregate.SkillOwnership, expectDigest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The same compare-and-swap the SQL store keeps: a double that ignores
	// its arguments passes a caller that sends the wrong expectDigest, which
	// is exactly the bug a move must not be able to hide.
	key := string(o.Root()) + "/" + o.Name()
	if expectDigest == "" {
		if _, ok := d.w.rows[key]; ok {
			return apperror.New(409, "an ownership row for this skill already exists", nil)
		}
	} else if row, ok := d.w.rows[key]; !ok {
		return apperror.NewNotFoundError("row", nil)
	} else if row.Digest() != expectDigest {
		return apperror.New(409, "the ownership row moved since it was read", nil)
	}
	copied, err := aggregate.NewSkillOwnership(o.Root(), o.Name(), o.Level(), o.Digest())
	if err != nil {
		return err
	}
	d.w.rows[key] = copied
	return nil
}

type decideDecisions struct{ w *decideWorld }

// BeginApply mirrors the store's write-ahead: the stored row becomes an
// applying copy carrying the pre-image the working proposal holds — the
// in-memory mutations on the caller's copy never reach the store.
func (d decideDecisions) BeginApply(ctx context.Context, p *aggregate.SkillProposal) error {
	d.w.writeOrder("begin-apply")
	if err := ctx.Err(); err != nil {
		return err
	}
	cur := d.w.proposals[p.ID()]
	if cur == nil {
		return apperror.NewNotFoundError("proposal", nil)
	}
	if cur.Status() != enum.SkillProposalPending {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}
	stored, err := decideProposals{d.w}.Get(ctx, p.ID())
	if err != nil {
		return err
	}
	// The write-ahead record carries the pre-images the working proposal
	// just read: the survivor's or patch target's whole manifest, and every
	// merge source's or delete target's file and manifest.
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
		if err := stored.SetPreviousFile(p.PreviousFile()); err != nil {
			return err
		}
		if err := stored.SetPreviousFiles(p.PreviousFiles()); err != nil {
			return err
		}
	}
	for _, s := range p.Sources() {
		if s.File == "" {
			continue
		}
		if err := stored.RecordSourcePreimage(s.Name, s.File, s.Files); err != nil {
			return err
		}
	}
	if err := stored.BeginApply(); err != nil {
		return err
	}
	d.w.proposals[p.ID()] = stored
	return nil
}

// ReleaseApply mirrors the store's release: the applying row returns to
// pending with its pre-image cleared.
func (d decideDecisions) ReleaseApply(ctx context.Context, p *aggregate.SkillProposal) error {
	d.w.writeOrder("release-apply")
	if err := ctx.Err(); err != nil {
		return err
	}
	cur := d.w.proposals[p.ID()]
	if cur == nil {
		return apperror.NewNotFoundError("proposal", nil)
	}
	if cur.Status() != enum.SkillProposalApplying {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}
	stored, err := decideProposals{d.w}.Get(ctx, p.ID())
	if err != nil {
		return err
	}
	if err := stored.ReleaseApply(); err != nil {
		return err
	}
	d.w.proposals[p.ID()] = stored
	return nil
}

func (d decideDecisions) Commit(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error {
	d.w.writeOrder("commit")
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.w.commitFail {
		d.w.commitFail = false
		return fmt.Errorf("a simulated commit failure")
	}
	// The same precondition the SQL store keeps: an accept commits only a row
	// still marked applying, a dismissal only a pending one. A fixture that
	// stored the working pointer itself has no separate stored state — its
	// status is whatever the caller mutated it to — so the check applies only
	// when the store holds a different object, as a real row always does.
	cur := d.w.proposals[p.ID()]
	if cur == nil {
		return apperror.NewNotFoundError("proposal", nil)
	}
	want := enum.SkillProposalPending
	if p.Status() == enum.SkillProposalAccepted {
		want = enum.SkillProposalApplying
	}
	if cur != p && cur.Status() != want {
		return apperror.New(409, "the proposal's recorded state does not allow this decision", nil)
	}
	if row != nil {
		name := p.Name()
		if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
			name = p.TargetName()
		}
		key := string(row.Root()) + "/" + row.Name()
		cur, exists := d.w.rows[key]
		if p.Op() == enum.SkillProposalCreate {
			if exists {
				return apperror.New(409, "the skill's name was taken while the decision was written", nil)
			}
		} else if !exists || cur.Digest() != p.TargetDigest() || cur.Level() != p.TargetLevel() {
			return apperror.New(409, "the ownership row moved while the decision was written", nil)
		}
		if row.Name() != name {
			return apperror.New(400, "the ownership row is not for the skill this proposal names", nil)
		}
	}
	d.w.proposals[p.ID()] = p
	// Only an accept touches ownership, the gate the SQL store's commitRow
	// keeps: a dismissed change wrote no file, so the skill it named keeps
	// its row.
	if p.Status() != enum.SkillProposalAccepted {
		return nil
	}
	if row != nil {
		copied, err := aggregate.NewSkillOwnership(row.Root(), row.Name(), row.Level(), row.Digest())
		if err != nil {
			return err
		}
		d.w.rows[string(row.Root())+"/"+row.Name()] = copied
	}
	// The removals the decision carries commit with it: a merge drops each
	// source's row at the digest it was read, a delete drops its target's —
	// a row that moved since is the same conflict the SQL store answers.
	remove := func(name, digest string) error {
		key := "nusashell/" + name
		cur, ok := d.w.rows[key]
		if !ok || cur.Digest() != digest || cur.Level() != enum.SkillLevelAgent {
			return apperror.New(409, "the skill's ownership row moved while the decision was written", nil)
		}
		delete(d.w.rows, key)
		return nil
	}
	switch p.Op() {
	case enum.SkillProposalMerge:
		for _, s := range p.Sources() {
			if err := remove(s.Name, s.Digest); err != nil {
				return err
			}
		}
	case enum.SkillProposalDelete:
		if err := remove(p.TargetName(), p.TargetDigest()); err != nil {
			return err
		}
	}
	return nil
}

func (d decideDecisions) CommitRevert(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error {
	d.w.writeOrder("commit-revert")
	if d.w.commitFail {
		d.w.commitFail = false
		return fmt.Errorf("a simulated commit failure")
	}
	if cur := d.w.proposals[p.ID()]; cur == nil || cur.Status() != enum.SkillProposalAccepted {
		return apperror.New(409, "this change is no longer applied", nil)
	}
	name := p.Name()
	if p.Op() != enum.SkillProposalCreate {
		name = p.TargetName()
	}
	key := "nusashell/" + name
	// A delete removed the row its revert puts back; every other rewrite
	// updates the row the change left, guarded by the digest it applied.
	if p.Op() == enum.SkillProposalDelete {
		if _, ok := d.w.rows[key]; ok {
			return apperror.New(409, "the skill's name was taken while the revert was written", nil)
		}
	} else if cur, ok := d.w.rows[key]; !ok || cur.Digest() != p.AcceptedDigest() {
		return apperror.New(409, "the skill's ownership row moved since this change was applied", nil)
	}
	d.w.proposals[p.ID()] = p
	if row == nil {
		delete(d.w.rows, key)
		return nil
	}
	copied, err := aggregate.NewSkillOwnership(row.Root(), row.Name(), row.Level(), row.Digest())
	if err != nil {
		return err
	}
	d.w.rows[key] = copied
	// A merge's revert restores every removed source's row at the digest
	// its pre-image reads back to.
	if p.Op() == enum.SkillProposalMerge {
		for _, s := range p.Sources() {
			skey := "nusashell/" + s.Name
			if _, ok := d.w.rows[skey]; ok {
				return apperror.New(409, "a merged-away skill's name was taken while the revert was written", nil)
			}
			srow, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, s.Name, enum.SkillLevelAgent, s.Digest)
			if err != nil {
				return err
			}
			d.w.rows[skey] = srow
		}
	}
	return nil
}

type decideWriter struct{ w *decideWorld }

func (w *decideWorld) supportMap() map[string]map[string]string {
	if w.support == nil {
		w.support = map[string]map[string]string{}
	}
	return w.support
}

// decideManifestDigest is the double's manifest identity, the same function
// the real digest uses: SKILL.md bytes plus the support files, so a
// supporting-file-only change moves it exactly as production's does.
func decideManifestDigest(content string, files map[string]string) string {
	list := make([]valueobject.SkillFile, 0, len(files))
	for p, c := range files {
		list = append(list, valueobject.SkillFile{Path: p, Content: c})
	}
	return valueobject.SkillManifestDigest(content, list)
}

// evidencedFiles attaches the class-appropriate citation shape to every
// file that lacks one — the shape the write boundary checks. Fixtures that
// bypass admission (a seeded row, a stored proposal) still answer to it.
func evidencedFiles(files []valueobject.SkillFile) []valueobject.SkillFile {
	out := slices.Clone(files)
	for i := range out {
		if out[i].Evidence == nil {
			out[i].Evidence = fileEvidenceFor(out[i].Path)
		}
	}
	return out
}

// fileEvidenceFor is the citation shape one manifest path's class allows:
// scripts cite a call, references and templates the owner's words.
func fileEvidenceFor(path string) *valueobject.SkillFileEvidence {
	if strings.HasPrefix(path, "scripts/") {
		return &valueobject.SkillFileEvidence{Kind: "call", Call: "call_1", Tool: "run_command"}
	}
	return &valueobject.SkillFileEvidence{Kind: "quote", Quote: "write release notes like the last one"}
}

func (d decideWriter) Write(ctx context.Context, root enum.SkillRoot, doc repository.SkillDocument, expectDigest string) (repository.SkillWritten, error) {
	return d.WriteManifest(ctx, root, doc, nil, expectDigest)
}

// writeManifestCore is the double's manifest compare-and-swap. Like the real
// writer it leaves the manifest the write produces — the named files plus
// the support files already held that neither the manifest nor the recorded
// remove list touches — and reports the digest of that post-write state. A
// removal lands only while the support file still holds the bytes the map
// records, the same content check the real sweep makes.
func (d decideWriter) writeManifestCore(root enum.SkillRoot, name, content string, files map[string]string, remove map[string]string, expectDigest string) (repository.SkillWritten, error) {
	key := string(root) + "/" + name
	result := map[string]string{}
	maps.Copy(result, d.w.support[key])
	maps.Copy(result, files)
	for rel, want := range remove {
		if _, keep := files[rel]; !keep && d.w.support[key][rel] == want {
			delete(result, rel)
		}
	}
	digest := decideManifestDigest(content, result)
	written := repository.SkillWritten{Path: key + "/SKILL.md", Digest: digest}
	cur, exists := d.w.files[key]
	currentDigest := ""
	if exists {
		currentDigest = decideManifestDigest(cur, d.w.support[key])
	}
	if exists && currentDigest == digest {
		if d.w.afterWrite != nil {
			d.w.afterWrite()
		}
		return written, nil
	}
	if expectDigest == "" {
		if exists {
			return written, apperror.New(409, "exists", nil)
		}
	} else if !exists || currentDigest != expectDigest {
		return written, apperror.New(409, "changed", nil)
	}
	d.w.writeOrder("write")
	d.w.files[key] = content
	d.w.supportMap()[key] = result
	if d.w.afterWrite != nil {
		d.w.afterWrite()
	}
	return written, nil
}

func (d decideWriter) WriteManifest(ctx context.Context, root enum.SkillRoot, doc repository.SkillDocument, remove map[string]string, expectDigest string) (repository.SkillWritten, error) {
	rendered := decideRender(doc)
	files := make(map[string]string, len(doc.Files))
	for _, f := range doc.Files {
		files[f.Path] = f.Content
	}
	return d.writeManifestCore(root, doc.Name, rendered, files, remove, expectDigest)
}

func (d decideWriter) WriteManifestFile(ctx context.Context, root enum.SkillRoot, file string, files map[string]string, remove map[string]string, expectDigest string) (repository.SkillWritten, error) {
	doc, _, err := d.ValidateFile(file)
	if err != nil {
		return repository.SkillWritten{}, err
	}
	return d.writeManifestCore(root, doc.Name, file, files, remove, expectDigest)
}

// RemoveManifestFiles mirrors the real content-checked removal: a recorded
// path goes only while its support bytes still match, and an emptied support
// map leaves nothing behind.
func (d decideWriter) RemoveManifestFiles(ctx context.Context, root enum.SkillRoot, name string, remove map[string]string) error {
	key := string(root) + "/" + name
	support := d.w.supportMap()[key]
	for rel, want := range remove {
		if support[rel] == want {
			delete(support, rel)
		}
	}
	if len(support) == 0 {
		delete(d.w.support, key)
	}
	return nil
}

func (d decideWriter) ReadFiles(ctx context.Context, root enum.SkillRoot, name string) (map[string]string, error) {
	out := map[string]string{}
	maps.Copy(out, d.w.support[string(root)+"/"+name])
	return out, nil
}

func (d decideWriter) DigestManifest(doc repository.SkillDocument) (string, error) {
	return decideManifestDigest(decideRender(doc), manifestFilesToMap(doc.Files)), nil
}

// manifestFilesToMap converts the document's file slice to the path map the
// double's digests consume.
func manifestFilesToMap(files []valueobject.SkillFile) map[string]string {
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out
}
func (d decideWriter) Render(doc repository.SkillDocument) (string, string, error) {
	if d.w.renderErr != nil {
		return "", "", d.w.renderErr
	}
	if d.w.renderBlank {
		return " \n", "", nil
	}
	rendered := decideRender(doc)
	return rendered, skillDigestString(rendered), nil
}

func (d decideWriter) Digest(doc repository.SkillDocument) (string, error) {
	_, digest, err := d.Render(doc)
	return digest, err
}

func (d decideWriter) ValidateFile(file string) (repository.SkillDocument, string, error) {
	parts := strings.SplitN(file, "\n", 3)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return repository.SkillDocument{}, "", apperror.New(400, "the skill file cannot be parsed", nil)
	}
	return repository.SkillDocument{Name: parts[0], Description: parts[1], Body: parts[2]}, skillDigestString(file), nil
}
func (d decideWriter) DigestFile(file string) string { return skillDigestString(file) }
func (d decideWriter) WriteFile(ctx context.Context, root enum.SkillRoot, file string, expectDigest string) (repository.SkillWritten, error) {
	doc, _, err := d.ValidateFile(file)
	if err != nil {
		return repository.SkillWritten{}, err
	}
	key := string(root) + "/" + doc.Name
	// Like the real writer: the manifest is the new SKILL.md plus the
	// supporting files the directory already holds.
	files := map[string]string{}
	maps.Copy(files, d.w.support[key])
	return d.writeManifestCore(root, doc.Name, file, files, nil, expectDigest)
}

// Archive moves the file out only while its manifest still holds the digest
// the caller read, as the real writer does, and it records the move in the
// call order.
func (d decideWriter) Archive(ctx context.Context, root enum.SkillRoot, name, expectDigest string) error {
	key := string(root) + "/" + name
	cur, ok := d.w.files[key]
	if !ok {
		return apperror.NewNotFoundError("the skill "+name, nil)
	}
	if decideManifestDigest(cur, d.w.support[key]) != expectDigest {
		return apperror.New(409, "the skill "+name+" changed since it was read", nil)
	}
	d.w.writeOrder("archive")
	delete(d.w.files, key)
	delete(d.w.support, key)
	if d.w.afterArchive != nil {
		d.w.afterArchive()
	}
	return nil
}

type decideFileDelete struct {
	w       *decideWorld
	key     string
	name    string
	content string
	support map[string]string
}

func (d decideFileDelete) Name() string { return d.name }
func (d decideFileDelete) LiveExists(context.Context) (bool, error) {
	_, ok := d.w.files[d.key]
	return ok, nil
}
func (d decideFileDelete) Finish(context.Context) error {
	return nil
}
func (d decideFileDelete) Restore(context.Context) error {
	d.w.files[d.key] = d.content
	d.w.supportMap()[d.key] = d.support
	return nil
}

// PrepareDelete hides the file only while its manifest still holds the
// digest the caller read, as the real writer does.
func (d decideWriter) PrepareDelete(ctx context.Context, root enum.SkillRoot, name, expectDigest string) (repository.SkillFileDelete, error) {
	key := string(root) + "/" + name
	cur, ok := d.w.files[key]
	if !ok {
		return nil, apperror.NewNotFoundError("the skill "+name, nil)
	}
	if decideManifestDigest(cur, d.w.support[key]) != expectDigest {
		return nil, apperror.New(409, "the skill "+name+" changed since it was read", nil)
	}
	d.w.writeOrder("delete")
	var support map[string]string
	if s, ok := d.w.support[key]; ok {
		support = map[string]string{}
		maps.Copy(support, s)
	}
	delete(d.w.files, key)
	delete(d.w.support, key)
	return decideFileDelete{w: d.w, key: key, name: name, content: cur, support: support}, nil
}

func (d decideWriter) PendingDeletes(context.Context, enum.SkillRoot) ([]repository.SkillFileDelete, error) {
	return nil, nil
}

type decideCatalog struct{ w *decideWorld }

// List is the catalog the fake writer's files belong to. A nusashell file is a
// live skill with the digest it holds, as on disk. It replaces an authored
// nusashell entry of its name and a builtin one, and a global or workspace
// skill of its name hides it, as the roots override one another.
func (d decideCatalog) List(ctx context.Context, workspace string) (repository.SkillCatalog, error) {
	var names []string
	onFile := map[string]bool{}
	for key := range d.w.files {
		if name, ok := strings.CutPrefix(key, "nusashell/"); ok {
			names = append(names, name)
			onFile[name] = true
		}
	}
	sort.Strings(names)
	higher := map[string]bool{}
	for _, s := range d.w.catalog {
		if s.Source == "global" || s.Source == "workspace" {
			higher[s.Name] = true
		}
	}
	var skills []repository.Skill
	for _, s := range d.w.catalog {
		if onFile[s.Name] && (s.Source == "nusashell" || s.Source == "builtin") {
			continue
		}
		skills = append(skills, s)
	}
	for _, name := range names {
		if higher[name] {
			continue
		}
		content := d.w.files["nusashell/"+name]
		skills = append(skills, repository.Skill{
			Name: name, Description: decideDescription(content), Source: "nusashell",
			Path: "nusashell/" + name + "/SKILL.md", Digest: decideManifestDigest(content, d.w.support["nusashell/"+name]),
		})
	}
	return repository.SkillCatalog{Skills: skills}, nil
}

// decideDescription reads the description back out of a fake rendered skill,
// which is its second line.
func decideDescription(content string) string {
	lines := strings.SplitN(content, "\n", 3)
	if len(lines) < 2 {
		return ""
	}
	return lines[1]
}
func (d decideCatalog) ListAcross(ctx context.Context, focus string, others []string) (repository.SkillCatalog, map[string]string, error) {
	cat, err := d.List(ctx, focus)
	if err != nil {
		return cat, nil, err
	}
	// Taken holds every holder, as the real read does: a holder outside
	// nusashell is preferred, and an authored entry the effective list no
	// longer shows (a builtin under a learned file) still counts.
	taken := map[string]string{}
	hold := func(name, root string) {
		if cur, ok := taken[name]; !ok || (cur == "nusashell" && root != "nusashell") {
			taken[name] = root
		}
	}
	for _, s := range cat.Skills {
		hold(s.Name, s.Source)
	}
	for _, s := range d.w.catalog {
		hold(s.Name, s.Source)
	}
	for name, root := range d.w.elsewhere {
		hold(name, root)
	}
	return cat, taken, nil
}
func (d decideCatalog) Read(ctx context.Context, workspace, name string) (repository.Skill, string, error) {
	catalog, err := d.List(ctx, workspace)
	if err != nil {
		return repository.Skill{}, "", err
	}
	for _, skill := range catalog.Skills {
		if skill.Name == name {
			if file, ok := d.w.files["nusashell/"+name]; ok && skill.Source == "nusashell" {
				return skill, file, nil
			}
			return skill, "digest:" + skill.Digest, nil
		}
	}
	return repository.Skill{}, "", apperror.NewNotFoundError("skill", nil)
}

// skillDigestString is the fake digest of a file. A catalog entry that has no
// fake file reads as the text "digest:<its digest>", and that text digests to
// the entry's digest, so a patch can be read against it.
func skillDigestString(s string) string {
	if d, ok := strings.CutPrefix(s, "digest:"); ok {
		return d
	}
	return fmt.Sprintf("%x", len(s)) + "-" + s[:min(8, len(s))]
}

func decideSetup() (*decideWorld, ApplyDeps) {
	w := &decideWorld{
		proposals: map[string]*aggregate.SkillProposal{},
		rows:      map[string]*aggregate.SkillOwnership{},
		files:     map[string]string{},
		support:   map[string]map[string]string{},
	}
	deps := ApplyDeps{
		Proposals: decideProposals{w},
		Decisions: decideDecisions{w},
		Ownership: decideOwnership{w},
		Catalog:   decideCatalog{w},
		Writer:    decideWriter{w},
		Budget:    1 << 20,
	}
	return w, deps
}

func decideProposal(t *testing.T, op enum.SkillProposalOp) *aggregate.SkillProposal {
	t.Helper()
	in := aggregate.SkillProposalInput{
		Op: op, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "",
		TargetDigest: "",
		TargetLevel:  "",
	}
	p, err := aggregate.NewSkillProposal("sprop_test", in, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal: %v", err)
	}
	return p
}

// applyStored applies the stored proposal as the pass does: read from the
// store, then applied, so a failed commit leaves the stored row as it was.
func applyStored(ctx context.Context, deps ApplyDeps, id string) error {
	p, err := deps.Proposals.Get(ctx, id)
	if err != nil {
		return err
	}
	return Apply(ctx, deps, p, "", validateTurnAt.AddDate(0, 0, 1))
}

func TestApplyAcceptCommitSurvivesClientCancellation(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	ctx, cancel := context.WithCancel(context.Background())
	w.afterWrite = cancel
	if err := applyStored(ctx, deps, p.ID()); err != nil {
		t.Fatalf("accept with a client that disconnected after the write: %v", err)
	}
	if got := w.proposals[p.ID()].Status(); got != enum.SkillProposalAccepted {
		t.Fatalf("proposal status = %s after the client disconnected; the decision must still commit", got)
	}
}

func TestApplyAcceptOwnershipRaceAfterWriteIsAPartialWrite(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	// The owner takes the skill back after the accept's checks and file write,
	// while the decision commit is still open.
	w.afterWrite = func() {
		row := w.rows["nusashell/release-notes"]
		w.rows["nusashell/release-notes"], _ = aggregate.NewSkillOwnership(row.Root(), row.Name(), enum.SkillLevelUser, row.Digest())
	}
	err := applyStored(context.Background(), deps, w.proposals["sprop_test"].ID())
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("accept racing a level move after the write = %v, want a partial-write 500", err)
	}
	if !strings.Contains(err.Error(), "wrote the skill file") || !strings.Contains(err.Error(), "level") {
		t.Errorf("partial-write error does not state the recovery path: %q", err.Error())
	}
}

func TestApplyAcceptsACreate(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("accept: %v", err)
	}
	stored := w.proposals[p.ID()]
	if stored.Status() != enum.SkillProposalAccepted {
		t.Errorf("the proposal is not accepted: %s", stored.Status())
	}
	if len(w.files) != 1 {
		t.Errorf("no file written: %+v", w.files)
	}
	row := w.rows["nusashell/release-notes"]
	if row == nil || row.Level() != enum.SkillLevelAgent {
		t.Errorf("the ownership row is missing or wrong: %+v", row)
	}
	if len(w.calls) != 3 || w.calls[0] != "begin-apply" || w.calls[1] != "write" || w.calls[2] != "commit" {
		t.Errorf("the write-ahead mark, the write, and the commit must come in order: %v", w.calls)
	}
	if stored.AcceptedLevel() != enum.SkillLevelAgent {
		t.Errorf("the default level is not agent: %s", stored.AcceptedLevel())
	}
	if stored.AcceptedPath() == "" {
		t.Error("the accepted proposal records no path")
	}
}

func TestApplyRefusesADecidedProposal(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("first accept: %v", err)
	}
	if err := applyStored(context.Background(), deps, p.ID()); apperror.As(err).StatusCode() != 409 {
		t.Errorf("a second decide of the same proposal: %v; want a 409", err)
	}
}

func TestApplyRefusesAForeignFile(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	// A file the loop never wrote appeared after validation: create-only refuses.
	w.files["nusashell/release-notes"] = "someone else's hand-written skill"
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 {
		t.Errorf("a create over a foreign file: %v; want a 409", err)
	}
	if stored := w.proposals[p.ID()]; stored.Status() != enum.SkillProposalPending {
		t.Errorf("the proposal must stay pending: %s", stored.Status())
	}
	if len(w.rows) != 0 {
		t.Error("a row was recorded for a refused write")
	}
}

func TestApplyOverBudget(t *testing.T) {
	w, deps := decideSetup()
	deps.Budget = 1
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "budget") {
		t.Errorf("over budget: %v; want a 409 naming the budget", err)
	}
	if len(w.files) != 0 {
		t.Error("an over-budget accept wrote a file")
	}
}

// The refusal names how far over the budget the learned skills would be, with
// the thousands separator the owner reads in a sentence.
func TestApplyOverBudgetNamesTheOverage(t *testing.T) {
	w, deps := decideSetup()
	const otherDesc = 1500
	w.catalog = append(w.catalog, repository.Skill{Name: "other", Description: strings.Repeat("d", otherDesc), Source: "nusashell"})
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	total := len(p.Name()) + len(p.Description()) + len("other") + otherDesc
	deps.Budget = total - 1234
	err := applyStored(context.Background(), deps, p.ID())
	const want = "the learned skills would be over their byte budget by 1,234 bytes"
	if apperror.As(err).StatusCode() != 409 || err.Error() != want {
		t.Errorf("over budget: %v; want a 409 saying %q", err, want)
	}
	if len(w.files) != 0 {
		t.Error("an over-budget accept wrote a file")
	}
}

// The owner's own skills are not budgeted: a builtin row of any size leaves the
// learned budget alone.
func TestApplyDoesNotBudgetTheOwnersSkills(t *testing.T) {
	w, deps := decideSetup()
	w.catalog = append(w.catalog, repository.Skill{Name: "other", Description: strings.Repeat("d", 1500), Source: "builtin"})
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	deps.Budget = len(p.Name()) + len(p.Description())
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("a builtin skill counted against the learned-skill budget: %v", err)
	}
}

// A patch rewrites its target in place, so the target's old bytes leave the
// learned budget with it: a patch exactly at budget is admitted, and one byte
// over is refused. The other learned skill still counts in full.
func TestApplyPatchBudgetLeavesTheTargetOut(t *testing.T) {
	const otherName, otherDesc = "other-skill", "Use when doing other things"
	patchBytes := len("release-notes") + len("Use when writing release notes")
	total := patchBytes + len(otherName) + len(otherDesc)
	for _, c := range []struct {
		budget   int
		admitted bool
	}{{total, true}, {total - 1, false}} {
		w, deps := decideSetup()
		decidePatchWorld(t, w)
		decideLearnedSkill(w, otherName, otherDesc, "## Steps\n1. sort the queue", map[string]string{})
		deps.Budget = c.budget
		err := applyStored(context.Background(), deps, w.proposals["sprop_test"].ID())
		switch {
		case c.admitted && err != nil:
			t.Errorf("a patch at budget %d was refused: %v", c.budget, err)
		case !c.admitted && (apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "over their byte budget")):
			t.Errorf("a patch one byte over budget: %v; want a 409 naming the budget", err)
		}
	}
}

func TestApplyRefusesAnUnsetBudget(t *testing.T) {
	w, deps := decideSetup()
	deps.Budget = 0
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "no learned-skill budget") {
		t.Fatalf("unset budget: %v; want a 409 that says none is set", err)
	}
}

func TestApplyPatchChangedTarget(t *testing.T) {
	w, deps := decideSetup()
	ws, patchedRow := decidePatchWorld(t, w)
	_ = ws
	// the row moved since the proposal was read: the owner edited the file and
	// the observation flipped it
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelUser, patchedRow)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows["nusashell/release-notes"] = row
	p := w.proposals["sprop_test"]
	err = applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 {
		t.Errorf("a patch whose target changed: %v; want a 409", err)
	}
	if len(w.calls) != 0 {
		t.Errorf("a changed target must never reach the write: %v", w.calls)
	}
}

func decidePatchWorld(t *testing.T, w *decideWorld) (string, string) {
	t.Helper()
	digest := decidePatchWorldSupport(t, w, map[string]string{})
	return digest, digest
}

// decidePatchWorldSupport is decidePatchWorld with a supporting-file
// pre-image already on disk: the target's manifest digest covers SKILL.md
// and the files alike, exactly as a real read computes it.
func decidePatchWorldSupport(t *testing.T, w *decideWorld, support map[string]string) string {
	t.Helper()
	original := decideDoc()
	rendered := decideRender(original)
	digest := decideManifestDigest(rendered, support)
	w.files["nusashell/release-notes"] = rendered
	w.support["nusashell/release-notes"] = support
	w.catalog = []repository.Skill{{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell"}}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, digest)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows["nusashell/release-notes"] = row
	in := aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: digest, TargetLevel: enum.SkillLevelAgent,
	}
	p, err := aggregate.NewSkillProposal("sprop_test", in, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[p.ID()] = p
	return digest
}

func TestApplyAcceptsAPatch(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	if err := applyStored(context.Background(), deps, w.proposals["sprop_test"].ID()); err != nil {
		t.Fatalf("accept patch: %v", err)
	}
	row := w.rows["nusashell/release-notes"]
	if row == nil || row.Level() != enum.SkillLevelAgent {
		t.Errorf("a patch must keep the agent level: %+v", row)
	}
	p := w.proposals["sprop_test"]
	if p.Status() != enum.SkillProposalAccepted {
		t.Errorf("not accepted: %s", p.Status())
	}
	if row := w.rows["nusashell/release-notes"]; row.Digest() == "" {
		t.Error("the row records no written digest")
	}
}

func TestApplyCommitFailureAndRecoveryFinishes(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	// The first commit fails after the file is written: the file stays, the
	// row keeps its write-ahead mark, and the error says recovery settles it.
	decisions := deps.Decisions.(decideDecisions)
	decisions.w.commitFail = true
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 500 {
		t.Errorf("a failed commit: %v; want a 500", err)
	}
	if len(w.files) != 1 {
		t.Error("the file must stay when the commit fails")
	}
	if len(w.rows) != 0 {
		t.Error("a failed commit left a row behind")
	}
	// The store holds the applying proposal with its pre-image recorded; a
	// second apply refuses it — the row is mid-write, not open.
	stored := w.proposals[p.ID()]
	if stored.Status() != enum.SkillProposalApplying {
		t.Fatalf("the stored proposal must be applying, got %s", stored.Status())
	}
	if err := applyStored(context.Background(), deps, p.ID()); apperror.As(err).StatusCode() != 409 {
		t.Errorf("a second apply of an applying row: %v; want a 409", err)
	}
	// Startup recovery finds the committed bytes on disk, finishes the
	// decision, and writes the ownership row.
	diagnostics, err := RecoverManifests(context.Background(), recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.rows["nusashell/release-notes"] == nil {
		t.Error("the recovery did not finish the row")
	}
	if got := w.proposals[p.ID()].Status(); got != enum.SkillProposalAccepted {
		t.Errorf("the recovery did not decide the proposal: %s", got)
	}
}

func TestApplyPatchWithMovedTargetIsChanged(t *testing.T) {
	// the target the patch was read against is not in the live nusashell
	// catalog any more — deleted, or shadowed by an outer root
	for _, tc := range []struct {
		name       string
		catalog    []repository.Skill
		removeFile bool
	}{
		{"deleted", nil, true},
		{"shadowed by workspace", []repository.Skill{{Name: "release-notes", Description: "x", Source: "workspace"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, deps := decideSetup()
			decidePatchWorld(t, w)
			w.catalog = tc.catalog
			if tc.removeFile {
				delete(w.files, "nusashell/release-notes")
			}
			err := applyStored(context.Background(), deps, w.proposals["sprop_test"].ID())
			if apperror.As(err).StatusCode() != 409 {
				t.Errorf("target moved: %v; want 409", err)
			}
			if len(w.files) != 1 {
				// the fixture file is still the only one — nothing written
				for f := range w.files {
					if f != "nusashell/release-notes" {
						t.Errorf("a write happened for a moved target: %s", f)
					}
				}
			}
			if w.proposals["sprop_test"].Status() != enum.SkillProposalPending {
				t.Error("the proposal must stay pending for a re-read")
			}
		})
	}
}

func TestApplyCreateWithAnExistingRowIsChanged(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/release-notes"] = row
	err = applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 {
		t.Errorf("a create over an existing row: %v; want 409", err)
	}
	if len(w.files) != 0 {
		t.Error("a write happened though the row already exists")
	}
}

// accept checks the name in every root: a create whose name a builtin skill took
// after the draft was admitted is refused with that root named, and nothing is
// written or committed.
func TestApplyCreateWhoseNameIsLiveInAnotherRootIsRefused(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	w.catalog = []repository.Skill{{
		Name: "release-notes", Description: "Use when writing release notes", Source: "builtin",
		Path: "/b/release-notes/SKILL.md", Digest: "bd1",
	}}
	err := applyStored(context.Background(), deps, p.ID())
	if err == nil || apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "builtin") {
		t.Errorf("a create over a builtin's name: %v; want 409 naming the builtin root", err)
	}
	if len(w.files) != 0 || len(w.calls) != 0 {
		t.Errorf("a refused name was written or committed: files %v, calls %v", w.files, w.calls)
	}
	if got := w.proposals[p.ID()]; got.Status() != enum.SkillProposalPending {
		t.Errorf("the refused proposal is %s, want pending", got.Status())
	}
}

// A name that is live only in another workspace folder is not in this
// workspace's catalog, and accept still refuses the create with that root.
func TestApplyCreateWhoseNameIsLiveOnlyInAnotherWorkspaceIsRefused(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	w.elsewhere = map[string]string{"release-notes": "workspace"}
	err := applyStored(context.Background(), deps, p.ID())
	if err == nil || apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("a create over another workspace's name: %v; want 409 naming the workspace root", err)
	}
	if len(w.files) != 0 || len(w.calls) != 0 {
		t.Errorf("a refused name was written or committed: files %v, calls %v", w.files, w.calls)
	}
	if got := w.proposals[p.ID()]; got.Status() != enum.SkillProposalPending {
		t.Errorf("the refused proposal is %s, want pending", got.Status())
	}
}

// decideLeftover makes the state a failed accept left before the write-ahead
// protocol — the only pending leftover the new one can still produce: the
// file the change would write sits on disk with no row and no decision
// recorded. New failures leave an applying row instead, which recovery
// settles; this fixture stands in for rows written by older builds.
func decideLeftover(t *testing.T) (*decideWorld, ApplyDeps, *aggregate.SkillProposal) {
	t.Helper()
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	w.files["nusashell/"+p.Name()] = decideRender(proposalDocument(p))
	return w, deps, p
}

// Accept applies the same rule: an edited file of the name is a collision, so
// the accept is refused with the nusashell root named and nothing is written.
func TestApplyAcceptRefusesAnEditedLeftover(t *testing.T) {
	w, deps, p := decideLeftover(t)
	w.files["nusashell/release-notes"] = "the owner's own edit of the same name"
	calls := len(w.calls)
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "nusashell") {
		t.Errorf("an accept over an edited file: %v; want a 409 naming the nusashell root", err)
	}
	if len(w.calls) != calls {
		t.Errorf("the refused accept reached the writer: %v", w.calls)
	}
}

// The leftover's bytes are the incoming skill's, counted once: a budget that
// fits exactly one copy must let the retry finish.
func TestApplyCountsTheLoopsOwnLeftoverOnce(t *testing.T) {
	_, deps, p := decideLeftover(t)
	deps.Budget = len(p.Name()) + len(p.Description())
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("the retry counted the leftover twice: %v", err)
	}
}

// A patch whose commit failed has its new bytes on disk under the old row.
// The row keeps its applying mark — the pre-image is durable — so a second
// apply refuses it and startup recovery commits the decision the write
// already landed.
func TestApplyPatchCommitFailureLeavesAnApplyingProposal(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	p := w.proposals["sprop_test"]
	w.commitFail = true
	const failed = "the loop wrote the skill file, but recording the change failed; the next start finishes or rolls it back, and the skill reads as changed by hand until its level is set on the Skills page"
	if err := applyStored(context.Background(), deps, p.ID()); err == nil || err.Error() != failed || apperror.As(err).StatusCode() != 500 {
		t.Fatalf("the first patch accept: %v; want a 500 saying %q", err, failed)
	}
	calls := len(w.calls)
	const refused = "this change was already applied or retired"
	err := applyStored(context.Background(), deps, p.ID())
	if apperror.As(err).StatusCode() != 409 || err.Error() != refused {
		t.Errorf("the second accept: %v; want a 409 saying %q", err, refused)
	}
	if len(w.calls) != calls {
		t.Errorf("the refused accept reached the writer: %v", w.calls)
	}
	if got := w.proposals[p.ID()].Status(); got != enum.SkillProposalApplying {
		t.Errorf("the refused accept changed the proposal: %s", got)
	}
	// The write-ahead record is what makes the row settleable: the applying
	// row carries the SKILL.md and manifest pre-image durably, and the mark,
	// the write, and the commit ran in that order — never write-then-mark.
	stored := w.proposals[p.ID()]
	if want := decideRender(decideDoc()); stored.PreviousFile() != want {
		t.Errorf("the applying row's SKILL.md pre-image = %q, want %q", stored.PreviousFile(), want)
	}
	if stored.PreviousFiles() == nil {
		t.Error("the applying row carries no manifest pre-image")
	}
	if len(w.calls) < 3 || w.calls[0] != "begin-apply" || w.calls[1] != "write" || w.calls[2] != "commit" {
		t.Errorf("the write-ahead mark must precede the write and the commit: %v", w.calls)
	}
	// Recovery sees the committed bytes and finishes the decision.
	diagnostics, err := RecoverManifests(context.Background(), recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if got := w.proposals[p.ID()].Status(); got != enum.SkillProposalAccepted {
		t.Errorf("the recovery did not decide the proposal: %s", got)
	}
	if row := w.rows["nusashell/release-notes"]; row == nil {
		t.Error("the recovery did not finish the ownership row")
	}
}

func skillRowCause(t *testing.T, deps ApplyDeps) (bool, string) {
	t.Helper()
	page, err := List(context.Background(), ListDeps{
		Catalog: deps.Catalog, Ownership: deps.Ownership, Proposals: deps.Proposals, Writer: deps.Writer,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range page.Rows {
		if row.Name == "release-notes" {
			return row.Changed, row.ChangedCause
		}
	}
	t.Fatal("the page has no release-notes row")
	return false, ""
}

// A pass that retires a patch's leftover closes it through the same release as a
// dismissal. Only a create's leftover is archived, so the bytes stay.
func TestReleaseOwnFileKeepsAPatchLeftover(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	p := w.proposals["sprop_test"]
	w.commitFail = true
	if apperror.As(applyStored(context.Background(), deps, p.ID())).StatusCode() != 500 {
		t.Fatal("the first patch accept must fail at the commit")
	}
	st, err := learnedNow(context.Background(), deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, "", []*aggregate.SkillProposal{p})
	if err != nil || !st.own[p.ID()] {
		t.Fatalf("the leftover must be the loop's own before release: own %v, %v", st.own[p.ID()], err)
	}
	if _, err := releaseOwnFile(context.Background(), deps.Writer, st, p); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, ok := w.files["nusashell/release-notes"]; !ok {
		t.Error("a patch's leftover was removed from the root")
	}
	for _, call := range w.calls {
		if call == "archive" {
			t.Errorf("a patch leftover was archived: %v", w.calls)
		}
	}
}

// An owner who moved the target to Only you has changed the level, not the
// file: the refusal names that move, not an edit the row failed to follow.
func TestApplyPatchTheOwnerMovedToOnlyYouSaysSo(t *testing.T) {
	w, deps := decideSetup()
	digest, _ := decidePatchWorld(t, w)
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelUser, digest)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows["nusashell/release-notes"] = row
	err = applyStored(context.Background(), deps, w.proposals["sprop_test"].ID())
	const want = "the owner moved it to Only you since it was proposed"
	if apperror.As(err).StatusCode() != 409 || err.Error() != want {
		t.Errorf("accept after the owner's move: %v; want a 409 saying %q", err, want)
	}
	if len(w.calls) != 0 {
		t.Errorf("the refusal must come before the write: %v", w.calls)
	}
}

func TestApplyZeroTimeRefusedBeforeTheWrite(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	err := Apply(context.Background(), deps, p, "", time.Time{})
	if apperror.As(err).StatusCode() != 400 {
		t.Errorf("a zero apply time: %v; want 400", err)
	}
	if len(w.files) != 0 {
		t.Error("a write happened ahead of input validation")
	}
}

// The skill row names the loop's write only for its own failed commit: the file
// holds the bytes the patch wrote, and the row still describes the file the
// patch read. A row that already records those bytes means the change was
// recorded, and a file moved to other bytes is not the loop's write.
func TestPatchChangedCauseNamesTheLoopOnlyForItsOwnFailedCommit(t *testing.T) {
	w, deps := decideSetup()
	target, _ := decidePatchWorld(t, w)
	p := w.proposals["sprop_test"]
	w.commitFail = true
	if apperror.As(applyStored(context.Background(), deps, p.ID())).StatusCode() != 500 {
		t.Fatal("the first patch apply must fail at the commit")
	}
	leftover := w.files["nusashell/release-notes"]
	const loopWrote = "the loop wrote this skill's file, but the change was not recorded"
	if changed, got := skillRowCause(t, deps); !changed || got != loopWrote {
		t.Errorf("the skill row's changedCause = %q (changed %v), want the loop sentence", got, changed)
	}

	recorded, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, decideManifestDigest(leftover, w.support["nusashell/release-notes"]))
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows["nusashell/release-notes"] = recorded
	if on, got := skillRowCause(t, deps); on || got != "" {
		t.Errorf("a row that describes the file: changed %v cause %q, want unchanged and empty", on, got)
	}

	read, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, target)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows["nusashell/release-notes"] = read
	w.files["nusashell/release-notes"] = "a file the loop did not write"
	const rowChanged = "the skill's file changed since its row was written"
	if on, got := skillRowCause(t, deps); !on || got != rowChanged {
		t.Errorf("a file moved to other bytes: skill changedCause %q (changed %v), want %q", got, on, rowChanged)
	}
}

// Retiring a leftover create archives the loop's own file, so the pass never
// leaves an orphan skill behind a change it did not record.
func TestRetireLeftoversArchivesTheLoopsOwnCreate(t *testing.T) {
	w, deps, p := decideLeftover(t)
	cand := CandidateDeps{
		Catalog: deps.Catalog, Proposals: deps.Proposals, Ownership: deps.Ownership,
		Decisions: deps.Decisions, Writer: deps.Writer,
	}
	n, err := retireLeftovers(context.Background(), cand, "", validateTurnAt.AddDate(0, 0, 1))
	if err != nil || n != 1 {
		t.Fatalf("retire: %d, err %v", n, err)
	}
	if _, ok := w.files["nusashell/release-notes"]; ok {
		t.Error("the retired create left its own leftover behind")
	}
	stored := w.proposals[p.ID()]
	if stored.Status() != enum.SkillProposalDismissed || !strings.HasPrefix(stored.DismissReason(), aggregate.SupersededReasonPrefix) || stored.DecidedOpen() {
		t.Errorf("not retired as a non-refusal: %s %q open=%v", stored.Status(), stored.DismissReason(), stored.DecidedOpen())
	}
}

// A patch keeps the exact bytes it replaced, so a revert can put them back.
func TestApplyPatchKeepsThePreviousFile(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	before := w.files["nusashell/release-notes"]
	if err := applyStored(context.Background(), deps, "sprop_test"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	stored := w.proposals["sprop_test"]
	if stored.Status() != enum.SkillProposalAccepted || stored.PreviousFile() != before {
		t.Fatalf("applied patch: %s previous %q, want %q", stored.Status(), stored.PreviousFile(), before)
	}
	if w.files["nusashell/release-notes"] == before {
		t.Fatal("the patch did not write")
	}
}

func revertInput(id string) RevertInput {
	return RevertInput{ID: id, Reason: "wrong steps", Now: validateTurnAt.AddDate(0, 0, 2)}
}

func TestRevertPatchWritesThePreviousFileBack(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	before := w.files["nusashell/release-notes"]
	if err := applyStored(context.Background(), deps, "sprop_test"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := Revert(context.Background(), deps, revertInput("sprop_test")); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if w.files["nusashell/release-notes"] != before {
		t.Fatalf("the revert did not write the previous file back: %q", w.files["nusashell/release-notes"])
	}
	row := w.rows["nusashell/release-notes"]
	if row == nil || row.Digest() != decideManifestDigest(before, w.support["nusashell/release-notes"]) || row.Level() != enum.SkillLevelAgent {
		t.Fatalf("the row does not follow the restored file: %+v", row)
	}
	stored := w.proposals["sprop_test"]
	if stored.Status() != enum.SkillProposalReverted || stored.DismissReason() != "wrong steps" {
		t.Fatalf("revert recorded as %s %q", stored.Status(), stored.DismissReason())
	}
	if err := Revert(context.Background(), deps, revertInput("sprop_test")); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("a second revert: %v; want 409", err)
	}
}

func TestRevertCreateArchivesTheSkillAndDropsItsRow(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := Revert(context.Background(), deps, revertInput(p.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if _, ok := w.files["nusashell/release-notes"]; ok {
		t.Error("a reverted create left its file live")
	}
	if _, ok := w.rows["nusashell/release-notes"]; ok {
		t.Error("a reverted create left its ownership row")
	}
	if got := w.proposals[p.ID()].Status(); got != enum.SkillProposalReverted {
		t.Fatalf("status = %s", got)
	}
}

// A revert never drops work that came after the change: a later patch or the
// owner's own edit moved the file, so the revert is refused before any write.
func TestRevertRefusesASkillThatMovedSinceTheChange(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	w.files["nusashell/release-notes"] += "\nan edit by the owner"
	w.calls = nil
	err := Revert(context.Background(), deps, revertInput(p.ID()))
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "changed since this change was applied") {
		t.Fatalf("revert over a moved skill: %v; want the moved 409", err)
	}
	if len(w.calls) != 0 {
		t.Fatalf("a refused revert reached the writer: %v", w.calls)
	}
	changes, err := ListChanges(context.Background(), listDeps(deps), "", 10)
	if err != nil || len(changes) != 1 || changes[0].Revertable || changes[0].RevertBlock == "" {
		t.Fatalf("the list must show the change as not revertable with why: %+v, %v", changes, err)
	}
}

func TestRevertOfAPatchWithoutAPreviousFileIsRefused(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	if err := applyStored(context.Background(), deps, "sprop_test"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// A patch applied before earlier versions were kept carries none.
	old := w.proposals["sprop_test"]
	q, err := decideProposals{w}.Get(context.Background(), old.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := q.SetStoredHistory("", time.Time{}); err != nil {
		t.Fatal(err)
	}
	w.proposals[old.ID()] = q
	err = Revert(context.Background(), deps, revertInput("sprop_test"))
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "no earlier version") {
		t.Fatalf("revert without a previous file: %v", err)
	}
}

func TestRevertUnknownOrRetiredChangeIsNotFound(t *testing.T) {
	w, deps := decideSetup()
	if err := Revert(context.Background(), deps, revertInput("sprop_missing")); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown: %v", err)
	}
	p := decideProposal(t, enum.SkillProposalCreate)
	if err := p.Supersede("gone", validateTurnAt); err != nil {
		t.Fatal(err)
	}
	w.proposals[p.ID()] = p
	if err := Revert(context.Background(), deps, revertInput(p.ID())); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a retired change: %v; want 404", err)
	}
}

// decideLearnedSkill seeds one learned agent-level skill — file, support
// map, catalog entry, ownership row — and returns its manifest digest, the
// identity a merge or delete proposal reads it at.
func decideLearnedSkill(w *decideWorld, name, desc, body string, support map[string]string) string {
	rendered := decideRender(repository.SkillDocument{Name: name, Description: desc, Body: body})
	key := "nusashell/" + name
	w.files[key] = rendered
	w.support[key] = support
	// No authored catalog entry: the fake catalog generates the nusashell
	// entry from the file itself, so it disappears with the file exactly as
	// a disk scan would drop an archived skill.
	digest := decideManifestDigest(rendered, support)
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, digest)
	if err != nil {
		panic(err)
	}
	w.rows[key] = row
	return digest
}

// decideMergeWorld seeds a survivor and two sources, then stores an admitted
// merge proposal naming them — the shape Validate hands Apply.
func decideMergeWorld(t *testing.T, w *decideWorld) (survivorDigest, sourceDigest string) {
	t.Helper()
	survivorDigest = decideLearnedSkill(w, "release-notes", "Use when writing release notes",
		"## Steps\n1. read the log\n2. group by area", map[string]string{"references/old.md": "survivor notes"})
	sourceDigest = decideLearnedSkill(w, "release-digest", "Use when writing the weekly release digest",
		"## Coverage\nDigests cover merged changes.\n\n## Layout\nOne line per change.\n\n## Verify\nEvery change listed once.\n\n## Verified\n- the owner approved the layout.",
		map[string]string{"references/digest.md": "digest notes"})
	in := aggregate.SkillProposalInput{
		Op: enum.SkillProposalMerge, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes and the weekly digest",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "release-notes",
		EvidenceKind: enum.SkillEvidenceRead,
		Reason:       "the sources are the same class as a live skill",
		TargetName:   "release-notes", TargetDigest: survivorDigest, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "release-digest", Digest: sourceDigest, Path: "nusashell/release-digest/SKILL.md"},
		},
	}
	p, err := aggregate.NewSkillProposal("sprop_merge", in, validateTurnAt)
	if err != nil {
		t.Fatalf("merge proposal: %v", err)
	}
	w.proposals[p.ID()] = p
	return survivorDigest, sourceDigest
}

// A merge apply writes the survivor, removes every source, and records each
// removed skill's pre-image on the proposal — the revert's whole material.
func TestApplyMergeRemovesEverySource(t *testing.T) {
	w, deps := decideSetup()
	decideMergeWorld(t, w)
	if err := applyStored(context.Background(), deps, "sprop_merge"); err != nil {
		t.Fatalf("apply merge: %v", err)
	}
	if _, ok := w.files["nusashell/release-digest"]; ok {
		t.Fatal("the merged-away source is still on disk")
	}
	if _, ok := w.support["nusashell/release-digest"]; ok {
		t.Fatal("the merged-away source's manifest survived")
	}
	if w.rows["nusashell/release-digest"] != nil {
		t.Fatal("the merged-away source's ownership row survived")
	}
	if !strings.Contains(w.files["nusashell/release-notes"], "group by area and week") {
		t.Fatal("the survivor does not carry the merged body")
	}
	p := w.proposals["sprop_merge"]
	if p.Status() != enum.SkillProposalAccepted {
		t.Fatalf("status = %s, want accepted", p.Status())
	}
	src := p.Sources()[0]
	if src.File == "" || src.Files["references/digest.md"] != "digest notes" {
		t.Fatalf("the source pre-image was not recorded: %+v", src)
	}
	if p.PreviousFile() == "" || p.PreviousFiles()["references/old.md"] != "survivor notes" {
		t.Fatalf("the survivor pre-image was not recorded: %q %v", p.PreviousFile(), p.PreviousFiles())
	}
}

// Reverting a merge puts every removed source back byte-identical — SKILL.md
// and manifest — restores the survivor's pre-image, and re-inserts the
// source ownership rows at their recorded digests.
func TestRevertMergeRestoresEverySource(t *testing.T) {
	w, deps := decideSetup()
	decideMergeWorld(t, w)
	survBefore := w.files["nusashell/release-notes"]
	survSupport := map[string]string{}
	maps.Copy(survSupport, w.support["nusashell/release-notes"])
	srcBefore := w.files["nusashell/release-digest"]
	srcSupport := map[string]string{}
	maps.Copy(srcSupport, w.support["nusashell/release-digest"])
	srcDigest := w.rows["nusashell/release-digest"].Digest()
	if err := applyStored(context.Background(), deps, "sprop_merge"); err != nil {
		t.Fatalf("apply merge: %v", err)
	}
	if err := Revert(context.Background(), deps, revertInput("sprop_merge")); err != nil {
		t.Fatalf("revert merge: %v", err)
	}
	if w.files["nusashell/release-digest"] != srcBefore {
		t.Fatal("the reverted merge did not restore the source's SKILL.md byte-identical")
	}
	if fmt.Sprint(w.support["nusashell/release-digest"]) != fmt.Sprint(srcSupport) {
		t.Fatalf("the reverted merge did not restore the source's manifest: %v", w.support["nusashell/release-digest"])
	}
	if w.files["nusashell/release-notes"] != survBefore {
		t.Fatal("the reverted merge did not restore the survivor's pre-image")
	}
	for k, v := range survSupport {
		if w.support["nusashell/release-notes"][k] != v {
			t.Fatalf("the survivor's manifest lost %s: %v", k, w.support["nusashell/release-notes"])
		}
	}
	row := w.rows["nusashell/release-digest"]
	if row == nil || row.Digest() != srcDigest || row.Level() != enum.SkillLevelAgent {
		t.Fatalf("the source's row was not restored: %+v", row)
	}
	if got := w.proposals["sprop_merge"].Status(); got != enum.SkillProposalReverted {
		t.Fatalf("status = %s, want reverted", got)
	}
}

// A delete apply quarantines the skill and commits its row gone; the revert
// writes the recorded pre-image back create-only and re-inserts the row.
func TestApplyDeleteThenRevertRecreatesTheSkill(t *testing.T) {
	w, deps := decideSetup()
	staleDigest := decideLearnedSkill(w, "stale-log", "Use when keeping a running release log",
		"## Steps\n1. append a line.\n2. never verify it.\n\n## Verify\ntrust it.\n\n## Verified\n- written once.",
		map[string]string{"references/old.md": "stale notes"})
	in := aggregate.SkillProposalInput{
		Op: enum.SkillProposalDelete, Kind: enum.SkillKindMethod,
		Name: "stale-log", Description: "Use when keeping a running release log",
		Evidence:     "stale-log",
		EvidenceKind: enum.SkillEvidenceRead,
		Reason:       "stale procedure — the steps were falsified",
		TargetName:   "stale-log", TargetDigest: staleDigest, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "stale-log", Digest: staleDigest, Path: "nusashell/stale-log/SKILL.md"},
		},
	}
	p, err := aggregate.NewSkillProposal("sprop_delete", in, validateTurnAt)
	if err != nil {
		t.Fatalf("delete proposal: %v", err)
	}
	w.proposals[p.ID()] = p
	before := w.files["nusashell/stale-log"]
	supportBefore := map[string]string{}
	maps.Copy(supportBefore, w.support["nusashell/stale-log"])
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	if _, ok := w.files["nusashell/stale-log"]; ok {
		t.Fatal("the deleted skill is still on disk")
	}
	if w.rows["nusashell/stale-log"] != nil {
		t.Fatal("the deleted skill's row survived the commit")
	}
	if err := Revert(context.Background(), deps, revertInput(p.ID())); err != nil {
		t.Fatalf("revert delete: %v", err)
	}
	if w.files["nusashell/stale-log"] != before {
		t.Fatal("the reverted delete did not restore SKILL.md byte-identical")
	}
	if fmt.Sprint(w.support["nusashell/stale-log"]) != fmt.Sprint(supportBefore) {
		t.Fatalf("the reverted delete did not restore the manifest: %v", w.support["nusashell/stale-log"])
	}
	row := w.rows["nusashell/stale-log"]
	if row == nil || row.Level() != enum.SkillLevelAgent {
		t.Fatalf("the restored row is missing: %+v", row)
	}
}

// A merge whose source moved between admission and apply is refused before
// any write: the survivor's file and every source stay exactly as found.
func TestApplyMergeWithAMovedSourceWritesNothing(t *testing.T) {
	w, deps := decideSetup()
	decideMergeWorld(t, w)
	survivorBefore := w.files["nusashell/release-notes"]
	sourceBefore := w.files["nusashell/release-digest"]
	w.files["nusashell/release-digest"] += "\nedited after the read"
	err := applyStored(context.Background(), deps, "sprop_merge")
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("moved source: %v; want 409", err)
	}
	if w.files["nusashell/release-notes"] != survivorBefore {
		t.Fatal("the survivor was written despite the moved source")
	}
	if w.files["nusashell/release-digest"] != sourceBefore+"\nedited after the read" {
		t.Fatal("the moved source was removed despite the refusal")
	}
}

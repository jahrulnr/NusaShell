package reposkill

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Proposals keeps learned-skill proposals in the application database. It owns
// the row encoding only; what a proposal may say is the aggregate's decision.
type Proposals struct {
	db       *sql.DB
	onChange func(id string, deleted bool)
}

func NewProposals(db *sql.DB) *Proposals { return &Proposals{db: db} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Proposals) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Proposals) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

var _ drepo.SkillProposals = (*Proposals)(nil)

const proposalCols = `id, op, kind, name, description, body, reason, evidence, evidence_kind, tool,
	target_name, target_digest, target_level, status, accepted_path, accepted_level, dismiss_reason,
	original_digest, current_file, current_digest, accepted_digest, created_at, decided_at, decided_open, evidence_at,
	previous_file, reverted_at, files, previous_files, sources`

// skillFilesJSON encodes a manifest's supporting files for storage; an empty
// manifest stores the column default, not an empty JSON document.
func skillFilesJSON(files []valueobject.SkillFile) string {
	if len(files) == 0 {
		return ""
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return ""
	}
	return string(raw)
}

// parseSkillFilesJSON decodes a stored manifest; "" and "[]" both mean none.
func parseSkillFilesJSON(raw string) ([]valueobject.SkillFile, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var files []valueobject.SkillFile
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return nil, err
	}
	return files, nil
}

// skillFilesMapJSON encodes the supporting-file pre-image map the same way,
// keyed entries sorted by path so the stored text is deterministic.
func skillFilesMapJSON(files map[string]string) string {
	if len(files) == 0 {
		return ""
	}
	list := make([]valueobject.SkillFile, 0, len(files))
	for p, c := range files {
		list = append(list, valueobject.SkillFile{Path: p, Content: c})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	return skillFilesJSON(list)
}

// parseSkillFilesMapJSON decodes a stored pre-image into its path map.
func parseSkillFilesMapJSON(raw string) (map[string]string, error) {
	files, err := parseSkillFilesJSON(raw)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out, nil
}

// skillSourcesJSON encodes a proposal's merge/delete source records; an
// empty set stores the column default, not an empty JSON document.
func skillSourcesJSON(sources []aggregate.SkillProposalSource) string {
	if len(sources) == 0 {
		return ""
	}
	raw, err := json.Marshal(sources)
	if err != nil {
		return ""
	}
	return string(raw)
}

// parseSkillSourcesJSON decodes a stored source record; "" and "[]" both
// mean none.
func parseSkillSourcesJSON(raw string) ([]aggregate.SkillProposalSource, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var sources []aggregate.SkillProposalSource
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return nil, err
	}
	return sources, nil
}

func (r *Proposals) Add(ctx context.Context, p *aggregate.SkillProposal) error {
	if p.Status() != enum.SkillProposalPending {
		return apperror.New(400, "only a pending proposal is added; a decided one is a commit", nil)
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO skill_proposals (`+proposalCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID(), string(p.Op()), string(p.Kind()), p.Name(), p.Description(), p.Body(), p.Reason(), p.Evidence(),
		string(p.EvidenceKind()), p.Tool(), p.TargetName(), p.TargetDigest(), string(p.TargetLevel()),
		string(p.Status()), p.AcceptedPath(), string(p.AcceptedLevel()), p.DismissReason(),
		p.OriginalDigest(), p.CurrentFile(), p.CurrentDigest(), p.AcceptedDigest(), ms(p.CreatedAt()), ms(p.DecidedAt()),
		boolInt(p.DecidedOpen()), ms(p.EvidenceAt()), p.PreviousFile(), ms(p.RevertedAt()),
		skillFilesJSON(p.Files()), skillFilesMapJSON(p.PreviousFiles()), skillSourcesJSON(p.Sources()))
	if err != nil && isUniqueViolation(err) {
		// The one-pending index and the primary key both surface as unique
		// violations; the column in the message says which one fired.
		if strings.Contains(err.Error(), "skill_proposals.name") {
			return apperror.New(409, "a pending proposal for this skill already exists", err)
		}
		return apperror.New(409, "a proposal with this id already exists", err)
	}
	if err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

func (r *Proposals) Get(ctx context.Context, id string) (*aggregate.SkillProposal, error) {
	p, err := scanProposal(r.db.QueryRowContext(ctx, `SELECT `+proposalCols+` FROM skill_proposals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.New(404, "no such skill proposal", err)
	}
	return p, err
}

func (r *Proposals) Pending(ctx context.Context) ([]*aggregate.SkillProposal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+proposalCols+` FROM skill_proposals
		WHERE status = 'pending' ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.SkillProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Applying lists the proposals whose write-ahead record is stored but whose
// decision never committed, oldest first — the rows startup recovery settles.
func (r *Proposals) Applying(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+proposalCols+` FROM skill_proposals
		WHERE status = 'applying' ORDER BY created_at, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.SkillProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Seen is the candidate's cooldown: a name the owner refused is not applied
// again inside the window. A pending or applying proposal holds its name
// whatever its op, as the one-open index does. The owner's revert holds the name for its op
// from when it was reverted, and so does an owner dismissal of a proposal that
// was still open. An applied change holds nothing — the loop keeps patching
// the skills it learned — and neither does a stale close or a retirement by
// the pass, which are not refusals of the procedure.
func (r *Proposals) Seen(ctx context.Context, name string, op enum.SkillProposalOp, since time.Time) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_proposals
		WHERE name = ? AND (status IN ('pending', 'applying')
			OR (op = ? AND status = 'reverted' AND reverted_at >= ?)
			OR (op = ? AND status = 'dismissed' AND decided_open = 1 AND decided_at >= ? AND dismiss_reason NOT GLOB ?))`,
		name, string(op), ms(since), string(op), ms(since), aggregate.SupersededReasonPrefix+"*").Scan(&n)
	return n > 0, err
}

// Declined answers the candidate prompt with the owner's refusals since the
// cutoff, newest refusal first: reverts of applied changes, and dismissals of
// proposals that were still open. A retirement and a stale close are not
// refusals, as in Seen.
func (r *Proposals) Declined(ctx context.Context, since time.Time, limit int) ([]*aggregate.SkillProposal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+proposalCols+` FROM skill_proposals
		WHERE (status = 'reverted' AND reverted_at >= ?)
			OR (status = 'dismissed' AND decided_open = 1 AND dismiss_reason NOT GLOB ? AND decided_at >= ?)
		ORDER BY CASE status WHEN 'reverted' THEN reverted_at ELSE decided_at END DESC, id DESC LIMIT ?`,
		ms(since), aggregate.SupersededReasonPrefix+"*", ms(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.SkillProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Changes is the audit list of applied changes — standing or reverted —
// newest apply first. It is a pure read; writes happen only through the
// decision adapters.
func (r *Proposals) Changes(ctx context.Context, limit int) ([]*aggregate.SkillProposal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+proposalCols+`
		FROM skill_proposals
		WHERE status IN ('accepted', 'reverted')
		ORDER BY decided_at DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.SkillProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func scanProposal(s interface{ Scan(...any) error }) (*aggregate.SkillProposal, error) {
	var id, op, kind, name, desc, body, reason, evidence, evidenceKind, tool string
	var targetName, targetDigest, targetLevel, status, acceptedPath, acceptedLevel, dismissReason string
	var originalDigest, currentFile, currentDigest, acceptedDigest string
	var previousFile, filesJSON, previousFilesJSON, sourcesJSON string
	var created, decided, evidenceAt, reverted int64
	var decidedOpen int
	if err := s.Scan(&id, &op, &kind, &name, &desc, &body, &reason, &evidence, &evidenceKind, &tool,
		&targetName, &targetDigest, &targetLevel, &status, &acceptedPath, &acceptedLevel, &dismissReason,
		&originalDigest, &currentFile, &currentDigest, &acceptedDigest, &created, &decided, &decidedOpen, &evidenceAt,
		&previousFile, &reverted, &filesJSON, &previousFilesJSON, &sourcesJSON); err != nil {
		return nil, err
	}
	// The merge/delete source records are admission data: the draft rules
	// judge them, so they must reach the constructor, not a setter after it.
	sources, err := parseSkillSourcesJSON(sourcesJSON)
	if err != nil {
		return nil, fmt.Errorf("stored skill change %q: %w", id, err)
	}
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalOp(op), Kind: enum.SkillKind(kind), Tool: tool,
		Name: name, Description: desc, Body: body, Reason: reason,
		Evidence: evidence, EvidenceKind: enum.SkillEvidenceKind(evidenceKind), EvidenceAt: at(evidenceAt),
		TargetName: targetName, TargetDigest: targetDigest, TargetLevel: enum.SkillLevel(targetLevel),
		Sources: sources,
	}, at(created))
	if err != nil {
		return nil, fmt.Errorf("stored skill change %q: %w", id, err)
	}
	if err := p.SetStored(enum.SkillProposalStatus(status), acceptedPath, enum.SkillLevel(acceptedLevel), dismissReason, at(created), at(decided), decidedOpen != 0); err != nil {
		return nil, err
	}
	p.SetStoredFileState(originalDigest, currentFile, currentDigest, acceptedDigest)
	if err := p.SetStoredHistory(previousFile, at(reverted)); err != nil {
		return nil, err
	}
	files, err := parseSkillFilesJSON(filesJSON)
	if err != nil {
		return nil, err
	}
	previousFiles, err := parseSkillFilesMapJSON(previousFilesJSON)
	if err != nil {
		return nil, err
	}
	if err := p.SetStoredManifest(files, previousFiles); err != nil {
		return nil, err
	}
	return p, nil
}

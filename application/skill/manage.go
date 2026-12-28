package skill

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ManageDeps is everything one manage call touches: the review room's
// conversation, the pass registry its citations are judged against, the same
// stores Apply writes through, and the budget the catalog is checked against.
// It is the review agent's only write path — every action becomes a proposal
// the domain validates, never a file write.
type ManageDeps struct {
	Convs     drepo.Conversation
	Passes    *ReviewPasses
	Catalog   drepo.Skills
	Proposals drepo.SkillProposals
	Ownership drepo.SkillOwnership
	Decisions drepo.SkillDecisions
	Writer    drepo.SkillWriter
	Budget    int
	Folders   SkillFolders
	// Library is the shared write gate: admission, apply, and retirement
	// run inside one locked section so a library reset cannot interleave.
	// Nil runs ungated.
	Library *LibraryWrites
	// Deletions forgets learned skills whose files were deleted outside
	// NusaShell before the catalog is read; nil skips the cleanup.
	Deletions drepo.SkillDeletions
	// Builds records what a builder room's creates came to (#484); nil
	// records nothing.
	Builds drepo.SkillBuildOutcomes
	// Log records a failed outcome write; nil logs to the default logger.
	Log *slog.Logger
}

// Manage actions. Create writes a new learned skill; patch rewrites
// SKILL.md through old/new text, write_file upserts one manifest supporting
// file, remove_file drops one. Merge rewrites one of its sources — the
// survivor the call names — with the merged content and removes every other
// source; delete removes the named learned skill outright.
const (
	ManageCreate     = "create"
	ManagePatch      = "patch"
	ManageWriteFile  = "write_file"
	ManageRemoveFile = "remove_file"
	ManageMerge      = "merge"
	ManageDelete     = "delete"
)

// RuleReadBeforeWrite refuses a mutation of text the pass never showed the
// agent: a patch of SKILL.md, or a write/remove of a supporting file that
// already exists. A create and a brand-new file need no read.
const RuleReadBeforeWrite = Rule("read-before-write")

// ManageInput is one skill_manage call. Action selects the shape; Name is
// the new skill for create and the learned target for the rest. Evidence is
// the structured citation every mutation must carry — the same shape the
// candidate's drafts use, judged by the same proof.
type ManageInput struct {
	Action      string
	Kind        string // create: tool|method; a patch keeps the target's
	Name        string
	Description string
	Body        string // create: the whole SKILL.md body; patch: ignored
	OldString   string // patch: exact text to replace, once
	NewString   string
	FilePath    string // write_file/remove_file: path inside references/, templates/, assets/, or scripts/
	FileContent string // write_file
	Files       []valueobject.SkillFile
	// Sources is the merge's removal list — the name of every learned
	// skill the merged content absorbs. The digest each source record
	// carries is filled from the pass's read log, never taken on the
	// call's word. Delete names its target in Name and carries no sources.
	Sources []string
	// Genre declares the body contract a create writes — procedure when
	// empty. The patch-shaped actions infer it from the resulting body.
	Genre     string
	Evidence  Citation
	Reason    string
	Workspace string
	Now       time.Time
}

// ManageResult is what the tool shows the model: either the applied change,
// or every rule the draft broke so it can fix and call again.
type ManageResult struct {
	Applied    bool
	ChangeID   string
	Digest     string
	Violations []Violation
	Notes      []string
}

// Manage turns one skill_manage call into a stored-and-applied change. It
// reads the world the way the candidate pass does — the effective catalog,
// the ownership rows, the learned state — validates the draft against the
// turn's facts, and only then writes through the proposal lifecycle. A
// refused draft is a result, not an error; store and apply failures are
// errors. Nothing here touches the filesystem directly.
func Manage(ctx context.Context, deps ManageDeps, in ManageInput) (ManageResult, error) {
	if in.Now.IsZero() {
		return ManageResult{}, errors.New("a manage call carries when it ran")
	}
	convID := dservice.ConversationID(ctx)
	if convID == "" {
		return ManageResult{}, errors.New("a manage call runs inside a conversation turn")
	}
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil {
		return ManageResult{}, err
	}
	// A builder room submits the skill it was built to make and nothing
	// else: before any catalog read, every other action is a refused
	// result, not an error the model must decode.
	if !conv.Build().IsZero() && in.Action != ManageCreate {
		return ManageResult{Violations: []Violation{{
			Rule:    RuleOp,
			Message: "a skill builder submits its own skill with create; it does not change or remove other skills",
		}}}, nil
	}
	builderCreate := !conv.Build().IsZero() && in.Action == ManageCreate
	res, err := manageApply(ctx, deps, conv, in)
	if builderCreate {
		recordBuildOutcome(ctx, deps, conv.ID(), in, res, err)
	}
	return res, err
}

// manageApply is Manage's flow once the room and action are known: facts,
// catalog, draft, validation, proposal, and the gated write.
func manageApply(ctx context.Context, deps ManageDeps, conv *aggregate.Conversation, in ManageInput) (ManageResult, error) {
	forgetMissing(ctx, deps.Library, deps.Deletions, in.Now)
	facts, err := manageFacts(ctx, deps, conv)
	if err != nil {
		return ManageResult{}, err
	}
	catalog, _, err := catalogView(ctx, deps.Catalog, deps.Folders, in.Workspace)
	if err != nil {
		return ManageResult{}, err
	}
	live, err := candidateLive(ctx, deps.Ownership, catalog.Skills)
	if err != nil {
		return ManageResult{}, err
	}
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, in.Workspace, nil)
	if err != nil {
		return ManageResult{}, err
	}
	owned := make([]string, 0, len(st.rows))
	for name := range st.rows {
		owned = append(owned, name)
	}
	read := readSkillNames(ctx, catalog.Skills)
	reads := readSkillDigests(ctx, deps.Writer, catalog.Skills)

	draft, files, previous, vs, err := manageDraft(ctx, deps, in, catalog.Skills, live, reads)
	if err != nil {
		return ManageResult{}, err
	}
	if len(vs) > 0 {
		return ManageResult{Violations: vs}, nil
	}
	res := Validate(Check{
		Draft:         draft,
		Facts:         facts,
		Live:          live,
		Owned:         owned,
		Files:         files,
		PreviousFiles: previous,
		Read:          read,
		Reads:         reads,
		Budget:        deps.Budget,
	})
	if len(res.Violations) > 0 {
		return ManageResult{Violations: res.Violations, Notes: res.Notes}, nil
	}
	p, err := res.Proposal("", in.Now)
	if err != nil {
		return ManageResult{}, err
	}
	// The manifest rides on the proposal before its file state is stamped:
	// the digest names SKILL.md and the supporting files together.
	if err := p.SetStoredManifest(files, nil); err != nil {
		return ManageResult{}, apperror.New(400, err.Error(), nil)
	}
	// The content scan refuses before a row exists: this path has no
	// reviewer to ask, so a standing instruction or a credential shape is
	// a violation the model reads, never a stored change Apply must undo.
	// Apply scans again at the write boundary for every other producer.
	if vs := aggregate.CheckSkillContentRisk(contentRiskFields(p)); len(vs) > 0 {
		out := make([]Violation, len(vs))
		for i, v := range vs {
			out[i] = Violation{Rule: Rule(v.Rule), Message: v.Message}
		}
		return ManageResult{Violations: out}, nil
	}
	if deps.Writer != nil {
		if digest, err := deps.Writer.DigestManifest(proposalDocument(p)); err == nil {
			if err := p.SetFileState(digest); err != nil {
				return ManageResult{}, err
			}
		}
	}
	applyDeps := ApplyDeps{
		Proposals: deps.Proposals,
		Decisions: deps.Decisions,
		Ownership: deps.Ownership,
		Catalog:   deps.Catalog,
		Writer:    deps.Writer,
		Budget:    deps.Budget,
		Folders:   deps.Folders,
	}
	// Admission, apply, and retirement are one write phase under the library
	// gate: a reset cannot interleave between the stored row and its file.
	writeErr := deps.Library.Run(ctx, func(ctx context.Context) error {
		if err := deps.Proposals.Add(ctx, p); err != nil {
			return apperror.New(409, "the store refused the change: "+err.Error(), err)
		}
		if err := Apply(ctx, applyDeps, p, in.Workspace, in.Now); err != nil {
			// The row must not linger pending: a retry of the same name would hit
			// the store's one-open-proposal rule, and a create's leftover file is
			// this call's to release, exactly as the candidate pass does. A row
			// already applying is mid-write — its pre-image is durable and startup
			// recovery settles it — so it is never retired from here.
			if p.Status() == enum.SkillProposalPending {
				if rerr := retireManageLeftover(ctx, deps, in.Workspace, p, in.Now); rerr != nil {
					return rerr
				}
			}
			return err
		}
		return nil
	})
	if writeErr != nil {
		return ManageResult{}, writeErr
	}
	return ManageResult{Applied: true, ChangeID: p.ID(), Digest: p.AcceptedDigest(), Notes: res.Notes}, nil
}

// manageFacts answers the evidence facts the room's citations are judged
// against. A review room cites the source window its pass bound; a builder
// room cites its own persisted work — every tool call it made and the
// build brief that opened it. A room with neither has nothing a citation
// can rest on.
func manageFacts(ctx context.Context, deps ManageDeps, conv *aggregate.Conversation) (Facts, error) {
	if !conv.Build().IsZero() {
		return builderFacts(ctx, deps, conv)
	}
	facts, ok := deps.Passes.factsOf(conv.ID())
	if !ok {
		return Facts{}, apperror.New(409, "no review pass is running in this room, so nothing can be cited", nil)
	}
	return facts, nil
}

// builderFacts is what a skill builder room may cite (#318): the room's
// whole persisted history — every tool call it ran, across turn steps,
// since each result is patched into the store before the next step's
// tools execute — and the build brief, the room's first user message,
// whose quote is valid evidence like any owner line.
func builderFacts(ctx context.Context, deps ManageDeps, conv *aggregate.Conversation) (Facts, error) {
	msgs, err := deps.Convs.LoadAt(ctx, conv.ID(), 0, 0)
	if err != nil {
		return Facts{}, err
	}
	var f Facts
	f.Builder = true
	for _, m := range msgs {
		if m.Role() == enum.RoleUser && len(f.OwnerLines) == 0 {
			f.OwnerLines = append(f.OwnerLines, OwnerLine{Turn: m.ID(), At: m.CreatedAt(), Text: m.Content(), OpensTurn: true})
		}
		for _, tc := range m.ToolCalls() {
			f.Calls = append(f.Calls, tc)
		}
	}
	return f, nil
}

// readSkillNames names the learned skills whose SKILL.md this pass already
// read: the read tools mark the file's path on the turn state, and a name
// whose path is marked is text the model was shown — the patch-unread rule's
// Read list.
func readSkillNames(ctx context.Context, skills []drepo.Skill) []string {
	state := dservice.TurnStateFrom(ctx)
	var read []string
	for _, s := range skills {
		if enum.SkillRoot(s.Source) == enum.SkillRootNusashell && state.Seen("read", s.Path) {
			read = append(read, s.Name)
		}
	}
	return read
}

// readSkillDigests is the pass's full-read log as the merge/delete evidence
// rule reads it: for each learned skill whose SKILL.md read_skill returned
// this pass and whose every manifest file the file read also showed, the
// manifest digest those reads saw. A skill read only in part — or whose
// bytes moved since — is absent, so a citation against it cannot prove.
func readSkillDigests(ctx context.Context, writer drepo.SkillWriter, skills []drepo.Skill) map[string]string {
	state := dservice.TurnStateFrom(ctx)
	out := map[string]string{}
	if writer == nil {
		return out
	}
	for _, s := range skills {
		if enum.SkillRoot(s.Source) != enum.SkillRootNusashell {
			continue
		}
		digest, ok := state.Digest("read", s.Path)
		if !ok {
			continue
		}
		files, err := writer.ReadFiles(ctx, enum.SkillRootNusashell, s.Name)
		if err != nil {
			continue
		}
		full := true
		for rel := range files {
			if !state.Seen("read", manifestReadPath(s.Path, rel)) {
				full = false
				break
			}
		}
		if full {
			out[s.Name] = digest
		}
	}
	return out
}

// manageDraft resolves one manage call into the validator's draft plus the
// manifest the change writes and the pre-image it rewrites — the pair the
// per-file evidence rule reads. Read-before-write refusals come back as
// violations here, before Validate runs: they are this use case's own rule,
// not the draft rules'. Store reads that fail are errors, not refusals.
func manageDraft(ctx context.Context, deps ManageDeps, in ManageInput, skills []drepo.Skill, live []LiveSkill, reads map[string]string) (Draft, []valueobject.SkillFile, map[string]string, []Violation, error) {
	switch in.Action {
	case ManageCreate:
		return Draft{
			Op: "create", Kind: in.Kind, Name: in.Name,
			Description: in.Description, Body: in.Body, Genre: in.Genre,
			Reason: in.Reason, Cite: in.Evidence,
		}, in.Files, nil, nil, nil
	case ManagePatch, ManageWriteFile, ManageRemoveFile:
		return managePatchDraft(ctx, deps, in, skills, live)
	case ManageMerge, ManageDelete:
		return manageTriageDraft(ctx, deps, in, skills, live, reads)
	default:
		return Draft{}, nil, nil, []Violation{{
			Rule:    RuleOp,
			Message: fmt.Sprintf("the action %q is not create, patch, write_file, remove_file, merge, or delete", in.Action),
		}}, nil
	}
}

// learnedTarget resolves the learned skill a manage call names: a
// nusashell-root skill at agent level, or the violation that says which
// rule the name broke. level is the live level the caller checked.
func learnedTarget(in ManageInput, skills []drepo.Skill, live []LiveSkill) (*drepo.Skill, []Violation) {
	var target *drepo.Skill
	for i := range skills {
		if enum.SkillRoot(skills[i].Source) == enum.SkillRootNusashell && skills[i].Name == in.Name {
			t := skills[i]
			target = &t
			break
		}
	}
	if target == nil {
		return nil, []Violation{{
			Rule:    RuleOpTarget,
			Message: fmt.Sprintf("%q is not a learned skill this room may rewrite", in.Name),
		}}
	}
	level := enum.SkillLevel("")
	for _, l := range live {
		if l.Root == enum.SkillRootNusashell && l.Name == in.Name {
			level = l.Level
			break
		}
	}
	if level != enum.SkillLevelAgent {
		return nil, []Violation{{
			Rule:    RuleOpTarget,
			Message: fmt.Sprintf("%q is not at agent level; the review pass rewrites only what the loop itself wrote", in.Name),
		}}
	}
	return target, nil
}

// managePatchDraft builds the patch-shaped draft the three target actions
// share: the proposal always carries the target's current description,
// kind, and — except for patch — its current body, because only the manifest
// or the body's replaced span changes. The genre is inferred from the
// resulting body and manifest, the same rules a disk read answers to.
func managePatchDraft(ctx context.Context, deps ManageDeps, in ManageInput, skills []drepo.Skill, live []LiveSkill) (Draft, []valueobject.SkillFile, map[string]string, []Violation, error) {
	target, vs := learnedTarget(in, skills, live)
	if len(vs) > 0 {
		return Draft{}, nil, nil, vs, nil
	}
	// The catalog read returns the whole SKILL.md; the proposal carries its
	// parts, so the file is parsed back before anything is compared or
	// replaced — a patch's old_string names body text, never frontmatter.
	_, file, err := deps.Catalog.Read(ctx, in.Workspace, in.Name)
	if err != nil {
		return Draft{}, nil, nil, nil, err
	}
	doc, _, err := deps.Writer.ValidateFile(file)
	if err != nil {
		return Draft{}, nil, nil, nil, err
	}
	manifest, err := deps.Writer.ReadFiles(ctx, enum.SkillRootNusashell, in.Name)
	if err != nil {
		return Draft{}, nil, nil, nil, err
	}
	// The pre-image the evidence rule compares against: the manifest as the
	// disk holds it, before this call's one edit.
	previous := maps.Clone(manifest)
	state := dservice.TurnStateFrom(ctx)
	newBody := doc.Body

	switch in.Action {
	case ManagePatch:
		if !state.Seen("read", target.Path) {
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleReadBeforeWrite,
				Message: fmt.Sprintf("a patch rewrites %s, and this pass never read it; read_skill or read_file the skill first", in.Name),
			}}, nil
		}
		switch n := strings.Count(doc.Body, in.OldString); {
		case in.OldString == "" || n == 0:
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleReadBeforeWrite,
				Message: fmt.Sprintf("old_string does not appear in the body of %s", in.Name),
			}}, nil
		case n > 1:
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleReadBeforeWrite,
				Message: fmt.Sprintf("old_string appears %d times in the body of %s; it must name one exact span", n, in.Name),
			}}, nil
		}
		newBody = strings.Replace(doc.Body, in.OldString, in.NewString, 1)
	case ManageWriteFile:
		if _, exists := manifest[in.FilePath]; exists && !state.Seen("read", manifestReadPath(target.Path, in.FilePath)) {
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleReadBeforeWrite,
				Message: fmt.Sprintf("%s already exists and this pass never read it; read_file it before overwriting", in.FilePath),
			}}, nil
		}
		manifest[in.FilePath] = in.FileContent
	case ManageRemoveFile:
		if _, exists := manifest[in.FilePath]; !exists {
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleOpTarget,
				Message: fmt.Sprintf("%s has no manifest file %q to remove", in.Name, in.FilePath),
			}}, nil
		}
		if !state.Seen("read", manifestReadPath(target.Path, in.FilePath)) {
			return Draft{}, nil, nil, []Violation{{
				Rule:    RuleReadBeforeWrite,
				Message: fmt.Sprintf("%s is removed only after this pass reads it; read_file it first", in.FilePath),
			}}, nil
		}
		delete(manifest, in.FilePath)
	}

	kind, err := manageKind(ctx, deps, in.Name)
	if err != nil {
		return Draft{}, nil, nil, nil, err
	}
	files := manifestFilesOf(manifest)
	// A write_file's citation is the file's evidence — the call exists to
	// write that one file — attached only when the content actually moved,
	// so a carried file never borrows this call's citation.
	if in.Action == ManageWriteFile {
		for i := range files {
			if files[i].Path == in.FilePath {
				if old, ok := previous[in.FilePath]; !ok || old != in.FileContent {
					files[i].Evidence = fileEvidenceOf(in.Evidence)
				}
			}
		}
	}
	return Draft{
		Op: "patch", Kind: kind, Name: in.Name, Target: in.Name,
		Description: doc.Description, Body: newBody,
		Genre:  string(aggregate.InferSkillGenre(newBody, files)),
		Reason: in.Reason, Cite: in.Evidence,
	}, files, previous, nil, nil
}

// fileEvidenceOf carries a manage call's citation onto the supporting file
// the call wrote — the same citation the call-level evidence proves.
func fileEvidenceOf(c Citation) *valueobject.SkillFileEvidence {
	return &valueobject.SkillFileEvidence{Kind: c.Kind, Quote: c.Quote, Call: c.Call, Tool: c.Tool, Turns: c.Turns}
}

// manifestReadPath is the absolute path a manifest file's read is recorded
// under: the skill's directory plus the manifest-relative path.
func manifestReadPath(skillMD, rel string) string {
	return filepath.Join(filepath.Dir(skillMD), filepath.FromSlash(rel))
}

// manageTriageDraft builds the merge or delete draft. Both rest on the
// pass's own read citations — the validator proves them against the read
// log, not the owner's window — so this side resolves only what the catalog
// can answer: the survivor or target must be a learned agent-level skill,
// and every merge source resolves to its catalog path. The read proof
// itself is Validate's, through Check.Reads.
func manageTriageDraft(ctx context.Context, deps ManageDeps, in ManageInput, skills []drepo.Skill, live []LiveSkill, reads map[string]string) (Draft, []valueobject.SkillFile, map[string]string, []Violation, error) {
	target, vs := learnedTarget(in, skills, live)
	if len(vs) > 0 {
		return Draft{}, nil, nil, vs, nil
	}
	kind, err := manageKind(ctx, deps, in.Name)
	if err != nil {
		return Draft{}, nil, nil, nil, err
	}
	if in.Action == ManageDelete {
		// The delete writes no content: the draft carries the target's own
		// description for the audit list, the target as its one source
		// record at the digest the catalog reads, and no body — the domain's
		// shape rules judge the rest.
		_, file, err := deps.Catalog.Read(ctx, in.Workspace, in.Name)
		if err != nil {
			return Draft{}, nil, nil, nil, err
		}
		doc, _, err := deps.Writer.ValidateFile(file)
		if err != nil {
			return Draft{}, nil, nil, nil, err
		}
		return Draft{
			Op: "delete", Kind: kind, Name: in.Name, Target: in.Name,
			Description: doc.Description,
			Reason:      in.Reason, Cite: in.Evidence,
			Sources: []DraftSource{{Name: in.Name, Digest: target.Digest, Path: target.Path}},
		}, nil, nil, nil, nil
	}

	// The merge's survivor is the target the call names; every source it
	// removes resolves its path from the catalog — the call's word is never
	// taken for where a skill lives. A source the catalog does not hold
	// still reaches the validator, which reports it alongside every other
	// broken rule.
	byName := map[string]*drepo.Skill{}
	for i := range skills {
		if enum.SkillRoot(skills[i].Source) == enum.SkillRootNusashell {
			s := skills[i]
			byName[s.Name] = &s
		}
	}
	sources := make([]DraftSource, 0, len(in.Sources))
	manifests := make([]map[string]string, 0, len(in.Sources)+1)
	if m, err := deps.Writer.ReadFiles(ctx, enum.SkillRootNusashell, in.Name); err == nil {
		manifests = append(manifests, m)
	}
	for _, name := range in.Sources {
		ds := DraftSource{Name: name, Digest: reads[name]}
		if cat, ok := byName[name]; ok {
			ds.Path = cat.Path
			if m, err := deps.Writer.ReadFiles(ctx, enum.SkillRootNusashell, name); err == nil {
				manifests = append(manifests, m)
			}
		}
		sources = append(sources, ds)
	}
	// The carried-file rule reads the merged manifest against every touched
	// skill's: a file whose bytes a source already held at that path keeps
	// its own evidence and owes no new citation.
	previous := carriedEvidencePrevious(in.Files, manifests...)
	return Draft{
		Op: "merge", Kind: kind, Name: in.Name, Target: in.Name,
		Description: in.Description, Body: in.Body,
		Genre:  in.Genre,
		Reason: in.Reason, Cite: in.Evidence,
		Sources: sources,
	}, in.Files, previous, nil, nil
}

// manageKind resolves the proposal kind for a patch-shaped action: the
// kind the skill's newest applied change carried, else method — a patch
// never silently reclassifies its target.
func manageKind(ctx context.Context, deps ManageDeps, name string) (string, error) {
	changes, err := deps.Proposals.Changes(ctx, recordedChangesScan)
	if err != nil {
		return "", err
	}
	for _, c := range changes {
		if c.Name() == name && c.Status() == enum.SkillProposalAccepted {
			return string(c.Kind()), nil
		}
	}
	return string(enum.SkillKindMethod), nil
}

// retireManageLeftover closes the row a failed manage call stored, the way
// the candidate pass retires its own leftovers: superseded with the cause,
// the create's own file released, then committed with no row. A patch's
// file was never touched by a refused apply, so nothing else is owed.
func retireManageLeftover(ctx context.Context, deps ManageDeps, workspace string, p *aggregate.SkillProposal, now time.Time) error {
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, workspace, []*aggregate.SkillProposal{p})
	if err != nil {
		return err
	}
	cause := leftoverCause
	if !st.open(p) {
		cause = st.supersedeCause(p)
	}
	if err := p.Supersede(cause, now); err != nil {
		return err
	}
	if _, err := releaseOwnFile(ctx, deps.Writer, st, p); err != nil {
		return err
	}
	return deps.Decisions.Commit(ctx, p, nil)
}

// recordBuildOutcome stores what a builder room's create came to (#484):
// installed with its change id, refused with every violation's message or
// the error's text. A failed write is logged and never changes the answer
// the model reads.
func recordBuildOutcome(ctx context.Context, deps ManageDeps, roomID string, in ManageInput, res ManageResult, err error) {
	if deps.Builds == nil {
		return
	}
	o := drepo.SkillBuildOutcome{RoomID: roomID, Skill: in.Name, At: in.Now}
	switch {
	case err != nil:
		o.Result = enum.SkillBuildRefused
		o.Reason = err.Error()
	case res.Applied:
		o.Result = enum.SkillBuildInstalled
		o.ChangeID = res.ChangeID
	case len(res.Violations) > 0:
		o.Result = enum.SkillBuildRefused
		msgs := make([]string, len(res.Violations))
		for i, v := range res.Violations {
			msgs[i] = v.Message
		}
		o.Reason = strings.Join(msgs, "; ")
	default:
		return
	}
	if rerr := deps.Builds.Record(ctx, o); rerr != nil {
		log := deps.Log
		if log == nil {
			log = slog.Default()
		}
		log.Warn("skill_build_outcome", "room", roomID, "err", rerr)
	}
}

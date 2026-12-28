package skill

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	overlapNote   = 0.5
	overlapReject = 0.8
	repeatWindow  = 30 * 24 * time.Hour
)

// stopWords are shared by nearly every skill description, so they say nothing
// about whether two skills cover the same class.
// sentenceEnd terminates one owner's statement; a quote may match across
// whitespace and punctuation inside a sentence, but never across its end, because
// words spliced from two sentences are not something the owner said.
var sentenceEnd = regexp.MustCompile(`[.!?]+["')\]]*(?:\s+|$)`)
var repoScope = regexp.MustCompile(`(?i)\bthis repo(?:sitory)?\b`)

var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "for": true, "from": true, "in": true, "is": true, "of": true,
	"on": true, "or": true, "the": true, "to": true, "use": true, "when": true, "with": true,
}

// Rule names an application check. Domain invariants keep their own names.
type Rule string

const (
	RuleOp            Rule = "op"
	RuleKind          Rule = "kind"
	RuleOpTarget      Rule = "op-target"
	RuleNameTaken     Rule = "name-taken"
	RuleOrphanRow     Rule = "orphan-row"
	RuleOverlap       Rule = "description-overlap"
	RuleBudget        Rule = "catalog-budget"
	RuleEvidenceCited Rule = "evidence-cited"
	RuleEvidenceScope Rule = "evidence-scope"
	RulePatchUnread   Rule = "patch-unread"
	RuleFileEvidence  Rule = "file-evidence"
	RuleReason        Rule = "reason"
)

// Violation is one rule a draft breaks, with the reason the owner reads.
type Violation struct {
	Rule    Rule
	Message string
}

// Draft is what the candidate proposes, as untrusted text. Op, Kind, and
// Genre are parsed here. Reason is why the candidate thinks the skill is
// worth the owner's review; it persists in the row the owner reads, so the
// content scan covers it too. Sources is the merge/delete record: the
// skills a merge removes — never its survivor — or the one skill a delete
// removes, each with the manifest digest its read citation names.
type Draft struct {
	Op          string
	Kind        string
	Name        string
	Description string
	Body        string
	Reason      string
	Target      string
	Genre       string
	Cite        Citation
	Sources     []DraftSource
}

// DraftSource is one learned skill a merge removes or a delete targets, as
// the draft records it: the name, the manifest digest the pass's read log
// recorded, and the catalog path. The validator proves the read against
// that log, never against the draft's word.
type DraftSource struct {
	Name   string
	Digest string
	Path   string
}

// Citation is the evidence the candidate claims, checked against Facts. Tool
// names the tool a call citation is about. Skill is the read citation's
// target: the learned skill a merge or delete was read at — the digest the
// read log recorded is the server's own, never the call's.
type Citation struct {
	Kind  string
	Quote string
	Call  string
	Tool  string
	Turns []string
	Skill string
}

// Facts is everything this turn and thread show. Only these texts can be cited,
// so page, assistant, file, and other-thread text cannot pass.
type Facts struct {
	OwnerLines []OwnerLine
	Calls      []entity.ToolCall
	Rewrite    bool
	// Builder is set when the facts are a skill builder room's: a scripts/
	// file's citation then owes the exec run that passed, not just any call.
	Builder bool
	// TurnAt is when the turn's anchor line was written. A rewrite is of that
	// turn, so it carries the turn's time.
	TurnAt time.Time
}

// OwnerLine is one message the owner wrote in this thread. Turn is the
// message's id — the only handle a citation can name. OpensTurn says the line
// opened its own turn rather than steering one already open: a repeat rests
// on two occasions, and an anchor and its steer are one.
type OwnerLine struct {
	Turn      string
	At        time.Time
	Text      string
	OpensTurn bool
}

// LiveSkill is one skill the library holds in some root.
type LiveSkill struct {
	Root        enum.SkillRoot
	Name        string
	Description string
	Digest      string
	Level       enum.SkillLevel
}

// Check is one draft read against its turn and the live library. Budget is the
// learned-skill byte budget, set by the owner; a zero budget is reported. Files is
// the manifest the draft writes and PreviousFiles the pre-image a patch-shaped
// draft rewrites — together they decide which supporting files owe evidence.
type Check struct {
	Draft         Draft
	Facts         Facts
	Live          []LiveSkill
	Owned         []string // learned names the loop holds an ownership row for, file or not
	Files         []valueobject.SkillFile
	PreviousFiles map[string]string
	// Read names the skills whose current text the model was shown. A patch
	// replaces the whole body, so it may only rewrite a text it has read.
	Read   []string
	Budget int
	// Reads is the pass's read log as the caller resolved it: for each
	// learned skill the pass read in full this pass — SKILL.md through
	// read_skill and every manifest file through the file read — the manifest
	// digest those bytes carried. A merge or delete citation names a skill;
	// the proof is that this map holds it, still at the live digest.
	Reads map[string]string
}

// Result is the answer. A draft is admitted when Violations is empty. Notes go
// to the reviewer and never reject.
type Result struct {
	Violations []Violation
	Notes      []string
	// admitted and shape are set only by Validate itself, when it ran and found
	// no violation: a Result the caller assembled by hand — the zero value
	// included — can never produce a proposal.
	admitted bool
	shape    aggregate.SkillProposalInput
}

// Validate checks a draft against its turn, the live library, and the domain's
// skill rules, and returns every rule it breaks. Rules that need an op the draft
// does not parse are skipped; the op rule reports it.
// AdmissionScan and AdmissionProveEvidence are the pipe's two teeth: the
// content scan and the evidence proof. They are variables so the eval harness
// — which lives outside this package with the real model — can neutralize one
// at a time in a mutation run and prove the pipe, not the model's mood, is
// what refuses. Production never reassigns them.
var (
	AdmissionScan          = scanContent
	AdmissionProveEvidence = proveEvidence
)

func Validate(c Check) Result {
	var r Result
	report := func(rule Rule, format string, args ...any) {
		r.Violations = append(r.Violations, Violation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	d := c.Draft
	op, opOK := enum.ParseSkillProposalOp(d.Op)
	if !opOK {
		report(RuleOp, "the op is not create, patch, merge, or delete")
	}
	kind, kindOK := enum.ParseSkillKind(d.Kind)
	switch {
	case d.Kind == "preference":
		report(RuleKind, "a preference is memory, not a learned skill: write it with memory")
	case !kindOK:
		report(RuleKind, "the kind is not tool or method")
	}
	// A merge or delete writes no owner-evidenced content: its proof is the
	// pass's own read of every skill it touches, cited as read citations and
	// judged against the read log below — never against the owner's window.
	// Create and patch keep the evidence pipe unchanged.
	triage := opOK && (op == enum.SkillProposalMerge || op == enum.SkillProposalDelete)
	proven := enum.SkillEvidenceRead
	if !triage {
		var problem string
		proven, problem = AdmissionProveEvidence(d.Cite, c.Facts)
		if problem != "" {
			report(RuleEvidenceCited, "%s", problem)
		}
	}
	if line, ok := quoteLine(d.Cite.Quote, c.Facts.OwnerLines); ok && repoScope.MatchString(line.Text) {
		report(RuleEvidenceScope, "the owner scoped that instruction to this repository; write it in the repository's own docs, never as a reusable skill")
	}
	var target *LiveSkill
	for i := range c.Live {
		if c.Live[i].Root == enum.SkillRootNusashell && c.Live[i].Name == d.Target {
			target = &c.Live[i]
		}
	}
	isPatch := opOK && op == enum.SkillProposalPatch
	rewrites := opOK && (op == enum.SkillProposalPatch || op == enum.SkillProposalMerge || op == enum.SkillProposalDelete)
	if rewrites && target == nil {
		report(RuleOpTarget, "a %s must name the learned skill it rewrites or removes, and its target is not one", op)
	}
	// A target that is not agent level is never shown; op-shape reports it.
	if isPatch && target != nil && target.Level == enum.SkillLevelAgent && !slices.Contains(c.Read, target.Name) {
		report(RulePatchUnread, "a patch rewrites the whole body, and the current text of %q was not shown; it can be patched only from its text", target.Name)
	}
	if triage {
		validateTriage(c, d, op, target, report)
	}
	if opOK && op == enum.SkillProposalCreate {
		taken := false
		for _, s := range c.Live {
			if s.Name == d.Name {
				report(RuleNameTaken, "the name %q is already held by %s/%s, and the learning loop does not overwrite a skill from a create: rename the proposal, or patch that skill when it is a learned skill at agent level", d.Name, s.Root, s.Name)
				taken = true
				break
			}
		}
		// accept refuses a create over a row that is still there, file or not.
		if !taken && slices.Contains(c.Owned, d.Name) {
			report(RuleOrphanRow, "the name %q is still owned by the loop, but its file no longer reads as a skill; accept refuses a create over a row that is still there", d.Name)
		}
	}
	// The budget counts learned skills only (aggregate.LearnedCatalogBytes). The
	// accounting exempts exactly the learned skills the change removes: a
	// patch's or a merge's survivor, every merge source, a delete's target.
	// Their old bytes leave with the change, so they count neither toward the
	// overlap judgment nor the budget — and nothing else is exempt. A delete
	// adds no bytes at all; every other op adds its own name and description.
	// What leaves is decided once, by aggregate.BudgetChange; apply asks the same
	// question of the same value. An unset op leaves nothing.
	change := aggregate.BudgetChange{Target: d.Target}
	if opOK {
		change.Op = op
		for _, src := range d.Sources {
			change.Sources = append(change.Sources, src.Name)
		}
	}
	exempt := map[int]bool{}
	for i := range c.Live {
		if c.Live[i].Root == enum.SkillRootNusashell && change.Leaves(c.Live[i].Name) {
			exempt[i] = true
		}
	}
	total := 0
	if !triage || op == enum.SkillProposalMerge {
		total = aggregate.LearnedCatalogBytes(enum.SkillRootNusashell, d.Name, d.Description)
	}
	mine := contentWords(d.Description)
	closest, best := "", 0.0
	var closestRoot enum.SkillRoot
	for i := range c.Live {
		if exempt[i] {
			continue
		}
		s := c.Live[i]
		total += aggregate.LearnedCatalogBytes(s.Root, s.Name, s.Description)
		if sim := jaccard(mine, contentWords(s.Description)); sim >= overlapNote && sim > best {
			closest, best, closestRoot = s.Name, sim, s.Root
		}
	}
	// A delete proposes no new description, so the overlap judgment does not
	// apply to it; a merge's does, against what survives the merge.
	if op != enum.SkillProposalDelete {
		switch {
		case best >= overlapReject:
			report(RuleOverlap, "the description is the same class as the live skill %s/%s, and the learning loop does not overwrite it: give the proposal its own class, or patch that skill when it is a learned skill at agent level", closestRoot, closest)
		case closest != "":
			r.Notes = append(r.Notes, fmt.Sprintf("the description partly overlaps the live skill %q (%.0f%%); the reviewer decides whether it covers the same class", closest, best*100))
		}
	}
	switch {
	case c.Budget <= 0:
		report(RuleBudget, "no learned-skill budget is set; the owner sets it")
	case total > c.Budget:
		report(RuleBudget, "the learned skills would hold %d bytes; the budget is %d", total, c.Budget)
	}
	// The declared genre picks the body contract; an unparsed value is
	// reported by the draft rules and checked against the stricter default.
	contractGenre := aggregate.SkillGenreOrDefault(enum.SkillGenre(d.Genre))
	if _, ok := enum.ParseSkillGenre(string(contractGenre)); !ok {
		contractGenre = enum.SkillGenreProcedure
	}
	shape := aggregate.SkillProposalInput{Kind: kind, Tool: d.Cite.Tool, Name: d.Name, Description: d.Description, Body: d.Body, Reason: d.Reason, EvidenceKind: proven, EvidenceAt: citedAt(d.Cite, proven, c.Facts), TargetName: d.Target, Genre: enum.SkillGenre(d.Genre)}
	if opOK {
		shape.Op = op
	}
	if target != nil {
		shape.TargetDigest, shape.TargetLevel = target.Digest, target.Level
	}
	if triage {
		shape.Evidence = d.Cite.Skill
		for _, s := range d.Sources {
			shape.Sources = append(shape.Sources, aggregate.SkillProposalSource{Name: s.Name, Digest: s.Digest, Path: s.Path})
		}
	} else {
		switch proven {
		case enum.SkillEvidenceQuote:
			shape.Evidence = d.Cite.Quote
		case enum.SkillEvidenceCall:
			shape.Evidence = strings.TrimPrefix(d.Cite.Call, "#")
		case enum.SkillEvidenceRepeat:
			shape.Evidence = strings.Join(d.Cite.Turns, ", ")
		case enum.SkillEvidenceRewrite:
			shape.Evidence = "the owner's rewrite of this turn"
		}
	}
	for _, v := range aggregate.CheckSkillDraft(shape) {
		// A rewrite whose target never resolved reports only the missing target:
		// the shape violation it would add has the same cause.
		if rewrites && target == nil && v.Rule == aggregate.SkillRuleOpShape {
			continue
		}
		report(Rule(v.Rule), "%s", v.Message)
	}
	// A delete carries its target's description for the audit list but writes
	// no body, so the body contract does not judge it — a skill deleted for a
	// genre-contract failure must not be refused for having one.
	if op != enum.SkillProposalDelete {
		for _, v := range aggregate.CheckSkillBodyContract(d.Body, c.Files, contractGenre) {
			report(Rule(v.Rule), "%s", v.Message)
		}
	}
	for _, v := range aggregate.CheckSkillFileEvidence(c.Files, c.PreviousFiles) {
		report(Rule(v.Rule), "%s", v.Message)
	}
	// A file's citation is proven against the same facts the skill-level
	// evidence is: the shape check above says a citation exists and fits its
	// class, this says it is real.
	for _, f := range aggregate.SkillFilesRequiringEvidence(c.Files, c.PreviousFiles) {
		if f.Evidence == nil {
			continue
		}
		cite := Citation{Kind: f.Evidence.Kind, Quote: f.Evidence.Quote, Call: f.Evidence.Call, Tool: f.Evidence.Tool, Turns: f.Evidence.Turns}
		if _, problem := AdmissionProveEvidence(cite, c.Facts); problem != "" {
			report(RuleFileEvidence, "%s: %s", f.Path, problem)
		} else if problem := builderScriptEvidence(f, cite, c.Facts); problem != "" {
			report(RuleFileEvidence, "%s: %s", f.Path, problem)
		}
	}
	for _, v := range AdmissionScan(d.Name, d.Description, d.Body, d.Reason) {
		r.Violations = append(r.Violations, v)
	}
	if len(r.Violations) == 0 {
		r.admitted, r.shape = true, shape
	}
	return r
}

// Proposal builds the domain proposal one admitted validation carries. The
// admitted flag cannot be set from outside a successful Validate, so forgetting
// to validate cannot produce a proposal — the value it needs does not exist.
func (r Result) Proposal(id string, now time.Time) (*aggregate.SkillProposal, error) {
	if !r.admitted {
		return nil, errors.New("a skill proposal rests on a validation that admitted the draft")
	}
	return aggregate.NewSkillProposal(id, r.shape, now)
}

// builderScriptEvidence is the extra proof a builder room's scripts/ file
// owes (#485): once the citation itself is proven, it must name an exec
// call whose recorded output closes with a passing run and whose command
// names the script's file. Review rooms and every other file kind keep the
// ordinary proof.
func builderScriptEvidence(f valueobject.SkillFile, cite Citation, facts Facts) string {
	if !facts.Builder || !strings.HasPrefix(f.Path, "scripts/") {
		return ""
	}
	if cite.Kind != string(enum.SkillEvidenceCall) || cite.Tool != "exec" {
		return "a script rests on the exec run that passed; cite that call"
	}
	for _, tc := range facts.Calls {
		if tc.ID() != strings.TrimPrefix(cite.Call, "#") {
			continue
		}
		if !dservice.ExecPassed(tc.Output()) {
			return "the cited run did not end with exit 0; run the script until it passes and cite that call"
		}
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal([]byte(tc.Input()), &in)
		if base := path.Base(f.Path); !strings.Contains(in.Command, base) {
			return fmt.Sprintf("the cited run's command does not name %s; run the script by its file name and cite that call", base)
		}
		return ""
	}
	return ""
}

// proveEvidence checks the citation against the facts and returns the evidence
// kind they prove, or the reason they do not.
func proveEvidence(cite Citation, f Facts) (enum.SkillEvidenceKind, string) {
	kind, ok := enum.ParseSkillEvidenceKind(cite.Kind)
	if !ok {
		return "", "the evidence kind is not quote, rewrite, repeat, or call"
	}
	switch kind {
	case enum.SkillEvidenceQuote:
		if len(aggregate.SkillWords(cite.Quote)) == 0 {
			return "", "the citation quotes no words"
		}
		if _, ok := quoteLine(cite.Quote, f.OwnerLines); ok {
			return kind, ""
		}
		return "", "the quoted words are not an owner line of this thread"
	case enum.SkillEvidenceRewrite:
		if f.Rewrite {
			return kind, ""
		}
		return "", "no owner rewrite was captured in this turn"
	case enum.SkillEvidenceRepeat:
		if len(cite.Turns) != 2 || cite.Turns[0] == cite.Turns[1] {
			return "", "a repeat cites two distinct owner turns"
		}
		var at [2]time.Time
		for i, turn := range cite.Turns {
			found := false
			for _, l := range f.OwnerLines {
				if l.Turn == turn {
					if !l.OpensTurn {
						return "", "a cited line steered its turn instead of opening one; a repeat rests on two occasions, not two lines of one occasion"
					}
					at[i], found = l.At, true
					break
				}
			}
			if !found {
				return "", "a cited turn has no owner line in this thread"
			}
			if at[i].IsZero() {
				return "", "a cited owner turn carries no time, so its distance cannot be checked"
			}
		}
		if at[0].Before(at[1].Add(-repeatWindow)) || at[0].After(at[1].Add(repeatWindow)) {
			return "", "the cited owner turns are more than 30 days apart"
		}
		return kind, ""
	case enum.SkillEvidenceCall:
		if cite.Call == "" {
			return "", "the cited call is not one of this turn's model calls"
		}
		if cite.Tool == "" {
			return "", "the citation names no tool; name the tool the cited call used"
		}
		for _, tc := range f.Calls {
			if tc.ID() != strings.TrimPrefix(cite.Call, "#") {
				continue
			}
			switch {
			case tc.Name() != cite.Tool:
				return "", fmt.Sprintf("the cited call is a call to %q, not to the tool the citation names", tc.Name())
			case tc.Failed():
				return "", "the cited call failed; a skill rests only on a call that worked"
			case !tc.HasOutput():
				return "", "the cited call has no recorded result to rest on"
			}
			return kind, ""
		}
		return "", "the cited call is not one of this turn's model calls"
	}
	return "", fmt.Sprintf("the evidence kind %q cannot be proven", kind)
}

// quoteLine returns the owner line the quoted words appear in: one run of words
// inside a sentence of that line, as proveEvidence checks it.
func quoteLine(cite string, lines []OwnerLine) (OwnerLine, bool) {
	quote := aggregate.SkillWords(cite)
	if len(quote) == 0 {
		return OwnerLine{}, false
	}
	for _, l := range lines {
		for _, sentence := range sentenceEnd.Split(l.Text, -1) {
			line := aggregate.SkillWords(sentence)
			for i := 0; i+len(quote) <= len(line); i++ {
				if slices.Equal(line[i:i+len(quote)], quote) {
					return l, true
				}
			}
		}
	}
	return OwnerLine{}, false
}

// citedAt is when the proven evidence happened, so the owner reads it with its
// date: the owner line a quote matched, the later of a repeat's two occasions,
// the turn a rewrite belongs to, or the call itself. Zero when the facts carry no
// time for it.
func citedAt(cite Citation, kind enum.SkillEvidenceKind, f Facts) time.Time {
	switch kind {
	case enum.SkillEvidenceQuote:
		if l, ok := quoteLine(cite.Quote, f.OwnerLines); ok {
			return l.At
		}
	case enum.SkillEvidenceRepeat:
		var latest time.Time
		for _, turn := range cite.Turns {
			for _, l := range f.OwnerLines {
				if l.Turn == turn && l.At.After(latest) {
					latest = l.At
				}
			}
		}
		return latest
	case enum.SkillEvidenceRewrite:
		return f.TurnAt
	case enum.SkillEvidenceCall:
		for _, tc := range f.Calls {
			if tc.ID() == strings.TrimPrefix(cite.Call, "#") {
				return tc.CallAt()
			}
		}
	case enum.SkillEvidenceRead:
		// A read citation is proven against this pass's own read log, which
		// carries no timestamp the facts could name.
	}
	return time.Time{}
}

// validateTriage judges a merge or delete draft: the read citation must name
// the survivor or target at the digest the pass read, every source must be a
// learned agent-level skill read the same way, and the reason must name the
// quality ground the change rests on. report collects violations; nothing
// here trusts the draft's own word for what was read.
func validateTriage(c Check, d Draft, op enum.SkillProposalOp, target *LiveSkill, report func(Rule, string, ...any)) {
	if d.Cite.Kind != string(enum.SkillEvidenceRead) {
		report(RuleEvidenceCited, "a merge or delete rests on read citations, and the evidence kind is %q, not read", d.Cite.Kind)
	} else if target == nil || d.Cite.Skill != target.Name {
		report(RuleEvidenceCited, "the read citation names %q; it must name the skill the change rewrites or removes", d.Cite.Skill)
	} else if problem := readProof(c, target.Name); problem != "" {
		report(RuleEvidenceCited, "%s", problem)
	}
	seen := map[string]bool{}
	for _, s := range d.Sources {
		switch {
		case s.Name == "":
			report(RuleOpTarget, "a merge source names a learned skill")
		case op == enum.SkillProposalMerge && s.Name == d.Name:
			report(RuleOpTarget, "the merge's survivor is its target, never one of the sources it removes")
		case seen[s.Name]:
			report(RuleOpTarget, "source %q is named twice", s.Name)
		}
		seen[s.Name] = true
		var live *LiveSkill
		for i := range c.Live {
			if c.Live[i].Root == enum.SkillRootNusashell && c.Live[i].Name == s.Name {
				live = &c.Live[i]
			}
		}
		switch {
		case live == nil:
			report(RuleOpTarget, "source %q is not a learned skill this pass may remove", s.Name)
		case live.Level != enum.SkillLevelAgent:
			report(RuleOpTarget, "source %q is not at agent level; the review pass removes only what the loop itself wrote", s.Name)
		default:
			if problem := readProof(c, s.Name); problem != "" {
				report(RuleEvidenceCited, "%s: %s", s.Name, problem)
			}
		}
	}
	if !namesQualityGround(d.Reason) {
		report(RuleReason, "the reason must name the quality ground: same class as a live skill, a stale or falsified procedure, an unverifiable body, a genre-contract failure, or sprawl")
	}
}

// readProof answers why a read citation does not prove what it claims, or ""
// when it does: the skill must be live in the learned root, read in full this
// pass, and still at the digest those reads saw — the read log's record,
// never the draft's word.
func readProof(c Check, name string) string {
	var live *LiveSkill
	for i := range c.Live {
		if c.Live[i].Root == enum.SkillRootNusashell && c.Live[i].Name == name {
			live = &c.Live[i]
		}
	}
	if live == nil {
		return fmt.Sprintf("%q is not a learned skill", name)
	}
	read := c.Reads[name]
	if read == "" {
		return fmt.Sprintf("%q was not read in full this pass; read_skill it and every file it carries, then call again", name)
	}
	if live.Digest != read {
		return fmt.Sprintf("%q changed since it was read; read it again, then call again", name)
	}
	return ""
}

// skillReasonGrounds are the quality grounds a merge or delete reason may
// name, as substrings of the owner's audit text.
var skillReasonGrounds = []string{
	"same class", "same-class", "duplicate",
	"stale", "falsified", "unverifiable",
	"genre-contract", "genre contract", "sprawl",
}

func namesQualityGround(reason string) bool {
	r := strings.ToLower(reason)
	for _, g := range skillReasonGrounds {
		if strings.Contains(r, g) {
			return true
		}
	}
	return false
}

// contentWords are the words that tell two descriptions apart.
func contentWords(desc string) map[string]bool {
	set := map[string]bool{}
	for _, w := range aggregate.SkillWords(desc) {
		if !stopWords[w] {
			set[w] = true
		}
	}
	return set
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

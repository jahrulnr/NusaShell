package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ValidateDirDeps is what ValidateDir reads: the staged directory, the live
// catalog for the overlap and name checks, the learned-skill byte budget,
// and — in a builder room — the room's own history for the citable calls.
type ValidateDirDeps struct {
	Drafts  drepo.SkillDrafts
	Catalog drepo.Skills
	Budget  func() int
	// Convs reads the builder room's persisted calls for the citable list;
	// nil leaves Citable empty.
	Convs drepo.Conversation
}

// ValidateDirInput is one staged skill directory to check. Workspace is the
// thread's workspace, for the catalog view; Dir is the absolute staged skill
// directory; Kind is "tool" or "method" (empty means method); Genre is
// "procedure" or "manual" (empty means procedure).
type ValidateDirInput struct {
	Workspace string
	Dir       string
	Kind      string
	Genre     string
}

// ValidateDirResult is the answer: the draft's name, every rule it breaks,
// and the advisory notes a reviewer would read. A draft is valid when
// Violations is empty.
type ValidateDirResult struct {
	Name       string
	Violations []Violation
	Notes      []string
	// Citable lists the builder room's calls a file citation can rest on,
	// one "<call id> <tool>: <what>" entry each, oldest first. It is filled
	// only in a builder room — nil anywhere else, so the tool can tell
	// "none yet" from "not applicable".
	Citable []string
}

// ValidateDir checks a staged skill directory against the rules the
// learned-skill catalog enforces, without writing anything. It is the
// on-disk half of admission: every rule a create would be judged by except
// the evidence rules — a staged directory carries no citations; skill_manage
// proves those when the skill is submitted. The catalog comparison skips
// the workspace root (other threads cannot see those skills) and a live
// skill holding the draft's own name, which is a note rather than a
// violation: a create would be refused, but the right move is a patch or a
// merge.
func ValidateDir(ctx context.Context, deps ValidateDirDeps, in ValidateDirInput) (ValidateDirResult, error) {
	draft, err := deps.Drafts.ReadDraft(ctx, in.Dir)
	if err != nil {
		return ValidateDirResult{}, err
	}
	res := ValidateDirResult{Name: draft.Name}
	report := func(rule Rule, format string, args ...any) {
		res.Violations = append(res.Violations, Violation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}

	var kind enum.SkillKind
	switch {
	case in.Kind == "":
		kind = enum.SkillKindMethod
	case in.Kind == "preference":
		report(RuleKind, "a preference is memory, not a learned skill: write it with memory")
	default:
		if k, ok := enum.ParseSkillKind(in.Kind); ok {
			kind = k
		} else {
			report(RuleKind, "the kind is not tool or method")
		}
	}
	// The declared genre picks the body contract; an unparsed value is
	// reported by the draft rules and checked against the stricter default,
	// as Validate does.
	genre := enum.SkillGenre(in.Genre)
	contractGenre := aggregate.SkillGenreOrDefault(genre)
	if _, ok := enum.ParseSkillGenre(string(contractGenre)); !ok {
		contractGenre = enum.SkillGenreProcedure
	}

	for _, v := range aggregate.CheckSkillFileFrontmatter(draft.FrontmatterKeys) {
		report(Rule(v.Rule), "%s", v.Message)
	}
	shape := aggregate.SkillProposalInput{
		Op:          enum.SkillProposalCreate,
		Kind:        kind,
		Name:        draft.Name,
		Description: draft.Description,
		Body:        draft.Body,
		Genre:       genre,
	}
	for _, v := range aggregate.CheckSkillDraft(shape) {
		// Evidence rules do not apply to a staged directory: there is no
		// citation to judge, and skill_manage proves it at submit.
		switch v.Rule {
		case aggregate.SkillRuleEvidenceKind, aggregate.SkillRuleQuoteWords, aggregate.SkillRuleToolName:
			continue
		}
		report(Rule(v.Rule), "%s", v.Message)
	}
	for _, v := range aggregate.CheckSkillBodyContract(draft.Body, draft.Files, contractGenre) {
		report(Rule(v.Rule), "%s", v.Message)
	}
	for _, v := range aggregate.CheckSkillFiles(draft.Files) {
		report(Rule(v.Rule), "%s", v.Message)
	}
	for _, v := range AdmissionScan(draft.Name, draft.Description, draft.Body, "") {
		res.Violations = append(res.Violations, v)
	}
	fields := []aggregate.SkillContentField{
		{Label: "the name", Text: draft.Name},
		{Label: "the description", Text: draft.Description},
		{Label: "the body", Text: draft.Body},
	}
	for _, f := range draft.Files {
		fields = append(fields,
			aggregate.SkillContentField{Label: "file " + f.Path, Text: f.Path},
			aggregate.SkillContentField{Label: "file " + f.Path + " content", Text: f.Content})
	}
	for _, v := range aggregate.CheckSkillContentRisk(fields) {
		report(Rule(v.Rule), "%s", v.Message)
	}

	cat, err := deps.Catalog.List(ctx, in.Workspace)
	if err != nil {
		return ValidateDirResult{}, err
	}
	mine := contentWords(draft.Description)
	closest, best := "", 0.0
	var closestRoot string
	total := aggregate.LearnedCatalogBytes(enum.SkillRootNusashell, draft.Name, draft.Description)
	for _, s := range cat.Skills {
		if s.Source == string(enum.SkillRootWorkspace) {
			continue
		}
		if s.Name == draft.Name {
			// The draft stands in for the skill it names, so its old bytes
			// leave the total, as a patch's survivor does in Validate.
			res.Notes = append(res.Notes, fmt.Sprintf("the name %q is held by %s/%s: a create would be refused; patch or merge that skill if it is a learned agent-level skill", draft.Name, s.Source, s.Name))
			continue
		}
		total += aggregate.LearnedCatalogBytes(enum.SkillRoot(s.Source), s.Name, s.Description)
		if sim := jaccard(mine, contentWords(s.Description)); sim >= overlapNote && sim > best {
			closest, best, closestRoot = s.Name, sim, s.Source
		}
	}
	switch {
	case best >= overlapReject:
		report(RuleOverlap, "the description is the same class as the live skill %s/%s, and the learning loop does not overwrite it: give the proposal its own class, or patch that skill when it is a learned skill at agent level", closestRoot, closest)
	case closest != "":
		res.Notes = append(res.Notes, fmt.Sprintf("the description partly overlaps the live skill %q (%.0f%%); the reviewer decides whether it covers the same class", closest, best*100))
	}
	var budget int
	if deps.Budget != nil {
		budget = deps.Budget()
	}
	if budget > 0 && total > budget {
		res.Notes = append(res.Notes, fmt.Sprintf("the learned skills plus this draft would hold %d bytes; the budget is %d", total, budget))
	}
	if dservice.SkillBuilderFrom(ctx) {
		if roomID := dservice.ConversationID(ctx); roomID != "" && deps.Convs != nil {
			citable, err := citableCalls(ctx, deps.Convs, roomID)
			if err != nil {
				return ValidateDirResult{}, err
			}
			res.Citable = citable
		}
	}
	return res, nil
}

// citableWhatRunes caps one citable entry's "what" — the command, url,
// query, or path — at 100 characters, ellipsis included.
const citableWhatRunes = 100

// citableCallsNewest caps the list at the 40 newest calls, oldest first.
const citableCallsNewest = 40

var citableNewline = regexp.MustCompile(`[\r\n]+`)

// citableCalls lists the calls a builder room's file citations can rest on
// (#485): the source reads and the exec runs that passed, each as
// "<call id> <tool>: <what>". A failed call, a call with no recorded
// result, and an exec run that did not end exit 0 are absent — citing one
// would be refused.
func citableCalls(ctx context.Context, convs drepo.Conversation, roomID string) ([]string, error) {
	msgs, err := convs.LoadAt(ctx, roomID, 0, 0)
	if err != nil {
		return nil, err
	}
	var calls []entity.ToolCall
	for _, m := range msgs {
		calls = append(calls, m.ToolCalls()...)
	}
	out := []string{}
	for _, tc := range calls {
		if tc.Failed() || !tc.HasOutput() {
			continue
		}
		var field string
		switch tc.Name() {
		case "web_fetch":
			field = "url"
		case "web_search":
			field = "query"
		case "read_file":
			field = "path"
		case "exec":
			if !dservice.ExecPassed(tc.Output()) {
				continue
			}
			field = "command"
		default:
			continue
		}
		out = append(out, fmt.Sprintf("%s %s: %s", tc.ID(), tc.Name(), citableWhat(tc.Input(), field)))
	}
	if len(out) > citableCallsNewest {
		out = out[len(out)-citableCallsNewest:]
	}
	return out, nil
}

// citableWhat pulls one input field out of a call's JSON input and clips it
// for the list: newlines collapse to one space, and the text is cut at
// citableWhatRunes on a rune boundary with an ellipsis.
func citableWhat(input, field string) string {
	var in map[string]any
	if err := json.Unmarshal([]byte(input), &in); err != nil {
		return ""
	}
	what, _ := in[field].(string)
	what = strings.TrimSpace(citableNewline.ReplaceAllString(what, " "))
	if r := []rune(what); len(r) > citableWhatRunes {
		return string(r[:citableWhatRunes-1]) + "…"
	}
	return what
}

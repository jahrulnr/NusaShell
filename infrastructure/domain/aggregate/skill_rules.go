package aggregate

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// SkillRule names one invariant a learned skill draft must hold.
type SkillRule string

const (
	SkillRuleNameClass           SkillRule = "name-class"
	SkillRuleNameIncident        SkillRule = "name-incident"
	SkillRuleDescriptionLength   SkillRule = "description-length"
	SkillRuleDescriptionTrigger  SkillRule = "description-trigger"
	SkillRuleDescriptionIncident SkillRule = "description-incident"
	SkillRuleDescriptionAngle    SkillRule = "description-angle"
	SkillRuleTodo                SkillRule = "todo"
	SkillRuleBodySize            SkillRule = "body-size"
	SkillRuleBodyShape           SkillRule = "body-shape"
	SkillRuleBodyFrontmatter     SkillRule = "body-frontmatter"
	SkillRuleEvidenceKind        SkillRule = "evidence-kind"
	SkillRuleQuoteWords          SkillRule = "quote-words"
	SkillRuleOpShape             SkillRule = "op-shape"
	SkillRuleToolName            SkillRule = "tool-name"
	SkillRuleProcedureSteps      SkillRule = "procedure-steps"
	SkillRuleProcedureVerify     SkillRule = "procedure-verify"
	SkillRuleProcedureConcrete   SkillRule = "procedure-concrete"
	SkillRuleProcedureFiller     SkillRule = "procedure-filler"
	SkillRuleProcedureNegative   SkillRule = "procedure-negative"
	SkillRuleProcedureSprawl     SkillRule = "procedure-sprawl"
	SkillRuleProcedureLog        SkillRule = "procedure-log"
	SkillRuleFileFrontmatter     SkillRule = "file-frontmatter"
)

// SkillRuleViolation is one rule a draft breaks, with the reason an owner reads.
type SkillRuleViolation struct {
	Rule    SkillRule
	Message string
}

// Limits of a learned skill.
const (
	SkillNameMax        = 64
	SkillDescriptionMax = 280
	SkillBodyMax        = 100 << 10
)

var (
	classLevelName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	isoDate        = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	ticketRef      = regexp.MustCompile(`\b[A-Z][A-Z0-9]+-\d+\b|#\d+\b`)
	errorCodeName  = regexp.MustCompile(`(^|-)(exit|errno|err|status|code)-\d+(-|$)`)
	useWhen        = regexp.MustCompile(`(?i)\buse when\b`)
	headingLine    = regexp.MustCompile(`(?m)^#{2,3} `)
	numberedStep   = regexp.MustCompile(`(?m)^\d+[.)] `)

	stepsHeading   = regexp.MustCompile(`(?im)^## +steps *$`)
	verifyHeading  = regexp.MustCompile(`(?im)^## +verify *$`)
	anyH2          = regexp.MustCompile(`(?m)^## `)
	concreteSpan   = regexp.MustCompile("`[^`\n]+`")
	fillerWords    = regexp.MustCompile(`(?i)\b(powerful|comprehensive|robust|seamless(ly)?|cutting-edge|state-of-the-art|be thorough|make sure to)\b|\bIMPORTANT\b`)
	negativeLine   = regexp.MustCompile(`(?im)^\s*(?:[-*]|\d+[.)])?\s*(never|don't|do not)\b`)
	changeNoteLine = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(update|updated|note|edit|edited|changelog)\s*:`)
)

// Limits of a learned procedure's body. A skill every run reads in full stays
// short; a body past these is a manual, not a procedure.
const (
	SkillProcedureMaxBytes = 12 << 10
	SkillProcedureMaxLines = 250
	// SkillProcedureMaxNegatives is how many "never"/"don't" lines a body may
	// hold before it reads as a list of refusals instead of a method.
	SkillProcedureMaxNegatives = 2
)

// SkillQuoteMinWords is how many words a quoted owner line must carry to count as evidence.
const SkillQuoteMinWords = 3

// SkillFileFrontmatterKeys are the keys a skill file's frontmatter may
// declare. The set is skill-creator's quick_validate.py's, so a hand-written
// skill and a learned one answer to one rule; a key outside it is one this
// build drops on read, which makes it a key nobody honours.
var SkillFileFrontmatterKeys = []string{"allowed-tools", "description", "license", "metadata", "name"}

// CheckSkillFileFrontmatter returns the rule a file's frontmatter keys break: a
// key outside SkillFileFrontmatterKeys. It reads the key list, not the
// document, so the repository's parser stays the only place YAML is decoded.
func CheckSkillFileFrontmatter(keys []string) []SkillRuleViolation {
	allowed := make(map[string]bool, len(SkillFileFrontmatterKeys))
	for _, k := range SkillFileFrontmatterKeys {
		allowed[k] = true
	}
	var foreign []string
	for _, k := range keys {
		if !allowed[k] {
			foreign = append(foreign, k)
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	sort.Strings(foreign)
	return []SkillRuleViolation{{
		Rule:    SkillRuleFileFrontmatter,
		Message: fmt.Sprintf("the skill file's frontmatter declares %s; a skill file may declare only %s", strings.Join(foreign, ", "), strings.Join(SkillFileFrontmatterKeys, ", ")),
	}}
}

// LearnedCatalogBytes is what one catalog row adds to the learned-skill byte
// budget: its name and its description when the row is a learned skill (the
// nusashell root), and nothing otherwise. The owner's own, global, workspace,
// builtin, and plugin skills are shown on the Skills page but are not budgeted.
// Validation, apply, the Skills page, and the review prompt all count with it,
// so the remaining bytes the page shows are the ones the validator enforces. A
// draft counts as a learned skill: pass enum.SkillRootNusashell for it.
func LearnedCatalogBytes(root enum.SkillRoot, name, description string) int {
	if root != enum.SkillRootNusashell {
		return 0
	}
	return len(name) + len(description)
}

// SkillCreateReserve is the most bytes one new learned skill can add to the
// learned-skill budget when its name and description use every character the
// draft rules allow in ASCII. A build is started only when this much is free,
// because its skill's real size is not known until it is written.
const SkillCreateReserve = SkillNameMax + SkillDescriptionMax

// LearnedLibraryHasRoom reports whether a new learned skill of any allowed
// size fits beside the used bytes. A budget of zero or less has no room.
func LearnedLibraryHasRoom(used, budget int) bool {
	return budget > 0 && used+SkillCreateReserve <= budget
}

// BudgetChange names the learned skills a change takes out of the learned
// budget with it: the target a patch, merge, or delete rewrites or removes, the
// sources a merge removes, and a create's own leftover — the file an interrupted
// create left under the name it now writes, counted once as the incoming
// skill's bytes. Validation and apply both decide what leaves through this one
// value, so the bytes a change adds are the same whichever side counts them.
type BudgetChange struct {
	Op       enum.SkillProposalOp
	Target   string
	Sources  []string
	Leftover string
}

// Leaves reports whether the learned skill named name leaves the budget with
// the change. The caller passes only learned (nusashell) rows.
func (c BudgetChange) Leaves(name string) bool {
	switch c.Op {
	case enum.SkillProposalPatch, enum.SkillProposalDelete:
		return c.Target != "" && name == c.Target
	case enum.SkillProposalMerge:
		if c.Target != "" && name == c.Target {
			return true
		}
		for _, s := range c.Sources {
			if s != "" && s == name {
				return true
			}
		}
		return false
	case enum.SkillProposalCreate:
		return c.Leftover != "" && name == c.Leftover
	}
	return false
}

var (
	todoLine           = regexp.MustCompile(`^[ ]{0,3}\[TODO:[^\n]*\][ \t]*$`)
	fenceLine          = regexp.MustCompile("^[ \t]*(?:(?:[-+*]|[0-9]+[.)])[ \t]+)?(`{3,}|~{3,})(.*)$")
	frontmatterKeyLine = regexp.MustCompile(`^([A-Za-z0-9_-]+)[ \t]*:`)
)

// skillTodoLine returns the first unfinished placeholder line outside a code
// fence, trimmed, or "" when the body leaves none. A placeholder shown inside a
// fence is an example, not the skill's own text; skill-creator's quick_validate
// excludes fenced lines the same way, so a learned skill and a hand-written one
// answer to one rule.
func skillTodoLine(body string) string {
	fence := ""
	for line := range strings.SplitSeq(body, "\n") {
		if m := fenceLine.FindStringSubmatch(line); m != nil {
			switch {
			case fence == "":
				fence = m[1]
			case strings.HasPrefix(m[1], fence[:1]) && len(m[1]) >= len(fence) && strings.TrimSpace(m[2]) == "":
				fence = ""
			}
			continue
		}
		if fence == "" && todoLine.MatchString(line) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// bodyFrontmatterKeys returns the keys a body declares in its own frontmatter
// block, or nil. The writer renders the file's frontmatter from the name and
// the description, so a block in the body carries keys nothing writes and no
// reader reads. A thematic break (`---`) with no key line under it is Markdown,
// not frontmatter, and passes; an unclosed block is not frontmatter either.
func bodyFrontmatterKeys(body string) []string {
	lines := strings.Split(body, "\n")
	i := 0
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			break
		}
	}
	if i >= len(lines) || strings.TrimRight(lines[i], " \t\r") != "---" {
		return nil
	}
	var keys []string
	for j := i + 1; j < len(lines); j++ {
		line := strings.TrimRight(lines[j], " \t\r")
		if line == "---" {
			return keys
		}
		if m := frontmatterKeyLine.FindStringSubmatch(line); m != nil {
			keys = append(keys, m[1])
		}
	}
	return nil
}

// SkillWords splits text into lowercase words: runs of letters, digits, and their
// combining marks. It is the one definition of a word for quotes and descriptions.
func SkillWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

// HasDateOrTicket reports whether text carries an absolute date, a ticket key
// such as AB-1234, or an issue reference such as #1234. Lowercase words with
// digits, such as sha-256 or node-22, are version names and do not count.
func HasDateOrTicket(text string) bool {
	return isoDate.MatchString(text) || ticketRef.MatchString(text)
}

// CheckSkillDraft returns every rule the draft breaks, so the owner sees all of
// them at once. The description is plain text — no angle brackets and no
// unfinished TODO placeholder — and the body opens no frontmatter block of its
// own and leaves no TODO line outside a code fence. A rule that needs a value
// the draft does not supply, such as the kind, op, or evidence kind when it
// does not parse, is skipped; the caller reports that value itself.
func CheckSkillDraft(in SkillProposalInput) []SkillRuleViolation {
	var out []SkillRuleViolation
	add := func(rule SkillRule, format string, args ...any) {
		out = append(out, SkillRuleViolation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	op, opParsed := enum.ParseSkillProposalOp(string(in.Op))
	// A delete writes no new skill content: its name still has to be a valid
	// class-level name, but the description, body, and genre it carries are
	// the removed skill's own record, not a draft the content rules judge.
	contentDraft := !opParsed || op != enum.SkillProposalDelete
	if len(in.Name) > SkillNameMax || !classLevelName.MatchString(in.Name) {
		add(SkillRuleNameClass, "the name is not class level: lowercase words joined by hyphens, at most %d characters", SkillNameMax)
	}
	if HasDateOrTicket(in.Name) || errorCodeName.MatchString(in.Name) {
		add(SkillRuleNameIncident, "the name carries a date, a ticket number, or an error code: a name is a class, not one incident")
	}
	if contentDraft {
		if n := utf8.RuneCountInString(in.Description); n > SkillDescriptionMax {
			add(SkillRuleDescriptionLength, "the description has %d characters; at most %d", n, SkillDescriptionMax)
		}
		if !useWhen.MatchString(in.Description) {
			add(SkillRuleDescriptionTrigger, `the description names no trigger: say when to use the skill with "use when"`)
		}
		if HasDateOrTicket(in.Description) {
			add(SkillRuleDescriptionIncident, "the description carries a date or a ticket number: a skill is a class, not one incident")
		}
		if strings.ContainsAny(in.Description, "<>") {
			add(SkillRuleDescriptionAngle, "the description carries an angle bracket: write it as plain text, with no < or >")
		}
		if strings.HasPrefix(strings.TrimSpace(in.Description), "[TODO:") {
			add(SkillRuleTodo, "the description is an unfinished TODO placeholder: write what the skill does, or drop the draft")
		}
		if len(in.Body) > SkillBodyMax {
			add(SkillRuleBodySize, "the body is %d bytes; at most %d", len(in.Body), SkillBodyMax)
		}
		if genre := SkillGenreOrDefault(in.Genre); genre != enum.SkillGenreProcedure && genre != enum.SkillGenreManual {
			add(SkillRuleGenre, "the genre is not procedure or manual")
		}
		switch SkillGenreOrDefault(in.Genre) {
		case enum.SkillGenreManual:
			if len(anyH2.FindAllString(in.Body, -1)) < 1 {
				add(SkillRuleBodyShape, "the body needs at least one ## section")
			}
		default:
			if len(headingLine.FindAllString(in.Body, -1)) < 2 && len(numberedStep.FindAllString(in.Body, -1)) < 2 {
				add(SkillRuleBodyShape, "the body needs two sections or two numbered steps")
			}
		}
		if line := skillTodoLine(in.Body); line != "" {
			add(SkillRuleTodo, "the body leaves an unfinished placeholder %q: a procedure that ships a TODO teaches nothing", line)
		}
		if keys := bodyFrontmatterKeys(in.Body); len(keys) > 0 {
			add(SkillRuleBodyFrontmatter, "the body opens its own frontmatter (%s): the writer renders the file's frontmatter from the name and description, so a body-level key is read by nobody", strings.Join(keys, ", "))
		}
	}
	if opParsed {
		switch op {
		case enum.SkillProposalCreate:
			if in.TargetName != "" || in.TargetDigest != "" || in.TargetLevel != "" {
				add(SkillRuleOpShape, "a create names no target")
			}
			if len(in.Sources) > 0 {
				add(SkillRuleOpShape, "a create names no sources")
			}
		case enum.SkillProposalPatch:
			switch {
			case in.TargetName == "" || in.TargetDigest == "":
				add(SkillRuleOpShape, "a patch names the skill it rewrites and that skill's digest")
			case in.Name != in.TargetName:
				add(SkillRuleOpShape, "a patch rewrites the skill it names, and its name is not its target's")
			case in.TargetLevel != enum.SkillLevelAgent:
				add(SkillRuleOpShape, "a patch may rewrite only an agent-level skill, and this target is not one")
			}
			if len(in.Sources) > 0 {
				add(SkillRuleOpShape, "a patch names no sources")
			}
		case enum.SkillProposalMerge:
			// The survivor is the target: the proposal's name, the skill the
			// merged content overwrites, read against its manifest digest at
			// agent level. Every other source is removed; at least one must
			// be, or the merge is a patch.
			switch {
			case in.TargetName == "" || in.TargetDigest == "":
				add(SkillRuleOpShape, "a merge names its survivor and that skill's digest")
			case in.Name != in.TargetName:
				add(SkillRuleOpShape, "a merge keeps the broadest source's name, and its name is not its survivor's")
			case in.TargetLevel != enum.SkillLevelAgent:
				add(SkillRuleOpShape, "a merge may rewrite only agent-level skills, and its survivor is not one")
			case len(in.Sources) == 0:
				add(SkillRuleOpShape, "a merge removes at least one other source; with none it is a patch")
			}
			seen := map[string]bool{}
			for _, s := range in.Sources {
				switch {
				case s.Name == "" || s.Digest == "":
					add(SkillRuleOpShape, "a merge source names the skill and the digest it was read at")
				case s.Name == in.Name:
					add(SkillRuleOpShape, "the merge's survivor is its target, never one of the sources it removes")
				case seen[s.Name]:
					add(SkillRuleOpShape, "a merge names source %q twice", s.Name)
				}
				seen[s.Name] = true
			}
		case enum.SkillProposalDelete:
			// The target is the skill itself: same name, same digest, agent
			// level, and exactly one source record carrying its pre-image.
			switch {
			case in.TargetName == "" || in.TargetDigest == "":
				add(SkillRuleOpShape, "a delete names the skill it removes and that skill's digest")
			case in.Name != in.TargetName:
				add(SkillRuleOpShape, "a delete removes the skill it names, and its name is not its target's")
			case in.TargetLevel != enum.SkillLevelAgent:
				add(SkillRuleOpShape, "a delete may remove only an agent-level skill, and this target is not one")
			case len(in.Sources) != 1 || in.Sources[0].Name != in.Name || in.Sources[0].Digest != in.TargetDigest:
				add(SkillRuleOpShape, "a delete carries exactly one source record: the skill it removes, at the digest it was read")
			}
		}
	}
	kind, kindOK := enum.ParseSkillKind(string(in.Kind))
	evidence, evidenceOK := enum.ParseSkillEvidenceKind(string(in.EvidenceKind))
	// The kind/evidence pairing governs new skill content. A merge rewrites
	// the survivor with content that passed it as a create or patch would;
	// a delete writes none, and both rest on the pass's read citations —
	// evidence kind "read" — instead of the owner's words or a call.
	if kindOK && evidenceOK && op != enum.SkillProposalMerge && op != enum.SkillProposalDelete {
		switch {
		case kind == enum.SkillKindTool && evidence != enum.SkillEvidenceCall:
			add(SkillRuleEvidenceKind, "a tool skill must rest on a call that worked, not on %s", evidence)
		case kind == enum.SkillKindMethod && evidence == enum.SkillEvidenceCall:
			add(SkillRuleEvidenceKind, "a method has no call to prove: it rests on the owner's words, a rewrite, or two owner turns")
		}
	}
	if evidenceOK && strings.TrimSpace(in.Evidence) == "" {
		add(SkillRuleEvidenceKind, "a skill proposal cites its evidence")
	} else if evidenceOK && evidence == enum.SkillEvidenceQuote {
		// A blank citation is only the missing-evidence violation above, not also a short quote.
		if n := len(SkillWords(in.Evidence)); n < SkillQuoteMinWords {
			add(SkillRuleQuoteWords, "a quote needs at least %d words to be evidence; this one has %d", SkillQuoteMinWords, n)
		}
	}
	if kindOK && kind == enum.SkillKindTool && strings.TrimSpace(in.Tool) == "" {
		add(SkillRuleToolName, "a tool skill names the tool it is about")
	}
	return out
}

// CheckSkillProcedure returns every way a learned skill's body falls short of
// a procedure: the method for one class of task, written so the next run
// starts from what worked. It needs a "## Steps" section of at least two
// numbered steps that name something concrete in backticks — a command, a
// path, a tool — and a "## Verify" section saying how the result is checked.
// It refuses filler words, a list of refusals, sprawl, and — outside the one
// "## Verified" provenance section — dates, tickets, and change notes that
// make the body read as an incident log. A rule with no method attached is a
// memory, and these rules are what tell the two apart. The manual genre's
// contract is CheckSkillManual; both share checkSkillShared.
//
// It is the learned proposal's admission bar, not a rule of every skill
// file: the owner's own edits answer to CheckSkillDraft only, and a stored
// proposal is hydrated without it.
func CheckSkillProcedure(body string) []SkillRuleViolation {
	var out []SkillRuleViolation
	add := func(rule SkillRule, format string, args ...any) {
		out = append(out, SkillRuleViolation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	steps := ""
	loc := stepsHeading.FindStringIndex(body)
	if loc != nil {
		steps = body[loc[1]:]
		if next := anyH2.FindStringIndex(steps); next != nil {
			steps = steps[:next[0]]
		}
	}
	switch {
	case loc == nil:
		add(SkillRuleProcedureSteps, `the body has no "## Steps" section: a skill is ordered steps, not a rule to remember`)
	case len(numberedStep.FindAllString(steps, -1)) < 2:
		add(SkillRuleProcedureSteps, `the "## Steps" section needs at least two numbered steps`)
	}
	if loc != nil && !concreteSpan.MatchString(steps) {
		add(SkillRuleProcedureConcrete, "the steps name nothing concrete: put the exact command, path, or tool in backticks")
	}
	verify := skillSectionContent(body, verifyHeading)
	if strings.TrimSpace(verify) == "" {
		add(SkillRuleProcedureVerify, `the body has no "## Verify" section saying how the result is checked`)
	}
	if n := len(negativeLine.FindAllString(body, -1)); n > SkillProcedureMaxNegatives {
		add(SkillRuleProcedureNegative, "the body has %d never/don't lines: state the behavior to produce instead", n)
	}
	if lines := strings.Count(body, "\n") + 1; len(body) > SkillProcedureMaxBytes || lines > SkillProcedureMaxLines {
		add(SkillRuleProcedureSprawl, "the body is %d bytes over %d lines; a procedure stays under %d bytes and %d lines", len(body), lines, SkillProcedureMaxBytes, SkillProcedureMaxLines)
	}
	return append(out, checkSkillShared(body, false)...)
}

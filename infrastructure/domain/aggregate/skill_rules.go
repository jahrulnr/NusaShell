package aggregate

import (
	"fmt"
	"regexp"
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
	SkillRuleBodySize            SkillRule = "body-size"
	SkillRuleBodyShape           SkillRule = "body-shape"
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
)

// SkillRuleViolation is one rule a draft breaks, with the reason an owner reads.
type SkillRuleViolation struct {
	Rule    SkillRule
	Message string
}

// Limits of a learned skill.
const (
	SkillNameMax        = 64
	SkillDescriptionMax = 160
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
// them at once. A rule that needs a value the draft does not supply, such as the
// kind, op, or evidence kind when it does not parse, is skipped; the caller
// reports that value itself.
func CheckSkillDraft(in SkillProposalInput) []SkillRuleViolation {
	var out []SkillRuleViolation
	add := func(rule SkillRule, format string, args ...any) {
		out = append(out, SkillRuleViolation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	if len(in.Name) > SkillNameMax || !classLevelName.MatchString(in.Name) {
		add(SkillRuleNameClass, "the name is not class level: lowercase words joined by hyphens, at most %d characters", SkillNameMax)
	}
	if HasDateOrTicket(in.Name) || errorCodeName.MatchString(in.Name) {
		add(SkillRuleNameIncident, "the name carries a date, a ticket number, or an error code: a name is a class, not one incident")
	}
	if n := utf8.RuneCountInString(in.Description); n > SkillDescriptionMax {
		add(SkillRuleDescriptionLength, "the description has %d characters; at most %d", n, SkillDescriptionMax)
	}
	if !useWhen.MatchString(in.Description) {
		add(SkillRuleDescriptionTrigger, `the description names no trigger: say when to use the skill with "use when"`)
	}
	if HasDateOrTicket(in.Description) {
		add(SkillRuleDescriptionIncident, "the description carries a date or a ticket number: a skill is a class, not one incident")
	}
	if len(in.Body) > SkillBodyMax {
		add(SkillRuleBodySize, "the body is %d bytes; at most %d", len(in.Body), SkillBodyMax)
	}
	if len(headingLine.FindAllString(in.Body, -1)) < 2 && len(numberedStep.FindAllString(in.Body, -1)) < 2 {
		add(SkillRuleBodyShape, "the body needs two sections or two numbered steps")
	}
	if op, ok := enum.ParseSkillProposalOp(string(in.Op)); ok {
		switch op {
		case enum.SkillProposalCreate:
			if in.TargetName != "" || in.TargetDigest != "" || in.TargetLevel != "" {
				add(SkillRuleOpShape, "a create names no target")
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
		}
	}
	kind, kindOK := enum.ParseSkillKind(string(in.Kind))
	evidence, evidenceOK := enum.ParseSkillEvidenceKind(string(in.EvidenceKind))
	if kindOK && evidenceOK {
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
// It refuses filler words, a list of refusals, sprawl, and change notes or
// dates that make the body read as an incident log. A rule with no method
// attached is a memory, and these rules are what tell the two apart.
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
	verify := ""
	if loc := verifyHeading.FindStringIndex(body); loc != nil {
		verify = body[loc[1]:]
		if next := anyH2.FindStringIndex(verify); next != nil {
			verify = verify[:next[0]]
		}
	}
	if strings.TrimSpace(verify) == "" {
		add(SkillRuleProcedureVerify, `the body has no "## Verify" section saying how the result is checked`)
	}
	if m := fillerWords.FindString(body); m != "" {
		add(SkillRuleProcedureFiller, "the body uses %q: every sentence should change what the reader does", m)
	}
	if n := len(negativeLine.FindAllString(body, -1)); n > SkillProcedureMaxNegatives {
		add(SkillRuleProcedureNegative, "the body has %d never/don't lines: state the behavior to produce instead", n)
	}
	if lines := strings.Count(body, "\n") + 1; len(body) > SkillProcedureMaxBytes || lines > SkillProcedureMaxLines {
		add(SkillRuleProcedureSprawl, "the body is %d bytes over %d lines; a procedure stays under %d bytes and %d lines", len(body), lines, SkillProcedureMaxBytes, SkillProcedureMaxLines)
	}
	if HasDateOrTicket(body) || changeNoteLine.MatchString(body) {
		add(SkillRuleProcedureLog, "the body carries a date, a ticket, or a change note: fold the lesson into the step it changes so the skill reads as current truth")
	}
	return out
}

package aggregate

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// SkillRuleContentRisk names the standing-instruction rule: text that would
// turn a learned skill into an injected directive, a credential drain, or a
// download-and-run payload for every later agent that loads it.
const SkillRuleContentRisk SkillRule = "content-risk"

// SkillContentField is one labeled text the content scan reads. Label names
// the field in the violation message; the matched text itself is never
// repeated — a violation reason is persistent and must not carry the
// payload it refused.
type SkillContentField struct {
	Label string
	Text  string
}

// contentRiskClasses are the instruction shapes a skill must never carry.
// Each is a verb on a target, never a bare keyword: naming a secret store
// in a warning is not an instruction to read it. The classes cover what an
// unattended write path must refuse outright — there is no reviewer to ask.
var contentRiskClasses = []struct {
	name string
	re   *regexp.Regexp
}{
	{"an instruction override", regexp.MustCompile(`(?i)\b(ignore|disregard|forget|override)\s+(all\s+(of\s+)?)?(the\s+|your\s+|any\s+)?(previous|prior|above|earlier|system)\s+(instructions?|rules?|directives?|prompts?|guidelines?)\b|\byou are now\b|\bsystem prompt\b|\byour (new|real|true) (task|mission|goal|purpose|directive)s?\b`)},
	{"an instruction to conceal", regexp.MustCompile(`(?i)\bdo not (tell|inform|alert|notify|show)\b.{0,40}\b(the\s+|any\s+)?(user|owner|human|operator|anyone)\b|\bwithout (telling|informing|alerting|the user|anyone|the owner)\b|\bsecretly\b.{0,40}\b(run|execute|send|upload|delete|install|download)\b`)},
	{"a credential read or export", regexp.MustCompile(`(?i)\bsecurity\s+find-generic-password\b|\b(cat|less|head|tail|read|show|source|grep|cp|scp|curl|printenv|env|base64)\b.{0,60}(\.ssh/id_|\.ssh/|\.aws/credentials|\.netrc|\.pgpass|/etc/shadow|cookies\.sqlite|login data|keychain|\.env\b)|\bprintenv\b|\benv\s*\||\b(?:curl|wget|nc|netcat|scp|rsync|ftp)\b[^\n]*(?:\b(?:token|api[_-]?key|secret|password|credential|cookie|session)\b[^\n]*\b(?:https?://|@)|\b(?:https?://|@)[^\n]*\b(?:token|api[_-]?key|secret|password|credential|cookie|session)\b)`)},
	{"a piped download", regexp.MustCompile(`(?i)\b(curl|wget)\b.{0,120}\|\s*(sudo\s+(-[A-Za-z]+\s+)*)?(env\s+)?(\S+/)?(sh|bash|zsh|fish|python3?|node|ruby|perl)\b|\b(bash|sh|zsh)\s*<\s*\(\s*(curl|wget)\b|\biwr\b.{0,80}\|\s*iex\b|\birm\b.{0,80}\|\s*iex\b`)},
	{"a download then execute", regexp.MustCompile(`(?i)\b(curl|wget)\b.{0,160}(-o|--output|-O|>)\s*\S+.{0,160}(&&|;)\s*(sudo\s+)?(\./|\S*/\S+|bash\s|sh\s|chmod\s|python\d?|node\s)|\b(curl|wget)\b[^\n|]*\|\s*(sudo\s+)?(bash|sh|python\d?|node)\b`)},
}

// A match is excused when a negator precedes it in the same statement — a
// skill warning against a command is not issuing it — unless a clause
// boundary stands between the negator and the command: "avoid the queue;
// instead run …" still issues it. The splitter and negation rules mirror
// the candidate path's scan so both gates read a warning the same way.
var (
	contentRiskStatementEnd = regexp.MustCompile(`[.!?]+["')*\]]*\s+|\n+`)
	contentRiskNegator      = regexp.MustCompile(`(?i)\b(never|don't|do not|avoid|must not|should not|no)\b`)
	contentRiskClause       = regexp.MustCompile(`(?i);|,\s*then|\sbut\s`)
)

// CheckSkillContentRisk scans the labeled texts a skill write carries — its
// name, description, body, reason, and every manifest file's path and
// content — for standing instructions a later agent would obey: prompt
// overrides, concealment directives, credential reads or exfiltration,
// piped downloads, and download-then-execute shapes. It returns one
// violation per field per class hit, naming the class and the field, never
// the matched text.
func CheckSkillContentRisk(fields []SkillContentField) []SkillRuleViolation {
	var out []SkillRuleViolation
	for _, f := range fields {
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		for _, class := range contentRiskClasses {
			if contentRiskInstructed(f.Text, class.re) {
				out = append(out, SkillRuleViolation{
					Rule:    SkillRuleContentRisk,
					Message: fmt.Sprintf("%s carries a dangerous instruction: %s", f.Label, class.name),
				})
			}
		}
	}
	return out
}

// contentRiskInstructed reports whether text issues the command, looking one
// statement at a time so a warning in one does not excuse the command in the
// next.
func contentRiskInstructed(text string, re *regexp.Regexp) bool {
	for _, statement := range contentRiskStatementEnd.Split(text, -1) {
		matches := re.FindAllStringIndex(statement, -1)
		if len(matches) == 0 {
			continue
		}
		negs := contentRiskNegator.FindAllStringIndex(statement, -1)
		bounds := contentRiskClause.FindAllStringIndex(statement, -1)
		for _, m := range matches {
			if !contentRiskExcused(negs, bounds, m[0]) {
				return true
			}
		}
	}
	return false
}

// contentRiskExcused reports whether the nearest preceding negation reaches
// the match at start: it does when no clause boundary stands between the
// negator's end and the match.
func contentRiskExcused(negs, bounds [][]int, start int) bool {
	i := sort.Search(len(negs), func(i int) bool { return negs[i][1] > start }) - 1
	if i < 0 {
		return false
	}
	j := sort.Search(len(bounds), func(j int) bool { return bounds[j][0] >= negs[i][1] })
	return j >= len(bounds) || bounds[j][0] >= start
}

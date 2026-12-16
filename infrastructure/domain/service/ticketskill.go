package service

import (
	"regexp"
	"slices"
	"strings"
)

// ticketSkillName is the kebab-case shape a skill name must have to be
// stamped from a ticket's Relevant skills section.
var ticketSkillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// TicketRelevantSkills parses the "## Relevant skills" section of a ticket
// body: from that heading to the next "## " heading or the end of the
// body. Each "- " bullet contributes its first backticked token that is a
// valid kebab-case skill name; names dedupe keeping first occurrence. A
// body with no such section returns nil.
func TicketRelevantSkills(body string) []string {
	const heading = "## Relevant skills"
	lines := strings.Split(body, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == heading {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil
	}
	var out []string
	for _, line := range lines[start:] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			break
		}
		if !strings.HasPrefix(trimmed, "- ") {
			continue
		}
		for _, token := range backtickTokens(trimmed) {
			if ticketSkillName.MatchString(token) && !slices.Contains(out, token) {
				out = append(out, token)
				break
			}
		}
	}
	return out
}

// backtickTokens yields the text between each pair of backticks in s, in
// order; an unclosed trailing backtick yields nothing.
func backtickTokens(s string) []string {
	var out []string
	for {
		open := strings.Index(s, "`")
		if open < 0 {
			return out
		}
		s = s[open+1:]
		close := strings.Index(s, "`")
		if close < 0 {
			return out
		}
		out = append(out, s[:close])
		s = s[close+1:]
	}
}

// TicketSkills resolves the skill names a ticket reference stamps, in
// order: "board" first when available reports it, then each relevant skill
// the catalog offers, in the order the ticket lists them. "board" being
// unavailable does not hide the relevant skills — they are still returned.
// A name is returned only when available reports it; nil available means
// nothing is available.
func TicketSkills(relevant []string, available func(name string) bool) []string {
	has := func(name string) bool { return available != nil && available(name) }
	var out []string
	if has("board") {
		out = append(out, "board")
	}
	for _, name := range relevant {
		if has(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

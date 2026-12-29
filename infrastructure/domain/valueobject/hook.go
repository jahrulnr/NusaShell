package valueobject

import (
	"regexp"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Hook timeouts (ADR-0023 §4): a command gets 60 seconds unless the owner
// set another, and never more than ten minutes. A command past its timeout
// has its whole process tree ended.
const (
	DefaultHookTimeout    = 60 * time.Second
	MaxHookTimeoutSeconds = 600
)

// HookContextRunes bounds the context one hook may add, in characters
// (ADR-0023 §5): anything past it is cut, rune-safe.
const HookContextRunes = 10000

// HookDetailRunes bounds the detail the last-run record keeps — a failure
// cause or a block reason, never a copy of the hook's whole output.
const HookDetailRunes = 500

// HookTimeout reads one hook's timeout in seconds: absent (0 or less) means
// the default 60 seconds, and anything past the ceiling clamps to it.
func HookTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return DefaultHookTimeout
	}
	if seconds > MaxHookTimeoutSeconds {
		return MaxHookTimeoutSeconds * time.Second
	}
	return time.Duration(seconds) * time.Second
}

// HookCommand is one command handler of a hook group: the shell command and
// the timeout it runs under, who owns it, and the extra environment it runs
// with.
type HookCommand struct {
	Command string
	Timeout time.Duration
	// Source is who owns the command: "" is the owner's file, anything else
	// is the id of a plugin whose hooks the owner allowed (ADR-0023 §9).
	Source string
	// Env is the extra environment the command runs with — a plugin's
	// variables (ADR-0023 §9). A name here wins over the inherited one. The
	// map is read-only and may be shared by every command of one plugin.
	Env map[string]string
}

// HookGroup is one matcher entry of an event: the matcher as the owner wrote
// it, the pattern it compiled to, and the commands it lists. A nil Pattern
// matches every tool name.
type HookGroup struct {
	Matcher  string
	Pattern  *regexp.Regexp
	Commands []HookCommand
}

// MatchedHook is one command that will run for an event: the matcher of the
// group it came from (the key its last-run record is kept under) and the
// command itself.
type MatchedHook struct {
	Matcher string
	HookCommand
}

// HookSet is the parsed owner's hook file (ADR-0023 §1): the groups of each
// event, in file order, and the switch that turns every hook off.
type HookSet struct {
	Disabled bool
	Events   map[enum.HookEvent][]HookGroup
}

// NewHookPattern compiles one matcher (ADR-0023 §3). Missing, empty, or "*"
// matches every tool name and answers a nil pattern; anything else is a
// regular expression that must match the whole tool name, so "exec" does not
// also match "exec_session".
func NewHookPattern(matcher string) (*regexp.Regexp, error) {
	if matcher == "" || matcher == "*" {
		return nil, nil
	}
	return regexp.Compile("^(?:" + matcher + ")$")
}

// With answers this set with other's groups appended after its own, in
// other's order (ADR-0023 §9): the owner's hooks first, then plugins by id.
// Neither set is changed. A disabled receiver stays disabled and contributes
// nothing, and a set whose own Disabled is true contributes nothing.
func (s HookSet) With(other HookSet) HookSet {
	out := HookSet{Disabled: s.Disabled, Events: map[enum.HookEvent][]HookGroup{}}
	if s.Disabled {
		return out
	}
	for ev, groups := range s.Events {
		out.Events[ev] = cloneHookGroups(groups)
	}
	if other.Disabled {
		return out
	}
	for ev, groups := range other.Events {
		out.Events[ev] = append(out.Events[ev], cloneHookGroups(groups)...)
	}
	return out
}

// cloneHookGroups copies the groups and their command slices so a set built
// from With cannot change the set it came from.
func cloneHookGroups(groups []HookGroup) []HookGroup {
	out := make([]HookGroup, len(groups))
	for i, g := range groups {
		out[i] = g
		out[i].Commands = append([]HookCommand(nil), g.Commands...)
	}
	return out
}

// Match answers the commands that run for one event and tool name, in file
// order, with an identical command running once (ADR-0023 §4). Two commands
// are the same run only when the source and the command text both agree, so
// the owner's command and a plugin's identical one both run (ADR-0023 §9). A
// disabled set, an event with no groups, and a matcher that does not match
// the tool name all answer nothing. The matcher is only consulted for the
// tool events; every other event runs every group it lists.
func (s HookSet) Match(event enum.HookEvent, toolName string) []MatchedHook {
	if s.Disabled {
		return nil
	}
	groups := s.Events[event]
	if len(groups) == 0 {
		return nil
	}
	type hookIdentity struct{ source, command string }
	var out []MatchedHook
	seen := map[hookIdentity]bool{}
	for _, g := range groups {
		if event.UsesMatcher() && g.Pattern != nil && !g.Pattern.MatchString(toolName) {
			continue
		}
		for _, c := range g.Commands {
			key := hookIdentity{source: c.Source, command: c.Command}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, MatchedHook{Matcher: g.Matcher, HookCommand: c})
		}
	}
	return out
}

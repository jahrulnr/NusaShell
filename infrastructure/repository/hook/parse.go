package repohook

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ParseHooks reads one hooks.json document the way ADR-0023 §1 says: the hook
// set, the parts kept but not used, and the problem that stops every hook
// from running. A document with a problem parses to no hooks at all — there
// is no partial load.
func ParseHooks(text string) (set valueobject.HookSet, ignored []drepo.HookIgnored, problem *drepo.HookProblem) {
	set = valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return set, nil, nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return valueobject.HookSet{}, nil, newProblem("the hooks file must be a JSON object")
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &root); err != nil {
		line, column := jsonErrorPosition(text, err)
		return valueobject.HookSet{}, nil, &drepo.HookProblem{Message: "the file is not valid JSON: " + jsonErrorText(err), Line: line, Column: column}
	}
	for _, key := range sortedKeys(root) {
		switch key {
		case "hooks":
		case "disableAllHooks":
			if err := json.Unmarshal(root[key], &set.Disabled); err != nil {
				return valueobject.HookSet{}, nil, newProblem("disableAllHooks must be true or false")
			}
		case "description":
			// Claude plugins put one string description at the top of every
			// hooks.json: known metadata, not an unknown field. Anything but
			// a string is still listed as one.
			var description string
			if err := json.Unmarshal(root[key], &description); err != nil {
				ignored = append(ignored, drepo.HookIgnored{Where: key, Why: fmt.Sprintf("unknown field %q is not used", key)})
			}
		default:
			ignored = append(ignored, drepo.HookIgnored{Where: key, Why: fmt.Sprintf("unknown field %q is not used", key)})
		}
	}
	rawHooks, ok := root["hooks"]
	if !ok {
		return set, ignored, nil
	}
	var events map[string]json.RawMessage
	if err := json.Unmarshal(rawHooks, &events); err != nil {
		return valueobject.HookSet{}, nil, newProblem(`"hooks" must be an object of events`)
	}
	for _, name := range sortedKeys(events) {
		event, known := enum.ParseHookEvent(name)
		if !known {
			ignored = append(ignored, drepo.HookIgnored{Where: "hooks." + name, Why: fmt.Sprintf("event %q is not used", name)})
			continue
		}
		var groups []json.RawMessage
		if err := json.Unmarshal(events[name], &groups); err != nil {
			return valueobject.HookSet{}, nil, newProblem(fmt.Sprintf("hooks.%s must be an array of matcher groups", name))
		}
		for gi, rawGroup := range groups {
			where := fmt.Sprintf("hooks.%s[%d]", name, gi)
			group, groupIgnored, problem := parseGroup(where, rawGroup)
			ignored = append(ignored, groupIgnored...)
			if problem != nil {
				return valueobject.HookSet{}, nil, problem
			}
			set.Events[event] = append(set.Events[event], group)
		}
	}
	return set, ignored, nil
}

// parseGroup reads one matcher group: the matcher it declares and its command
// handlers. A group no command survives in is kept with none, so the owner's
// file order stays what the set was parsed from.
func parseGroup(where string, raw json.RawMessage) (valueobject.HookGroup, []drepo.HookIgnored, *drepo.HookProblem) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return valueobject.HookGroup{}, nil, newProblem(where + " must be an object")
	}
	group := valueobject.HookGroup{}
	var ignored []drepo.HookIgnored
	for _, key := range sortedKeys(fields) {
		switch key {
		case "matcher":
			if err := json.Unmarshal(fields[key], &group.Matcher); err != nil {
				return group, nil, newProblem(where + ".matcher must be a string")
			}
			pattern, err := valueobject.NewHookPattern(group.Matcher)
			if err != nil {
				return group, nil, newProblem(fmt.Sprintf("%s.matcher %q is not a valid pattern: %v", where, group.Matcher, err))
			}
			group.Pattern = pattern
		case "hooks":
			var handlers []json.RawMessage
			if err := json.Unmarshal(fields[key], &handlers); err != nil {
				return group, nil, newProblem(where + ".hooks must be an array of handlers")
			}
			for hi, rawHandler := range handlers {
				handlerWhere := fmt.Sprintf("%s.hooks[%d]", where, hi)
				cmd, ok, handlerIgnored, problem := parseHandler(handlerWhere, rawHandler)
				ignored = append(ignored, handlerIgnored...)
				if problem != nil {
					return group, nil, problem
				}
				if ok {
					group.Commands = append(group.Commands, cmd)
				}
			}
		default:
			ignored = append(ignored, drepo.HookIgnored{Where: where + "." + key, Why: fmt.Sprintf("unknown field %q is not used", key)})
		}
	}
	return group, ignored, nil
}

// parseHandler reads one handler: only a "command" handler runs; another type
// is kept and listed as not used, and a command handler with nothing in it is
// a problem. A command handler that declares args or if is listed as not used
// as well: without honouring them it would run another command, or run on
// calls its author left out (ADR-0023 §1).
func parseHandler(where string, raw json.RawMessage) (valueobject.HookCommand, bool, []drepo.HookIgnored, *drepo.HookProblem) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return valueobject.HookCommand{}, false, nil, newProblem(where + " must be an object")
	}
	var ignored []drepo.HookIgnored
	var kind string
	hasKind := false
	if rawKind, ok := fields["type"]; ok {
		if err := json.Unmarshal(rawKind, &kind); err != nil {
			return valueobject.HookCommand{}, false, nil, newProblem(where + ".type must be a string")
		}
		hasKind = true
	}
	if !hasKind {
		return valueobject.HookCommand{}, false, []drepo.HookIgnored{{Where: where, Why: "handler has no type and is not used"}}, nil
	}
	if kind != "command" {
		return valueobject.HookCommand{}, false, []drepo.HookIgnored{{Where: where + ".type", Why: fmt.Sprintf("handler type %q is not used", kind)}}, nil
	}
	cmd := valueobject.HookCommand{Timeout: valueobject.DefaultHookTimeout}
	hasCommand := false
	var argsRaw, ifRaw json.RawMessage
	for _, key := range sortedKeys(fields) {
		switch key {
		case "type":
		case "command":
			if err := json.Unmarshal(fields[key], &cmd.Command); err != nil {
				return cmd, false, nil, newProblem(where + ".command must be a string")
			}
			hasCommand = true
		case "timeout":
			var seconds int
			if err := json.Unmarshal(fields[key], &seconds); err != nil {
				return cmd, false, nil, newProblem(where + ".timeout must be a whole number of seconds")
			}
			cmd.Timeout = valueobject.HookTimeout(seconds)
		case "args":
			argsRaw = fields[key]
		case "if":
			ifRaw = fields[key]
		default:
			ignored = append(ignored, drepo.HookIgnored{Where: where + "." + key, Why: fmt.Sprintf("unknown field %q is not used", key)})
		}
	}
	if reason, why := hookHandlerUnused(where, argsRaw, ifRaw); why != "" {
		// A handler that is not used is listed once, with its one reason: its
		// other unknown fields would only repeat that it does not run
		// (ADR-0023 §1). A handler that runs keeps listing them.
		return cmd, false, []drepo.HookIgnored{{Where: reason, Why: why}}, nil
	}
	if !hasCommand || strings.TrimSpace(cmd.Command) == "" {
		return cmd, false, nil, newProblem(where + ".command is empty")
	}
	return cmd, true, ignored, nil
}

// hookHandlerUnused names the one thing that keeps a command handler from
// running (ADR-0023 §1): args when it declares a non-empty array, else if when
// it declares a non-empty string. An empty args array or an empty if adds
// nothing to the command, so that handler still runs. A handler that declares
// both is listed for its args alone.
func hookHandlerUnused(where string, argsRaw, ifRaw json.RawMessage) (string, string) {
	if hookArgsDeclared(argsRaw) {
		return where + ".args", `a handler with "args" is not used`
	}
	if hookIfDeclared(ifRaw) {
		return where + ".if", `a handler with "if" is not used`
	}
	return "", ""
}

// hookArgsDeclared reports whether a handler's args change what it runs: an
// absent, null, or empty array does not; anything else does.
func hookArgsDeclared(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var args []json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return true
	}
	return len(args) > 0
}

// hookIfDeclared reports whether a handler's if conditions it: an absent,
// null, or empty string does not; anything else does.
func hookIfDeclared(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var cond string
	if err := json.Unmarshal(raw, &cond); err != nil {
		return true
	}
	return cond != ""
}

func newProblem(message string) *drepo.HookProblem {
	return &drepo.HookProblem{Message: message}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// jsonErrorText names what is wrong with the JSON text without echoing it.
func jsonErrorText(err error) string {
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		return syntax.Error()
	}
	return err.Error()
}

// jsonErrorPosition turns a JSON syntax error into the 1-based line and column
// the owner's editor shows. Offset counts the bytes read, the offending one
// included.
func jsonErrorPosition(text string, err error) (line, column int) {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) || syntax.Offset <= 0 {
		return 0, 0
	}
	before := text[:min(int(syntax.Offset)-1, len(text))]
	return 1 + strings.Count(before, "\n"), 1 + utf8.RuneCountInString(before[strings.LastIndexByte(before, '\n')+1:])
}

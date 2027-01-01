package entity

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ToolActivityMax bounds an activity description, in runes, prefix included.
const ToolActivityMax = 120

var (
	// activityEnv strips leading VAR=value assignments off a command line: an
	// environment prefix is where a command carries a secret. A value is one
	// shell word — single-quoted, double-quoted without an escape, or bare — so
	// a quoted value is consumed whole instead of leaving its tail behind.
	activityEnv = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*=(?:'[^']*'|"[^"\\]*"|[^\s'"\\]*)\s+)+`)
	// activityAssignment matches a line that still opens with an assignment
	// after the strip: an unterminated quote, an escape, or anything else the
	// strip could not consume. Nothing safe is left to say about it.
	activityAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// activitySecretWord and activitySecretShape refuse a line that looks like
	// it carries credentials; the call then reads as its tool name.
	activitySecretWord  = regexp.MustCompile(`(?i)(passw(or)?d|secret|token|bearer|authorization|api[-_]?key|private[-_ ]key|credential|-----begin)`)
	activitySecretShape = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|gh[opsur]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|(?:AKIA|ASIA)[0-9A-Z]{16}|xox[bapors]-[A-Za-z0-9-]{10,}|eyJ[A-Za-z0-9_-]{10,}\.)`)
	// activityGenericLabel matches a label made only of words, like "Read file"
	// or "execute": it names the kind of action, not this action.
	activityGenericLabel = regexp.MustCompile(`^[\p{L} _-]+$`)
	// activityKindVerb is the verb an ACP tool kind carries when a delegated
	// call's title only names the kind of action.
	activityKindVerb = map[string]string{
		"execute": "Ran ",
		"read":    "Read ",
		"edit":    "Edited ",
		"delete":  "Deleted ",
		"move":    "Moved ",
		"search":  "Searched ",
		"fetch":   "Fetched ",
	}
	// activityNameVerb is the verb a delegated call's machine name carries
	// when the agent reported no ACP kind — the same built-ins an API call of
	// that name gets, so the two runtimes read alike.
	activityNameVerb = map[string]string{
		"read_file":   "Read ",
		"read_media":  "Read ",
		"write_file":  "Wrote ",
		"apply_patch": "Edited ",
		"edit_file":   "Edited ",
	}
)

// toolArgs is the slice of a call's input the projection reads, decoded once
// and typed. A mistyped field decodes to "", which is what the projection
// wants anyway, and a field it does not name is skipped by encoding/json
// without its value being materialized — a write_file's file body never costs
// this projection anything.
type toolArgs struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	Cmd         string `json:"cmd"`
	Path        string `json:"path"`
	FilePath    string `json:"file_path"`
	FilePathAlt string `json:"filePath"`
	AbsPath     string `json:"abs_path"`
	Pattern     string `json:"pattern"`
	Glob        string `json:"glob"`
	Query       string `json:"query"`
	URL         string `json:"url"`
	Name        string `json:"name"`
	SessionID   int    `json:"session_id"`
}

// get is one named field; "" when the key is not one the projection reads.
func (a toolArgs) get(key string) string {
	switch key {
	case "description":
		return a.Description
	case "command":
		return a.Command
	case "cmd":
		return a.Cmd
	case "path":
		return a.Path
	case "file_path":
		return a.FilePath
	case "filePath":
		return a.FilePathAlt
	case "abs_path":
		return a.AbsPath
	case "pattern":
		return a.Pattern
	case "glob":
		return a.Glob
	case "query":
		return a.Query
	case "url":
		return a.URL
	case "name":
		return a.Name
	}
	return ""
}

// pick answers the first named field that holds something, and its key.
func (a toolArgs) pick(keys ...string) (key, value string) {
	for _, k := range keys {
		if v := a.get(k); strings.TrimSpace(v) != "" {
			return k, v
		}
	}
	return "", ""
}

// Activity is the owner- and lead-facing description of what this call does:
// one bounded line with its verb, never the call's output, its stdin, or
// anything credential-shaped. It is a projection of the stored call — never
// stored, never replayed to a provider, never read by execution. A call with
// nothing safe to say reads as its tool name.
func (t ToolCall) Activity() string {
	var args toolArgs
	_ = json.Unmarshal([]byte(t.input), &args) // input that is not an object has nothing salient
	d := ""
	if t.ttype == enum.TooltypeDelegated {
		// Records written before titles were stored kept the title as the name.
		title := t.title
		if title == "" {
			title = t.name
		}
		label := activityLine("", title, false)
		// A title that names this call reads as it is; one that only names the
		// kind of action ("Read file", "read_file /x.go") defers to what the
		// call actually touched, verb included.
		if label != "" && !t.genericTitle(label) {
			return label
		}
		if salient := t.delegatedActivity(args); salient != "" {
			return salient
		}
		d = label
	} else {
		switch t.name {
		case "exec", "exec_session":
			if d = activityLine("", args.Description, false); d == "" {
				d = activityLine("Ran ", args.Command, true)
			}
		case "stop_session":
			if args.SessionID > 0 {
				d = fmt.Sprintf("Stopped session %d", args.SessionID)
			}
		case "read_file", "read_media":
			d = activityLine("Read ", args.Path, false)
		case "write_file":
			d = activityLine("Wrote ", args.Path, false)
		case "apply_patch":
			d = activityLine("Edited ", args.Path, false)
		case "search":
			_, value := args.pick("pattern", "glob", "path")
			d = activityLine("Searched ", value, false)
		case "web_search":
			d = activityLine("Searched web ", args.Query, false)
		case "web_search_media":
			d = activityLine("Searched media ", args.Query, false)
		case "web_search_products":
			d = activityLine("Searched products ", args.Query, false)
		case "web_search_places":
			d = activityLine("Searched places ", args.Query, false)
		case "web_fetch":
			d = activityLine("Fetched ", args.URL, false)
		case "read_skill":
			d = activityLine("Read skill ", args.Name, false)
		}
	}
	if d == "" {
		d = activityLine("", t.name, false)
	}
	if d == "" {
		d = "tool"
	}
	return d
}

// genericTitle reports whether a delegated title names the kind of action
// rather than this call: an all-words label of at most three words, or a label
// whose first field is the call's own name — an agent echoing its identity
// ("read_file /x.go") is not prose either.
func (t ToolCall) genericTitle(label string) bool {
	if fields := strings.Fields(label); len(fields) > 0 && strings.EqualFold(fields[0], t.name) {
		return true
	}
	return activityGenericLabel.MatchString(label) && len(strings.Fields(label)) <= 3
}

// delegatedActivity is a delegated call's salient argument with the verb its
// kind carries: the ACP kind the agent reported (or, for a record stored
// before kinds were kept, its name), else the built-in's own verb for that
// name, else the verb the matched argument implies. "" when the call has no
// argument to name.
func (t ToolCall) delegatedActivity(args toolArgs) string {
	key, value := args.pick("command", "cmd", "file_path", "path", "filePath", "abs_path", "pattern", "query", "url")
	if key == "" {
		return ""
	}
	command := key == "command" || key == "cmd"
	prefix := activityKindVerb[strings.ToLower(t.kind)]
	if prefix == "" {
		prefix = activityKindVerb[strings.ToLower(t.name)]
	}
	if prefix == "" {
		prefix = activityNameVerb[strings.ToLower(t.name)]
	}
	if prefix == "" {
		// Nothing names the action: the argument does, except a bare path,
		// which only a "read" tool calls a read.
		switch key {
		case "command", "cmd":
			prefix = "Ran "
		case "pattern", "query":
			prefix = "Searched "
		case "url":
			prefix = "Fetched "
		default:
			if strings.EqualFold(t.name, "read") {
				prefix = "Read "
			}
		}
	}
	return activityLine(prefix, value, command)
}

// activityLine is prefix + s as one display line: the first line only, control
// characters and runs of space collapsed, bounded to ToolActivityMax runes
// with "…" when anything was left out. command treats a leading environment
// prefix as unsafe — assignments are scanned before they are stripped, so a
// quoted value cannot survive half-removed, and a line the strip could not
// consume answers "". A value that is empty or looks like it carries a
// credential answers "" — the call then falls back rather than leaking it.
func activityLine(prefix, s string, command bool) string {
	line, rest, cut := strings.Cut(strings.TrimSpace(s), "\n")
	if command {
		line = strings.TrimSpace(line)
		// Where a command carries a secret is the assignment, so the scan runs
		// on the line as written — before the strip can leave a value's tail.
		if activitySecretWord.MatchString(line) || activitySecretShape.MatchString(line) {
			return ""
		}
		line = strings.TrimSpace(activityEnv.ReplaceAllString(line, ""))
		if activityAssignment.MatchString(line) {
			// An unterminated quote, an escape, a value spanning lines: the
			// strip could not consume it, so nothing safe is left to say.
			return ""
		}
	}
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, line)
	line = strings.Join(strings.Fields(line), " ")
	if line == "" || activitySecretWord.MatchString(line) || activitySecretShape.MatchString(line) {
		return ""
	}
	return activityBound(prefix+line, cut && strings.TrimSpace(rest) != "")
}

// activityBound keeps a line within ToolActivityMax runes, reserving the last
// rune for the ellipsis whenever anything was left out — the cap holds whether
// the text was cut by the bound or by a second line.
func activityBound(out string, more bool) string {
	r := []rune(out)
	if more || len(r) > ToolActivityMax {
		if len(r) > ToolActivityMax-1 {
			r = r[:ToolActivityMax-1]
		}
		return string(r) + "…"
	}
	return out
}

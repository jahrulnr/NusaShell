package system

// OpenRC init script formatting and reading, kept build-tag-free so the
// host test suite exercises the render and parse paths — the same split
// launchd_format.go makes for launchd. The adapter in openrc.go is the
// only piece that runs rc-service and rc-update.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// openrcWrittenBy marks the init scripts NusaShell writes: Register
// replaces a file only when it carries this line, and Deregister refuses
// one that does not.
const (
	openrcWrittenBy   = `# Written by "nusashell serve install", which replaces this file.`
	openrcConfDHeader = "# Put your own settings in /etc/conf.d/nusashell."
)

// openrcScript carries what the rendered init script needs beyond the
// Spec: the user the service runs as and the identity an OpenRC init
// script has to export itself, because it starts with almost no
// environment.
type openrcScript struct {
	User  string
	Home  string
	Shell string
	Log   string
}

// openrcClean rejects control characters in a value bound for the init
// script — a newline would end its line and run the rest as shell.
func openrcClean(field, value string) error {
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("openrc: %s contains a control character", field)
	}
	return nil
}

// openrcBare reports whether a value needs no quoting: letters, digits and
// the punctuation a path carries.
func openrcBare(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("_@%+=:,./-", r):
		default:
			return false
		}
	}
	return true
}

// openrcShellWord is one value as a single shell word: bare when it holds
// nothing the shell would touch, else single-quoted with every ' spelled
// '\”.
func openrcShellWord(s string) string {
	if openrcBare(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// openrcValue renders one value as a double-quoted shell word: quotes,
// backslashes, dollars and backticks inside escaped so the shell reads
// back the same text.
func openrcValue(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
	return `"` + r.Replace(s) + `"`
}

// openrcEvalValue renders one of the values supervise-daemon.sh passes
// through `eval` — command, command_user, directory and the two log
// paths. The assignment carries the value already quoted as one shell
// word, so the eval reads it back whole even with a space, a quote or a
// dollar in it. An empty value stays empty, so the `${name:+flag}` forms
// in the script skip it.
func openrcEvalValue(s string) string {
	if s == "" {
		return `""`
	}
	return openrcValue(openrcShellWord(s))
}

// openrcEvalArgs is command_args: every argument one shell word, joined
// with spaces, then carried through the assignment the same way.
func openrcEvalArgs(args []string) string {
	words := make([]string, 0, len(args))
	for _, a := range args {
		words = append(words, openrcShellWord(a))
	}
	return openrcValue(strings.Join(words, " "))
}

// renderOpenrcScript produces the service's init script: supervise-daemon
// keeps it running, the start_pre hook hands the service's own cgroup to
// the user so the commands it runs can be limited (#503), and stop_post
// removes the nested cgroups a crashed run may leave.
func renderOpenrcScript(spec Spec, v openrcScript) (string, error) {
	if !validName(spec.Name) {
		return "", errBadName(spec.Name)
	}
	if spec.Exec == "" || !filepath.IsAbs(spec.Exec) {
		return "", fmt.Errorf("openrc: Spec.Exec must be an absolute path, got %q", spec.Exec)
	}
	for _, field := range []struct{ name, value string }{
		{"Description", spec.Description},
		{"Exec", spec.Exec},
		{"WorkingDir", spec.WorkingDir},
		{"User", v.User},
		{"Home", v.Home},
		{"Shell", v.Shell},
		{"Log", v.Log},
	} {
		if err := openrcClean(field.name, field.value); err != nil {
			return "", err
		}
	}
	if v.User == "" {
		return "", fmt.Errorf("openrc: the service needs a user to run as")
	}
	if v.Log == "" {
		return "", fmt.Errorf("openrc: the service needs a log file")
	}
	for _, arg := range spec.Args {
		if err := openrcClean("Args", arg); err != nil {
			return "", err
		}
	}
	envKeys := make([]string, 0, len(spec.Env))
	for k, value := range spec.Env {
		if !openrcEnvName(k) {
			return "", fmt.Errorf("openrc: Env key %q is not a shell variable name", k)
		}
		if err := openrcClean("Env value", value); err != nil {
			return "", err
		}
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	core := WorkloadCoreCgroup
	lines := []string{
		"#!/sbin/openrc-run",
		openrcWrittenBy,
		openrcConfDHeader,
		"",
		"name=" + openrcValue(spec.Description),
		"description=" + openrcValue(spec.Description),
		"supervisor=supervise-daemon",
		"command=" + openrcEvalValue(spec.Exec),
		"command_args=" + openrcEvalArgs(spec.Args),
		"command_user=" + openrcEvalValue(v.User),
		"directory=" + openrcEvalValue(spec.WorkingDir),
		"output_log=" + openrcEvalValue(v.Log),
		"error_log=" + openrcEvalValue(v.Log),
		"respawn_delay=2",
		"respawn_max=5",
		"respawn_period=60",
		"retry=\"TERM/30/KILL/5\"",
		"rc_cgroup_cleanup=\"yes\"",
		"",
		"export HOME=" + openrcValue(v.Home) + " LOGNAME=" + openrcValue(v.User) +
			" SHELL=" + openrcValue(v.Shell) + " USER=" + openrcValue(v.User),
	}
	for _, k := range envKeys {
		lines = append(lines, "export "+k+"="+openrcValue(spec.Env[k]))
	}
	lines = append(lines,
		"",
		"depend() {",
		"\tneed localmount",
		"\twant cgroups",
		"\tuse net dns logger",
		"\tafter firewall",
		"}",
		"",
		"# Give this service's own cgroup to the user, so NusaShell can limit the",
		"# commands it runs, and start the server in the part without limits.",
		"start_pre() {",
		"\tlocal cg=\"/sys/fs/cgroup/openrc.${RC_SVCNAME}\" dir file",
		"\t[ -f \"$cg/cgroup.procs\" ] || return 0",
		"\tmkdir -p \"$cg/"+core+"\" || return 0",
		"\tfor dir in \"$cg\" \"$cg/"+core+"\"; do",
		"\t\tchown \"$command_user\" \"$dir\"",
		"\t\tfor file in cgroup.procs cgroup.threads cgroup.subtree_control; do",
		"\t\t\tchown \"$command_user\" \"$dir/$file\"",
		"\t\tdone",
		"\tdone",
		"\techo 0 > \"$cg/"+core+"/cgroup.procs\"",
		"\treturn 0",
		"}",
		"",
		"stop_post() {",
		"\tlocal cg=\"/sys/fs/cgroup/openrc.${RC_SVCNAME}\"",
		"\t[ -d \"$cg\" ] && find \"$cg\" -mindepth 1 -depth -type d -exec rmdir {} \\; 2>/dev/null",
		"\treturn 0",
		"}",
		"",
	)
	return strings.Join(lines, "\n"), nil
}

// openrcEnvName reports whether k is a shell variable name an `export`
// line can carry.
func openrcEnvName(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// openrcScriptIsOurs reports whether an installed init script carries the
// line NusaShell writes — a file without it is someone else's and is never
// replaced or removed.
func openrcScriptIsOurs(text string) bool {
	return strings.Contains(text, openrcWrittenBy)
}

// openrcScriptUser reads command_user from an installed init script as the
// plain user name, "" when the file names none or the line is not a form
// this package writes.
func openrcScriptUser(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "command_user=")
		if !ok {
			continue
		}
		word, ok := openrcUnquoteValue(strings.TrimSpace(rest))
		if !ok {
			return ""
		}
		name, ok := openrcUnquoteShellWord(word)
		if !ok {
			return ""
		}
		return name
	}
	return ""
}

// openrcUnquoteValue reverses openrcValue: the double-quoted word with its
// four escapes, or a bare word.
func openrcUnquoteValue(word string) (string, bool) {
	if len(word) >= 2 && word[0] == '"' && word[len(word)-1] == '"' {
		inner := word[1 : len(word)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] != '\\' {
				b.WriteByte(inner[i])
				continue
			}
			if i+1 >= len(inner) {
				return "", false
			}
			i++
			b.WriteByte(inner[i])
		}
		return b.String(), true
	}
	if word == "" || strings.ContainsAny(word, "\"' \t") {
		return "", false
	}
	return word, true
}

// openrcUnquoteShellWord reverses openrcShellWord: the bare word, or the
// single-quoted form with its '\” escapes.
func openrcUnquoteShellWord(word string) (string, bool) {
	if word == "" {
		return "", false
	}
	if !strings.HasPrefix(word, "'") {
		if !openrcBare(word) {
			return "", false
		}
		return word, true
	}
	var b strings.Builder
	rest := word
	for rest != "" {
		if strings.HasPrefix(rest, `\'`) {
			b.WriteByte('\'')
			rest = rest[2:]
			continue
		}
		if rest[0] != '\'' {
			return "", false
		}
		end := strings.IndexByte(rest[1:], '\'')
		if end < 0 {
			return "", false
		}
		b.WriteString(rest[1 : 1+end])
		rest = rest[2+end:]
	}
	return b.String(), true
}

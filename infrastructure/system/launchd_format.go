package system

// launchd registration formatting and `launchctl print` parsing, kept
// build-tag-free so the host test suite exercises the render and parse
// paths — the same split tasksched_format.go makes for Task Scheduler.
// The adapter in launchd.go is the only piece that runs launchctl.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// launchdLabel derives the LaunchAgent label from the registration
// name — "nusashell" registers as ai.nusashell.agent.
func launchdLabel(name string) (string, error) {
	if !validName(name) {
		return "", errBadName(name)
	}
	return "ai." + name + ".agent", nil
}

// launchdDomain is the per-user GUI domain every launchctl target hangs
// off — gui/<uid>, the domain a logged-in user's LaunchAgents live in.
func launchdDomain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

// launchdPlistPath is where Register writes the agent's registration:
// ~/Library/LaunchAgents/<label>.plist.
func launchdPlistPath(name string) (string, error) {
	label, err := launchdLabel(name)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), nil
}

// launchdLogPath is the file the managed process's stdout and stderr
// both append to — launchd has no journal, so the agent logs to disk.
// It is named for the registration, not the label.
func launchdLogPath(name string) (string, error) {
	if !validName(name) {
		return "", errBadName(name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Logs", "NusaShell", name+".log"), nil
}

// launchdClean rejects control characters in a value bound for the
// plist — a newline in an env value or argument would corrupt the
// document launchd parses.
func launchdClean(field, value string) error {
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("launchd: %s contains a control character", field)
	}
	return nil
}

// renderLaunchdPlist produces the LaunchAgent document. ProgramArguments
// is Exec followed by Args so the manager never depends on a shell or
// PATH; KeepAlive mirrors the systemd unit's Restart=on-failure — relaunch
// only when the exit was not a clean success. Every text value is
// XML-escaped and the env dict is sorted by key so the file is stable
// across installs.
func renderLaunchdPlist(spec Spec, logPath string) (string, error) {
	label, err := launchdLabel(spec.Name)
	if err != nil {
		return "", err
	}
	if spec.Exec == "" || !filepath.IsAbs(spec.Exec) {
		return "", fmt.Errorf("launchd: Spec.Exec must be an absolute path, got %q", spec.Exec)
	}
	if err := launchdClean("Exec", spec.Exec); err != nil {
		return "", err
	}
	for _, arg := range spec.Args {
		if err := launchdClean("Args", arg); err != nil {
			return "", err
		}
	}
	if spec.WorkingDir != "" {
		if err := launchdClean("WorkingDir", spec.WorkingDir); err != nil {
			return "", err
		}
	}
	envKeys := make([]string, 0, len(spec.Env))
	for k, v := range spec.Env {
		if k == "" {
			return "", fmt.Errorf("launchd: Env key must not be empty")
		}
		if strings.Contains(k, "=") {
			return "", fmt.Errorf("launchd: Env key %q must not contain '='", k)
		}
		if err := launchdClean("Env key", k); err != nil {
			return "", err
		}
		if err := launchdClean("Env value", v); err != nil {
			return "", err
		}
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	program := make([]string, 0, len(spec.Args)+1)
	program = append(program, spec.Exec)
	program = append(program, spec.Args...)

	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", xmlEscape(label))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range program {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", xmlEscape(arg))
	}
	b.WriteString("\t</array>\n")
	if spec.WorkingDir != "" {
		fmt.Fprintf(&b, "\t<key>WorkingDirectory</key>\n\t<string>%s</string>\n", xmlEscape(spec.WorkingDir))
	}
	if len(envKeys) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, k := range envKeys {
			fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", xmlEscape(k), xmlEscape(spec.Env[k]))
		}
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t<string>%s</string>\n", xmlEscape(logPath))
	fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", xmlEscape(logPath))
	b.WriteString("</dict>\n</plist>\n")
	return b.String(), nil
}

// launchdPrint is the slice of `launchctl print` output the adapter
// reads: the service's state, pid, and last exit code.
type launchdPrint struct {
	state       string
	pid         int
	hasPID      bool
	lastExit    int
	hasLastExit bool
}

// parseLaunchdPrint reads the top-level `key = value` lines of a service
// print. The nested argument and environment blocks sit one level
// deeper and are skipped by depth; launchctl's format is undocumented
// and drifts between macOS releases, so every field is optional — a
// missing or unparseable one simply stays unset. Both "last exit
// status" and "last exit code" spellings are accepted; macOS releases
// disagree on which they print.
func parseLaunchdPrint(out string) launchdPrint {
	var info launchdPrint
	depth := 0
	for line := range strings.SplitSeq(out, "\n") {
		if depth == 1 {
			if key, value, ok := strings.Cut(strings.TrimSpace(line), " = "); ok {
				switch key {
				case "state":
					info.state = value
				case "pid":
					if n, err := strconv.Atoi(value); err == nil && n > 0 {
						info.pid, info.hasPID = n, true
					}
				case "last exit status", "last exit code":
					if n, err := strconv.Atoi(value); err == nil {
						info.lastExit, info.hasLastExit = n, true
					}
				}
			}
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	return info
}

// launchdNotLoaded recognizes launchctl's "no such service" answers —
// print and bootout both report a missing label this way, by exit code
// or by message when the code varies across releases.
func launchdNotLoaded(code int, out []byte) bool {
	if code == 113 || code == 3 {
		return true
	}
	text := string(out)
	return strings.Contains(text, "Could not find service") || strings.Contains(text, "No such process")
}

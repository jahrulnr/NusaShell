package system

import (
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLaunchdLabel(t *testing.T) {
	label, err := launchdLabel("nusashell")
	if err != nil {
		t.Fatalf("launchdLabel: %v", err)
	}
	if label != "ai.nusashell.agent" {
		t.Fatalf("label = %q, want ai.nusashell.agent", label)
	}
	for _, name := range []string{"", "-x", "a/b", ".."} {
		if _, err := launchdLabel(name); err == nil {
			t.Fatalf("launchdLabel(%q) succeeded, want rejection", name)
		}
	}
}

func TestLaunchdPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	plist, err := launchdPlistPath("nusashell")
	if err != nil {
		t.Fatalf("launchdPlistPath: %v", err)
	}
	wantPlist := filepath.Join(home, "Library", "LaunchAgents", "ai.nusashell.agent.plist")
	if plist != wantPlist {
		t.Fatalf("plist = %q, want %q", plist, wantPlist)
	}
	log, err := launchdLogPath("nusashell")
	if err != nil {
		t.Fatalf("launchdLogPath: %v", err)
	}
	wantLog := filepath.Join(home, "Library", "Logs", "NusaShell", "nusashell.log")
	if log != wantLog {
		t.Fatalf("log = %q, want %q", log, wantLog)
	}
}

func TestRenderLaunchdPlistGolden(t *testing.T) {
	spec := Spec{
		Name:       "nusashell",
		Exec:       "/home/u/.local/bin/nusashell",
		Args:       []string{"serve"},
		WorkingDir: "/home/u",
		Env:        map[string]string{"B": "2", "A": "1 & <x>"},
	}
	got, err := renderLaunchdPlist(spec, "/home/u/Library/Logs/NusaShell/nusashell.log")
	if err != nil {
		t.Fatalf("renderLaunchdPlist: %v", err)
	}
	want := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>ai.nusashell.agent</string>
	<key>ProgramArguments</key>
	<array>
		<string>/home/u/.local/bin/nusashell</string>
		<string>serve</string>
	</array>
	<key>WorkingDirectory</key>
	<string>/home/u</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>A</key>
		<string>1 &amp; &lt;x&gt;</string>
		<key>B</key>
		<string>2</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	<string>/home/u/Library/Logs/NusaShell/nusashell.log</string>
	<key>StandardErrorPath</key>
	<string>/home/u/Library/Logs/NusaShell/nusashell.log</string>
</dict>
</plist>
`
	if got != want {
		t.Fatalf("plist mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestRenderLaunchdPlistOmitsEmptyKeys(t *testing.T) {
	spec := Spec{
		Name: "nusashell",
		Exec: "/home/u/.local/bin/nusashell",
		Args: []string{"serve"},
	}
	got, err := renderLaunchdPlist(spec, "/home/u/Library/Logs/NusaShell/nusashell.log")
	if err != nil {
		t.Fatalf("renderLaunchdPlist: %v", err)
	}
	for _, absent := range []string{"WorkingDirectory", "EnvironmentVariables"} {
		if strings.Contains(got, "<key>"+absent+"</key>") {
			t.Fatalf("plist contains %s for an empty spec field:\n%s", absent, got)
		}
	}
}

func TestRenderLaunchdPlistRejectsBadSpec(t *testing.T) {
	base := Spec{Name: "nusashell", Exec: "/home/u/bin/nusashell"}
	for name, mutate := range map[string]func(*Spec){
		"relative exec": func(s *Spec) { s.Exec = "bin/nusashell" },
		"empty exec":    func(s *Spec) { s.Exec = "" },
		"newline arg":   func(s *Spec) { s.Args = []string{"a\nb"} },
		"newline env":   func(s *Spec) { s.Env = map[string]string{"A": "x\ny"} },
		"env key =":     func(s *Spec) { s.Env = map[string]string{"A=B": "x"} },
		"env key empty": func(s *Spec) { s.Env = map[string]string{"": "x"} },
		"control exec":  func(s *Spec) { s.Exec = "/home/u/\x07bin" },
	} {
		spec := base
		spec.Args = append([]string(nil), base.Args...)
		spec.Env = maps.Clone(base.Env)
		mutate(&spec)
		if _, err := renderLaunchdPlist(spec, "/tmp/x.log"); err == nil {
			t.Fatalf("%s: render succeeded, want rejection", name)
		}
	}
}

// launchctlPrintRunning is a `launchctl print gui/<uid>/<label>` sample
// in the layout real macOS releases emit (state/pid/runs/last exit at
// the top level, argument and environment blocks nested deeper). Taken
// from documented samples — no real Mac was available to capture one.
const launchctlPrintRunning = `gui/501/ai.nusashell.agent = {
	active count = 1
	path = /Users/test/Library/LaunchAgents/ai.nusashell.agent.plist
	type = LaunchAgent
	state = running
	program = /Users/test/.local/bin/nusashell
	arguments = {
		/Users/test/.local/bin/nusashell
		serve
	}
	stdout path = /Users/test/Library/Logs/NusaShell/nusashell.log
	stderr path = /Users/test/Library/Logs/NusaShell/nusashell.log
	environment = {
		CONFIG_PATH => /Users/test/.config/nusashell/config.json
		NUSASHELL_MANAGED => 1
	}
	pid = 4242
	runs = 3
	last exit status = 0
	last exit reason = exited
}
`

const launchctlPrintFailed = `gui/501/ai.nusashell.agent = {
	active count = 0
	path = /Users/test/Library/LaunchAgents/ai.nusashell.agent.plist
	type = LaunchAgent
	state = not running
	program = /Users/test/.local/bin/nusashell
	runs = 4
	last exit status = 1
	last exit reason = exited
}
`

const launchctlPrintStopped = `gui/501/ai.nusashell.agent = {
	active count = 0
	path = /Users/test/Library/LaunchAgents/ai.nusashell.agent.plist
	type = LaunchAgent
	state = not running
	program = /Users/test/.local/bin/nusashell
	runs = 2
	last exit code = 0
}
`

func TestParseLaunchdPrintRunning(t *testing.T) {
	info := parseLaunchdPrint(launchctlPrintRunning)
	if info.state != "running" || !info.hasPID || info.pid != 4242 {
		t.Fatalf("parse = %+v, want running pid 4242", info)
	}
	// The nested environment block must not leak into the top-level
	// fields — its " => " lines carry no " = " anyway, but the depth
	// guard is what keeps future nested "key = value" lines out.
	if info.hasLastExit && info.lastExit != 0 {
		t.Fatalf("last exit = %d, want 0", info.lastExit)
	}
}

func TestParseLaunchdPrintExitFields(t *testing.T) {
	failed := parseLaunchdPrint(launchctlPrintFailed)
	if failed.state != "not running" || !failed.hasLastExit || failed.lastExit != 1 {
		t.Fatalf("failed parse = %+v, want last exit 1", failed)
	}
	stopped := parseLaunchdPrint(launchctlPrintStopped)
	if !stopped.hasLastExit || stopped.lastExit != 0 {
		t.Fatalf("stopped parse = %+v, want last exit 0 via 'last exit code'", stopped)
	}
}

func TestParseLaunchdPrintMissingFields(t *testing.T) {
	info := parseLaunchdPrint("gui/501/x = {\n\tstate = waiting\n}\n")
	if info.state != "waiting" || info.hasPID || info.hasLastExit {
		t.Fatalf("parse = %+v, want bare state only", info)
	}
}

func TestLaunchdDomainUsesUID(t *testing.T) {
	want := "gui/" + strconv.Itoa(os.Getuid())
	if got := launchdDomain(); got != want {
		t.Fatalf("launchdDomain = %q, want %q", got, want)
	}
}

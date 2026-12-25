package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// plantFile writes an empty executable at path so EvalSymlinks resolves.
func plantFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// linkTo symlinks link to target, creating link's parent.
func linkTo(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// selfUpdateLayouts builds one throwaway installation per row of
// selfUpdaters in the shape its vendor's installer leaves behind, and
// returns each command path with the installation key SelfUpdate must
// report for it.
func selfUpdateLayouts(t *testing.T) map[string][2]string {
	t.Helper()
	root := t.TempDir()
	layouts := map[string][2]string{}

	// cursor-agent: ~/.local/bin symlink into a versions folder.
	cursorReal := filepath.Join(root, "share", "cursor-agent", "versions", "2026.12.23-045d656", "cursor-agent")
	plantFile(t, cursorReal)
	cursorLink := filepath.Join(root, ".local", "bin", "cursor-agent")
	linkTo(t, cursorLink, cursorReal)
	layouts["cursor-agent"] = [2]string{cursorLink,
		filepath.Join(root, "share", "cursor-agent", "versions", "*", "cursor-agent")}

	// devin: ~/.local/bin symlink through a `current` folder symlink.
	devinReal := filepath.Join(root, "share", "devin", "cli", "_versions", "3000.18.2", "bin", "devin")
	plantFile(t, devinReal)
	versions := filepath.Join(root, "share", "devin", "cli", "_versions")
	linkTo(t, filepath.Join(versions, "current"), "3000.18.2")
	devinLink := filepath.Join(root, ".local", "bin", "devin")
	linkTo(t, devinLink, filepath.Join(versions, "current", "bin", "devin"))
	layouts["devin"] = [2]string{devinLink,
		filepath.Join(root, "share", "devin", "cli", "_versions", "*", "bin", "devin")}

	// opencode through its own installer: one real file.
	opencodeReal := filepath.Join(root, ".opencode", "bin", "opencode")
	plantFile(t, opencodeReal)
	layouts["opencode"] = [2]string{opencodeReal, opencodeReal}

	// opencode through npm: a bin symlink into node_modules.
	npmReal := filepath.Join(root, ".npm-global", "lib", "node_modules", "@opencode", "cli", "bin", "opencode.exe")
	plantFile(t, npmReal)
	npmLink := filepath.Join(root, ".npm-global", "bin", "opencode")
	linkTo(t, npmLink, npmReal)
	layouts["opencode-npm"] = [2]string{npmLink, npmReal}

	// agy: one real file in ~/.local/bin.
	agyReal := filepath.Join(root, ".local", "bin", "agy")
	plantFile(t, agyReal)
	layouts["agy"] = [2]string{agyReal, agyReal}
	return layouts
}

// F1: SelfUpdate recognizes each proven layout — through the symlink the
// vendor uses — and reports the installation key that survives updates.
func TestSelfUpdateLayouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SelfUpdate answers false on Windows")
	}
	layouts := selfUpdateLayouts(t)
	for name, lc := range layouts {
		key, ok := Detector{}.SelfUpdate(lc[0])
		if !ok {
			t.Fatalf("%s: SelfUpdate(%q) refused", name, lc[0])
		}
		if key != lc[1] {
			t.Fatalf("%s: key = %q, want %q", name, key, lc[1])
		}
	}
}

// F1: the same base name outside the proven layout, a known CLI that is
// not in the table, and a custom command are all refused.
func TestSelfUpdateRefusals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SelfUpdate answers false on Windows")
	}
	root := t.TempDir()
	cases := map[string]string{
		"devin in /usr/local/bin":  filepath.Join(root, "usr", "local", "bin", "devin"),
		"devin in a Homebrew path": filepath.Join(root, "opt", "homebrew", "bin", "devin"),
		"cursor-agent elsewhere":   filepath.Join(root, "bin", "cursor-agent"),
		"gemini":                   filepath.Join(root, "bin", "gemini"),
		"custom command":           filepath.Join(root, "bin", "mytool"),
		"missing command":          filepath.Join(root, "bin", "absent"),
	}
	for name, command := range cases {
		if name != "missing command" {
			plantFile(t, command)
		}
		if key, ok := (Detector{}).SelfUpdate(command); ok {
			t.Fatalf("%s: SelfUpdate(%q) = %q, true; want refused", name, command, key)
		}
	}
}

// F2: RunSelfUpdate runs exactly the table's arguments for each CLI, with
// the login PATH and the home folder as the working directory.
func TestRunSelfUpdateArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SelfUpdate answers false on Windows")
	}
	layouts := selfUpdateLayouts(t)
	wantArgs := map[string][]string{
		"cursor-agent": {"update"},
		"devin":        {"update"},
		"opencode":     {"upgrade"},
		"opencode-npm": {"upgrade"},
		"agy":          {"update"},
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for name, lc := range layouts {
		var gotName string
		var gotArgs, gotEnv []string
		var gotDir string
		d := Detector{
			RunOutput: func(_ context.Context, env []string, dir string, onOutput func([]byte), name string, args ...string) ([]byte, []byte, error) {
				gotName, gotArgs, gotEnv, gotDir = name, args, env, dir
				return nil, nil, nil
			},
			LoginPath: func() string { return "/login/path" },
		}
		if err := d.RunSelfUpdate(context.Background(), lc[0], func(int) {}); err != nil {
			t.Fatalf("%s: RunSelfUpdate: %v", name, err)
		}
		if gotName != lc[0] {
			t.Fatalf("%s: ran %q, want %q", name, gotName, lc[0])
		}
		want := wantArgs[name]
		if strings.Join(gotArgs, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: args = %v, want %v", name, gotArgs, want)
		}
		if len(gotEnv) != 1 || gotEnv[0] != "PATH=/login/path" {
			t.Fatalf("%s: env = %v, want PATH=/login/path", name, gotEnv)
		}
		if gotDir != home {
			t.Fatalf("%s: dir = %q, want home %q", name, gotDir, home)
		}
	}
}

// F2: a refused command and a nil runner both fail before anything runs.
func TestRunSelfUpdateRefusals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SelfUpdate answers false on Windows")
	}
	layouts := selfUpdateLayouts(t)
	devin := layouts["devin"][0]

	ran := false
	d := Detector{RunOutput: func(context.Context, []string, string, func([]byte), string, ...string) ([]byte, []byte, error) {
		ran = true
		return nil, nil, nil
	}}
	if err := d.RunSelfUpdate(context.Background(), "/usr/local/bin/devin", func(int) {}); err == nil {
		t.Fatal("RunSelfUpdate on a refused command succeeded")
	}
	if ran {
		t.Fatal("the updater ran for a refused command")
	}
	if err := (Detector{}).RunSelfUpdate(context.Background(), devin, func(int) {}); err == nil {
		t.Fatal("RunSelfUpdate with a nil RunOutput succeeded")
	}
}

// F3: the error text is taken from the real updater outputs recorded in
// the #397 evidence — ANSI escapes and carriage returns stripped first.
func TestSelfUpdateErrorText(t *testing.T) {
	boom := errors.New("exit status 1")
	tests := []struct {
		name   string
		stdout string
		stderr string
		runErr error
		want   string
	}{
		{
			// cursor-agent e.log: offline check.
			name:   "cursor offline",
			stderr: "Error: Update failed: [unavailable] getaddrinfo EAI_AGAIN api2.cursor.sh\n",
			runErr: boom,
			want:   "Update failed: [unavailable] getaddrinfo EAI_AGAIN api2.cursor.sh",
		},
		{
			// devin e.log: offline check — ✗ line, CR-terminated, and a
			// bracketed-paste-off escape on stdout.
			name:   "devin offline",
			stdout: "\n\x1b[?2004l",
			stderr: " ✗ Could not reach static.devin.ai for latest version\r\n   Check your network connection, VPN, or proxy and try again.\r\n",
			runErr: boom,
			want:   "Could not reach static.devin.ai for latest version",
		},
		{
			// devin j.log: read-only install — an Error: line after a
			// warning that must not match.
			name: "devin read-only",
			stderr: "Warning: could not open log file in /home/tester/.local/share/devin/cli/logs: " +
				"failed to create initial log file: Permission denied (os error 13). Running without a log file.\n" +
				"Error: open update lock file\n",
			runErr: boom,
			want:   "open update lock file",
		},
		{
			// opencode e.log: the whole TUI went to stdout; the first ■
			// line is the check failure, not the later "Upgrade failed".
			name: "opencode offline",
			stdout: "┌  Upgrade\n│\n●  Using method: curl\n│\n" +
				"■  Could not check for OpenCode updates\n│\n" +
				"│  getaddrinfo EAI_AGAIN opencode.ai\n" +
				"│  Retry    Check your network, then run opencode upgrade again.\n│\n└  Failed\n\n",
			runErr: boom,
			want:   "Could not check for OpenCode updates",
		},
		{
			// agy j.log: read-only install.
			name:   "agy read-only",
			stdout: "⠋ Checking for updates... (current version 1.6.3)\n",
			stderr: "Error: directory /home/tester/.local/bin is not fully accessible (readable: true, writable: false)\n",
			runErr: boom,
			want:   "directory /home/tester/.local/bin is not fully accessible (readable: true, writable: false)",
		},
		{
			name:   "deadline",
			runErr: context.DeadlineExceeded,
			want:   "the updater did not finish in time",
		},
		{
			name:   "nothing recognizable",
			runErr: boom,
			want:   "the updater ended with an error",
		},
		{
			// The last non-empty stderr line is the fallback.
			name:   "stderr fallback",
			stderr: "first\n\nlast line\n",
			runErr: boom,
			want:   "last line",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.name == "deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
			}
			got := selfUpdateErrorText(ctx, []byte(tc.stdout), []byte(tc.stderr), tc.runErr)
			if got != tc.want {
				t.Fatalf("error text = %q, want %q", got, tc.want)
			}
		})
	}
}

// The percentage reader reports the last percentage a chunk carries and
// -1 when it carries none, including a number split between two chunks.
func TestOutputPercent(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		want   int
	}{
		{"single", []string{"34.0%"}, 34},
		{"split before digits", []string{"3", "4.0%"}, 34},
		{"split before decimal", []string{"34", ".0%"}, 34},
		{"hundred", []string{"100.0%"}, 100},
		{"over hundred", []string{"250%"}, -1},
		{"no percent", []string{"Downloading update..."}, -1},
		{"carriage return", []string{"10%\r12%"}, 12},
		{"none after percent", []string{"34%", "abc"}, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := &outputPercent{}
			got := -2
			for _, c := range tc.chunks {
				got = o.read([]byte(c))
			}
			if got != tc.want {
				t.Fatalf("read = %d, want %d", got, tc.want)
			}
		})
	}
}

// F4: installKey collapses the version folder of the two versioned
// layouts, is idempotent, and leaves every other path alone.
func TestInstallKey(t *testing.T) {
	root := t.TempDir()
	tests := []struct{ in, want string }{
		{
			filepath.Join(root, "share", "cursor-agent", "versions", "2026.1.0", "cursor-agent"),
			filepath.Join(root, "share", "cursor-agent", "versions", "*", "cursor-agent"),
		},
		{
			filepath.Join(root, "share", "devin", "cli", "_versions", "3000.1.0", "bin", "devin"),
			filepath.Join(root, "share", "devin", "cli", "_versions", "*", "bin", "devin"),
		},
		{filepath.Join(root, ".opencode", "bin", "opencode"), filepath.Join(root, ".opencode", "bin", "opencode")},
		{filepath.Join(root, ".local", "bin", "agy"), filepath.Join(root, ".local", "bin", "agy")},
		{"/usr/bin/env", "/usr/bin/env"},
		// A version folder that is not the last-but-one segment stays.
		{filepath.Join(root, "cursor-agent", "versions", "1.0", "extra", "cursor-agent"),
			filepath.Join(root, "cursor-agent", "versions", "1.0", "extra", "cursor-agent")},
	}
	for _, tc := range tests {
		if got := installKey(tc.in); got != tc.want {
			t.Fatalf("installKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := installKey(installKey(tc.in)); got != tc.want {
			t.Fatalf("installKey is not idempotent on %q: %q", tc.in, got)
		}
	}
}

// devinInstall builds a devin-shaped installation under a temp dir:
// versioned folders holding copies of the fake agent, a `current` folder
// link, and the launch link. setCurrent retargets `current`.
func devinInstall(t *testing.T, versions ...string) (link, key string, setCurrent func(string)) {
	t.Helper()
	root := t.TempDir()
	fake := buildFake(t)
	data, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	versionsDir := filepath.Join(root, "share", "devin", "cli", "_versions")
	for _, v := range versions {
		bin := filepath.Join(versionsDir, v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "devin"), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkTo(t, filepath.Join(versionsDir, "current"), versions[0])
	link = filepath.Join(root, "bin", "devin")
	linkTo(t, link, filepath.Join(versionsDir, "current", "bin", "devin"))
	key = installKey(filepath.Join(versionsDir, versions[0], "bin", "devin"))
	setCurrent = func(v string) {
		t.Helper()
		cur := filepath.Join(versionsDir, "current")
		if err := os.Remove(cur); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(v, cur); err != nil {
			t.Fatal(err)
		}
	}
	return link, key, setCurrent
}

// F5: while Exclusive holds a devin-shaped installation and the launch
// links move to a new version folder, a launch that starts then waits —
// and after the release it starts the new version.
func TestExclusiveLaunchWaitsForAVersionedSwap(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	link, key, setCurrent := devinInstall(t, "3000.1.0", "3000.2.0")
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	in := exclusiveRoom(t, "devin", link)
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	old := procOf(t, rt, "devin")

	entered := make(chan struct{})
	release := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, key, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered // the hold is up and the old process is stopped

	// The updater retargets the launch links while fn runs.
	setCurrent("3000.2.0")

	warmErr := make(chan error, 1)
	go func() { warmErr <- rt.Warm(ctx, in.Agent) }()
	select {
	case err := <-warmErr:
		t.Fatalf("Warm returned while the hold was up: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
	if err := <-warmErr; err != nil {
		t.Fatalf("Warm after the swap: %v", err)
	}
	p := procOf(t, rt, "devin")
	if p == nil || p == old {
		t.Fatal("the post-swap launch reused the old process")
	}
	if p.executable != key {
		t.Fatalf("proc.executable = %q, want the installation key %q", p.executable, key)
	}
	if runtime.GOOS != "windows" {
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", p.client.PID()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(exe, "3000.2.0") || strings.Contains(exe, "3000.1.0") {
			t.Fatalf("the new process runs %q, want the 3000.2.0 binary", exe)
		}
	}
}

// F5: a process launched from an older version folder is stopped by
// Exclusive even though the launch link already points at a newer one.
func TestExclusiveStopsProcessFromAnOlderVersion(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	link, key, setCurrent := devinInstall(t, "3000.1.0", "3000.2.0")
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	in := exclusiveRoom(t, "devin", link)
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	old := procOf(t, rt, "devin")

	// The launch link moves to the new version without Exclusive.
	setCurrent("3000.2.0")

	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, key, func(context.Context) error {
			rt.mu.Lock()
			_, has := rt.procs["devin"]
			rt.mu.Unlock()
			if has {
				return errors.New("the older version's process is still registered")
			}
			return nil
		})
	}()
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
	if old.client.Alive() {
		t.Fatal("the older version's process is still alive")
	}
}

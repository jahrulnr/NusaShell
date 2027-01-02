package serverlog

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a bytes.Buffer safe for concurrent slog writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// quietSlog silences ReportPanic's fallback record for tests that only
// care about the file.
func quietSlog(t *testing.T) {
	t.Helper()
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
}

// swapPanicSink replaces the package sink for one test and restores it.
func swapPanicSink(t *testing.T, f *os.File) {
	t.Helper()
	panicFile.Lock()
	old := panicFile.f
	panicFile.f = f
	panicFile.Unlock()
	t.Cleanup(func() {
		panicFile.Lock()
		panicFile.f = old
		panicFile.Unlock()
	})
}

func panicLogPath(dir string) string { return filepath.Join(dir, panicLogName) }

func TestOpenPanicFileSecuresAppendsAndReconfigures(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	path := panicLogPath(dir)
	// A pre-existing loose file must be tightened, not left at 0644.
	if err := os.WriteFile(path, []byte("earlier\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	quietSlog(t)

	if err := OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	ReportPanic("test.first", "one")

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("panic.log mode = %o, want 600", got)
		}
	}

	// Reconfiguring to another dir moves new records; the old file keeps
	// what it had.
	other := t.TempDir()
	if err := OpenPanicFile(other); err != nil {
		t.Fatalf("OpenPanicFile other: %v", err)
	}
	ReportPanic("test.second", "two")

	first := readLog(t, path)
	if !strings.Contains(first, "test.first") || strings.Contains(first, "test.second") {
		t.Fatalf("first file after reconfigure:\n%s", first)
	}
	second := readLog(t, panicLogPath(other))
	if !strings.Contains(second, "test.second") || strings.Contains(second, "test.first") {
		t.Fatalf("second file after reconfigure:\n%s", second)
	}

	// Coming back appends — the earlier record is not truncated away.
	if err := OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile again: %v", err)
	}
	ReportPanic("test.third", "three")
	first = readLog(t, path)
	one := strings.Index(first, "test.first")
	three := strings.Index(first, "test.third")
	if one < 0 || three < one {
		t.Fatalf("append order wrong:\n%s", first)
	}
}

func TestOpenPanicFileFailureKeepsSinkAndSlog(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	quietSlog(t)
	if err := OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	before := panicFile.f

	// A path under a regular file cannot become a directory.
	file := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenPanicFile(filepath.Join(file, "logs")); err == nil {
		t.Fatal("OpenPanicFile under a file must fail")
	}
	if panicFile.f != before {
		t.Fatal("failed OpenPanicFile replaced the sink")
	}

	// With the sink still installed, records keep landing and slog still
	// fires; with no sink at all, slog alone carries the diagnostic.
	buf := &lockedBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	ReportPanic("test.still-sunk", "kept")
	if got := readLog(t, panicLogPath(dir)); !strings.Contains(got, "test.still-sunk") {
		t.Fatalf("record missing after failed reconfigure:\n%s", got)
	}
	if !strings.Contains(buf.String(), "panic recovered") {
		t.Fatalf("slog missing record: %q", buf.String())
	}

	swapPanicSink(t, nil)
	ReportPanic("test.no-sink", "fallback")
	if !strings.Contains(buf.String(), "test.no-sink") {
		t.Fatalf("slog missing sinkless record: %q", buf.String())
	}
}

// A panic.log symlink must be refused before its target is touched:
// neither the target's contents nor its permissions may change — the
// chmod to 0600 would be the tell if the link were followed.
func TestOpenPanicFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	target := filepath.Join(dir, "target.log")
	if err := os.WriteFile(target, []byte("keep me\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, panicLogPath(dir)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := OpenPanicFile(dir); err == nil {
		t.Fatal("OpenPanicFile followed a panic.log symlink")
	}
	b, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(b) != "keep me\n" {
		t.Fatalf("symlink target contents changed: %q", b)
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if runtime.GOOS != "windows" {
		if got := fi.Mode().Perm(); got != 0o640 {
			t.Fatalf("symlink target mode = %o, want 640 — the link was followed", got)
		}
	}
}

// ClosePanicFile clears the sink — ReportPanic falls back to slog — and
// a later OpenPanicFile re-arms both sinks; closing twice is a no-op.
func TestClosePanicFileCloseAndReopen(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	quietSlog(t)
	if err := OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	ReportPanic("test.before-close", "x")

	if err := ClosePanicFile(); err != nil {
		t.Fatalf("ClosePanicFile: %v", err)
	}
	if panicFile.f != nil {
		t.Fatal("sink not cleared")
	}
	ReportPanic("test.after-close", "y")
	content := readLog(t, panicLogPath(dir))
	if !strings.Contains(content, "test.before-close") || strings.Contains(content, "test.after-close") {
		t.Fatalf("file after close:\n%s", content)
	}
	if err := ClosePanicFile(); err != nil {
		t.Fatalf("second ClosePanicFile: %v", err)
	}

	other := t.TempDir()
	if err := OpenPanicFile(other); err != nil {
		t.Fatalf("OpenPanicFile reopen: %v", err)
	}
	ReportPanic("test.reopened", "z")
	if got := readLog(t, panicLogPath(other)); !strings.Contains(got, "test.reopened") {
		t.Fatalf("reopened file missing record:\n%s", got)
	}
}

func TestReportPanicConcurrentCompleteRedactedRecords(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	quietSlog(t)
	if err := OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}

	const n = 16
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ReportPanic(fmt.Sprintf("test.worker.%d", i), fmt.Sprintf("boom-%d token sk-0123456789abcdef", i))
		}(i)
	}
	wg.Wait()

	content := readLog(t, panicLogPath(dir))
	if strings.Contains(content, "sk-0123") {
		t.Fatalf("panic.log carries an unredacted token:\n%s", content)
	}
	if got := strings.Count(content, "=== "); got != n {
		t.Fatalf("record headers = %d, want %d:\n%s", got, n, content)
	}
	for i := range n {
		where := fmt.Sprintf("test.worker.%d", i)
		idx := strings.Index(content, "panic recovered at "+where)
		if idx < 0 {
			t.Fatalf("missing record for %s:\n%s", where, content)
		}
		record := content[idx:]
		if end := strings.Index(record[1:], "\n=== "); end >= 0 {
			record = record[:end+1]
		}
		if !strings.Contains(record, "goroutine ") || !strings.Contains(record, "panic_test.go") {
			t.Fatalf("record for %s lacks timestamp/stack shape:\n%s", where, record)
		}
	}
}

// TestHelperProcess is the crash-test subprocess: SERVERLOG_CRASH_HELPER=1
// runs one scenario against a real panic.log, then dies the way the
// scenario dictates. The parent asserts on the file and the exit status.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("SERVERLOG_CRASH_HELPER") != "1" {
		return
	}
	dir := os.Getenv("SERVERLOG_CRASH_DIR")
	if err := OpenPanicFile(dir); err != nil {
		fmt.Fprintf(os.Stderr, "helper OpenPanicFile: %v\n", err)
		os.Exit(3)
	}
	switch os.Getenv("SERVERLOG_CRASH_SCENARIO") {
	case "goroutine":
		// An unhandled panic in a spawned goroutine: the runtime prints
		// the panic and every goroutine's stack, then exits 2.
		go func() { panic("helper goroutine boom") }()
		time.Sleep(10 * time.Minute)
	case "defer":
		// A panic unwinding through a deferred cleanup shaped like serve's
		// tail — closing an unrelated file and reinstalling slog — must
		// still reach panic.log: nothing unregisters the crash sink.
		scratch, err := os.CreateTemp("", "panichelper-")
		if err != nil {
			os.Exit(3)
		}
		defer func() {
			_ = scratch.Close()
			_ = os.Remove(scratch.Name())
			slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
		}()
		panic("helper deferred boom")
	case "overflow":
		// A fatal error, not a panic: the runtime's own crash path.
		var f func()
		f = func() { f() }
		f()
	case "mutex":
		// A fatal throw, not a panic: with GOTRACEBACK=none the runtime
		// would print no stack at all — the traceback floor in
		// OpenPanicFile is what puts one in panic.log.
		var mu sync.Mutex
		mu.Unlock()
	case "closed":
		// ClosePanicFile must unregister the runtime crash fd too: the
		// panic below reaches stderr only, panic.log stays empty.
		if err := ClosePanicFile(); err != nil {
			fmt.Fprintf(os.Stderr, "helper ClosePanicFile: %v\n", err)
			os.Exit(3)
		}
		panic("helper closed boom")
	case "reconfigure":
		// Two dirs race OpenPanicFile; whichever open finishes last must
		// own BOTH the recovered-record sink and the runtime crash fd —
		// the parent checks both markers land in the same file.
		dirA := os.Getenv("SERVERLOG_CRASH_DIR")
		dirB := os.Getenv("SERVERLOG_CRASH_DIR2")
		var wg sync.WaitGroup
		for range 30 {
			for _, d := range []string{dirA, dirB} {
				wg.Add(1)
				go func(d string) {
					defer wg.Done()
					_ = OpenPanicFile(d)
				}(d)
			}
		}
		wg.Wait()
		ReportPanic("test.reconfigured", "which sink")
		panic("reconfigure boom")
	}
	os.Exit(0)
}

func runCrashHelper(t *testing.T, scenario string, extraEnv ...string) (dir string, exitCode int, output string) {
	t.Helper()
	dir = t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// extraEnv replaces same-named inherited variables — exec passes
	// duplicates through and the first one wins.
	drop := map[string]bool{}
	for _, kv := range extraEnv {
		drop[kv[:strings.IndexByte(kv, '=')]] = true
	}
	var env []string
	for _, e := range os.Environ() {
		if i := strings.IndexByte(e, '='); i > 0 && drop[e[:i]] {
			continue
		}
		env = append(env, e)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(env,
		"SERVERLOG_CRASH_HELPER=1",
		"SERVERLOG_CRASH_DIR="+dir,
		"SERVERLOG_CRASH_SCENARIO="+scenario,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	output = string(out)
	if ctx.Err() != nil {
		t.Fatalf("helper %s did not finish: %s\n%s", scenario, ctx.Err(), output)
	}
	if err == nil {
		t.Fatalf("helper %s exited 0, want a crash\n%s", scenario, output)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("helper %s run error: %v\n%s", scenario, err, output)
	}
	return dir, exitErr.ExitCode(), output
}

func TestCrashOutputReachesPanicLog(t *testing.T) {
	// No "deadlock" scenario: serverlog links net/http (RecoverHTTP), and
	// the net package leaves a timer armed on a P, so the runtime's
	// deadlock detector can never fire in any binary that imports this
	// package — the helper would hang instead of crashing. The fatal-error
	// dump path is covered by "overflow".
	for _, scenario := range []string{"goroutine", "defer", "overflow"} {
		t.Run(scenario, func(t *testing.T) {
			dir, code, stderr := runCrashHelper(t, scenario)
			if code == 0 {
				t.Fatalf("exit code 0")
			}
			content := readLog(t, panicLogPath(dir))
			t.Logf("scenario %s exit=%d panic.log bytes=%d\n--- stderr tail ---\n%s", scenario, code, len(content), tail(stderr, 800))
			t.Logf("--- panic.log ---\n%s", content)
			switch scenario {
			case "goroutine":
				if !strings.Contains(content, "panic: helper goroutine boom") || !strings.Contains(content, "goroutine ") {
					t.Fatalf("panic.log missing panic or stack:\n%s", content)
				}
			case "defer":
				if !strings.Contains(content, "panic: helper deferred boom") || !strings.Contains(content, "goroutine ") {
					t.Fatalf("panic.log missing panic or stack:\n%s", content)
				}
			case "overflow":
				// Fatal errors differ from panics: the runtime writes the
				// "fatal error:" headline to stderr only — panic.log gets
				// the stack dump (runtime stack + goroutines) without it.
				if !strings.Contains(content, "runtime stack:") || !strings.Contains(content, "goroutine ") {
					t.Fatalf("panic.log missing fatal dump:\n%s", content)
				}
			}
		})
	}
}

// GOTRACEBACK=none would print no stack for a fatal error; the
// traceback floor SetTraceback("single") in OpenPanicFile still puts a
// goroutine stack into panic.log. The "fatal error:" headline itself
// stays on stderr — the runtime sends only the traceback to the crash
// fd.
func TestFatalStackReachesPanicLogUnderGOTRACEBACKNone(t *testing.T) {
	dir, code, stderr := runCrashHelper(t, "mutex", "GOTRACEBACK=none")
	if code == 0 {
		t.Fatalf("exit code 0\n%s", stderr)
	}
	content := readLog(t, panicLogPath(dir))
	t.Logf("exit=%d panic.log bytes=%d\n%s", code, len(content), content)
	if !strings.Contains(content, "goroutine ") {
		t.Fatalf("panic.log missing runtime stack under GOTRACEBACK=none:\n%s", content)
	}
}

// After ClosePanicFile the runtime crash fd is unregistered too: the
// helper's panic reaches stderr only and panic.log — created by the
// earlier OpenPanicFile — stays empty.
func TestClosePanicFileStopsCrashOutput(t *testing.T) {
	dir, code, _ := runCrashHelper(t, "closed")
	if code == 0 {
		t.Fatal("exit code 0, want a crash")
	}
	content, err := os.ReadFile(panicLogPath(dir))
	if err != nil {
		t.Fatalf("read panic.log: %v", err)
	}
	if len(content) != 0 {
		t.Fatalf("panic.log received crash output after ClosePanicFile:\n%s", content)
	}
}

// Concurrent OpenPanicFile calls must leave the recovered-record sink and
// the runtime crash fd on the same file: the last open wins both, never
// one each. Runs in a subprocess because both are process-global.
func TestConcurrentReconfigureKeepsSinksTogether(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		"SERVERLOG_CRASH_HELPER=1",
		"SERVERLOG_CRASH_SCENARIO=reconfigure",
		"SERVERLOG_CRASH_DIR="+dirA,
		"SERVERLOG_CRASH_DIR2="+dirB,
	)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("reconfigure helper did not finish: %s\n%s", ctx.Err(), out)
	}
	if err == nil {
		t.Fatalf("reconfigure helper exited 0, want a crash\n%s", out)
	}
	if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() == 0 {
		t.Fatalf("reconfigure helper error: %v\n%s", err, out)
	}

	read := func(dir string) string {
		b, err := os.ReadFile(panicLogPath(dir))
		if err != nil {
			return ""
		}
		return string(b)
	}
	a, b := read(dirA), read(dirB)
	boomA, boomB := strings.Contains(a, "reconfigure boom"), strings.Contains(b, "reconfigure boom")
	if boomA == boomB {
		t.Fatalf("crash dump landed in both or neither file — sinks diverged:\nA:\n%s\nB:\n%s", a, b)
	}
	winner, loser := a, b
	if boomB {
		winner, loser = b, a
	}
	if !strings.Contains(winner, "test.reconfigured") {
		t.Fatalf("recovered record went to the other file — sinks diverged:\n%s", winner)
	}
	if strings.Contains(loser, "test.reconfigured") || strings.Contains(loser, "reconfigure boom") {
		t.Fatalf("loser file received records:\n%s", loser)
	}
}

// RecoverHTTP passes a clean request through untouched.
func TestRecoverHTTPPassesThrough(t *testing.T) {
	quietSlog(t)
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	rec := httptest.NewRecorder()
	RecoverHTTP(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want 418", rec.Code)
	}
}

// A handler panic is reported once under http.handler and re-panicked as
// ErrAbortHandler so net/http closes the connection without a second
// trace; http.ErrAbortHandler itself passes through unlogged.
func TestRecoverHTTPReportsAndAborts(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	path := filepath.Join(dir, "panic.log")
	quietSlog(t)
	if err := OpenPanicFile(filepath.Dir(path)); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}

	invoke := func(h http.Handler) (got any) {
		defer func() { got = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
		return nil
	}

	if got := invoke(RecoverHTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("doc boom")
	}))); got != http.ErrAbortHandler {
		t.Fatalf("panic value = %v, want http.ErrAbortHandler", got)
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), want) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		b, _ := os.ReadFile(path)
		t.Fatalf("panic.log never recorded %q:\n%s", want, b)
	}
	waitFor("http.handler")
	content := readLog(t, path)
	if !strings.Contains(content, "doc boom") {
		t.Fatalf("panic.log lacks the panic value:\n%s", content)
	}

	// ErrAbortHandler is the handler's own abort: re-panicked as-is and
	// never logged.
	before := readLog(t, path)
	if got := invoke(RecoverHTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))); got != http.ErrAbortHandler {
		t.Fatalf("ErrAbortHandler panic value = %v", got)
	}
	if after := readLog(t, path); after != before {
		t.Fatalf("ErrAbortHandler was logged:\n%s", after)
	}
}

// Against a real server the client sees the connection close — no
// response — while panic.log keeps the value and stack.
func TestRecoverHTTPRealServerClosesConn(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = ClosePanicFile() })
	path := filepath.Join(dir, "panic.log")
	quietSlog(t)
	if err := OpenPanicFile(filepath.Dir(path)); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	srv := httptest.NewServer(RecoverHTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("wire boom")
	})))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/panic")
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("request answered %d — want the connection dropped", resp.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, rerr := os.ReadFile(path); rerr == nil && strings.Contains(string(b), "wire boom") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("panic.log never recorded the server panic:\n%s", b)
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

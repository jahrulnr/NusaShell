package serverlog

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// panicLogName is the file OpenPanicFile keeps under the server log dir.
const panicLogName = "panic.log"

// panicFile is the process-wide panic sink: the file ReportPanic appends
// recovered records to and the runtime's own crash output for fatal ones.
// The mutex serializes recovered records, reconfiguration, and closing;
// the file itself stays open for the process lifetime on the serving
// path — SetCrashOutput duplicates its descriptor, so the runtime keeps
// writing even if every Go-level cleanup ran. ClosePanicFile exists for
// tests that must not leak the process-global sink.
var panicFile struct {
	sync.Mutex
	f *os.File
}

// OpenPanicFile prepares dir like OpenDailyFile and opens
// <dir>/panic.log append-only with owner-only permissions, never
// following a symlink at the final component, then installs it twice
// over: as the runtime's crash output (debug.SetCrashOutput, which
// duplicates the descriptor) and as ReportPanic's record sink. A
// panic.log that is a symlink or not a regular file — a directory,
// device, or FIFO whose open would block — is refused before
// registration. Calling it again re-points both at the new file. The
// crash-output call, the traceback floor, the sink swap, and the
// previous writer's close all run under one mutex, so two concurrent
// opens cannot leave the runtime and ReportPanic writing to different
// files; the returned error leaves any earlier sink in place.
func OpenPanicFile(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("panic log dir: %w", err)
	}
	path := filepath.Join(dir, panicLogName)
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("panic log file: %s is a symbolic link", path)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("panic log file: %s is not a regular file", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("panic log file: %w", err)
	}
	f, err := openPanicFile(path)
	if err != nil {
		return fmt.Errorf("panic log file: %w", err)
	}
	// OpenFile's mode applies only at creation; an existing panic.log
	// keeps its old permissions without this. The stat after open
	// re-checks the opened inode in case the path was swapped.
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("panic log file: %s is not a regular file", path)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("panic log file mode: %w", err)
	}
	panicFile.Lock()
	defer panicFile.Unlock()
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		_ = f.Close()
		return fmt.Errorf("panic crash output: %w", err)
	}
	// GOTRACEBACK=none would leave a fatal error with no stack at all;
	// "single" is only a floor — the runtime ignores the call when the
	// environment already asks for more.
	debug.SetTraceback("single")
	old := panicFile.f
	panicFile.f = f
	if old != nil {
		_ = old.Close()
	}
	return nil
}

// ClosePanicFile removes the panic sink: it disables the runtime crash
// output — which also closes the descriptor the runtime duplicated at
// install time — closes the record file, and clears the sink so
// ReportPanic falls back to slog alone. It is for tests that must not
// leak the process-global sink into the next test; the serving path
// never calls it, so a crash during shutdown still reaches panic.log.
func ClosePanicFile() error {
	panicFile.Lock()
	defer panicFile.Unlock()
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	f := panicFile.f
	panicFile.f = nil
	if f == nil {
		return nil
	}
	return f.Close()
}

// ReportPanic records a recovered panic. It is called directly inside an
// existing recover branch — where names the recovery site ("job.finish",
// "turn.tool") — and captures debug.Stack() there, so the record shows
// the stack as the recovering frame saw it. The panic.log record carries
// a timestamp, the location, and the panic value and stack with
// secret-shaped text masked; the same diagnostic goes to the default
// slog handler so it also lands in the server log and ring. A missing or
// failing sink never suppresses the slog record, and a failed write is
// reported on it rather than panicking again.
func ReportPanic(where string, value any) {
	stack := debug.Stack()
	panicText := redact.String(fmt.Sprintf("%v", value))
	stackText := redact.String(string(stack))

	var werr error
	panicFile.Lock()
	if panicFile.f != nil {
		_, werr = fmt.Fprintf(panicFile.f, "=== %s panic recovered at %s ===\npanic: %s\n%s\n",
			time.Now().Format(time.RFC3339Nano), where, panicText, stackText)
	}
	panicFile.Unlock()

	args := []any{"where", where, "panic", panicText, "stack", stackText}
	if werr != nil {
		args = append(args, "panic_log_error", werr.Error())
	}
	slog.Error("panic recovered", args...)
}

// RecoverHTTP is the panic boundary for plain net/http listeners — the
// document server and the public proxy — which have no Gin recovery
// middleware. A handler panic is reported to panic.log once, then
// re-panicked as http.ErrAbortHandler so net/http keeps its normal
// close/reset semantics and does not print a second stack trace.
// http.ErrAbortHandler itself is re-panicked untouched and unlogged: it
// is the handler's own abort signal, not a bug. Only the panic value is
// recorded — never the request's URL or headers.
func RecoverHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				ReportPanic("http.handler", rec)
				panic(http.ErrAbortHandler)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

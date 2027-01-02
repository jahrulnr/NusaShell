package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// panicJob dies inside Execute — the shape a buggy job takes.
type panicJob struct{ boom any }

func (j *panicJob) Execute(context.Context) error { panic(j.boom) }
func (j *panicJob) Interrupt()                    {}

func openPanicLog(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { _ = serverlog.ClosePanicFile() })
	if err := serverlog.OpenPanicFile(dir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	return filepath.Join(dir, "panic.log")
}

func waitForRecord(t *testing.T, path, want string) {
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

// A panicking lifecycle hook is swallowed by safeCall — and now reported
// to panic.log instead of vanishing silently.
func TestSafeCallPanicIsReported(t *testing.T) {
	path := openPanicLog(t)
	safeCall(func() { panic("hook boom") })
	waitForRecord(t, path, "worker.safeCall")
}

// A panicking job becomes the loop's error return — the worker survives
// and the next job still runs — and the panic reaches panic.log.
func TestPanickingJobIsReportedAndWorkerSurvives(t *testing.T) {
	path := openPanicLog(t)
	w := New(Options{})
	defer w.Terminate()
	if err := w.Submit(&panicJob{boom: "job boom"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	if err := w.Submit(&seqJob{id: 7, done: done}); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done, "job after the panic")
	waitForRecord(t, path, "worker.loop")
}

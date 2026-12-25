package appconversation

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// importTestApp builds the same minimal broker busy_test uses: real repos
// on temp dirs, no config path so refreshConfig stays a no-op.
func importTestApp(t *testing.T) *ConversationApp {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers, map[enum.Environment]appjob.EnvironmentDriver{}, config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	// A room worker still writing would race the removal of its TempDir.
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	return app
}

// importFakeJob is a queuedJob that records what the broker did to it:
// whether Execute ran, whether Interrupt fired, and what Reply carried.
type importFakeJob struct {
	executed   chan struct{}
	replied    chan error
	interrupts atomic.Int32
}

func newImportFakeJob() *importFakeJob {
	return &importFakeJob{executed: make(chan struct{}, 1), replied: make(chan error, 1)}
}

func (j *importFakeJob) Execute(ctx context.Context) error {
	select {
	case j.executed <- struct{}{}:
	default:
	}
	return nil
}

func (j *importFakeJob) Interrupt() { j.interrupts.Add(1) }

func (j *importFakeJob) Reply(err error) {
	select {
	case j.replied <- err:
	default:
	}
}

func (j *importFakeJob) Bind(convID string, w *worker.Worker) {}

func (j *importFakeJob) IsPreempt() bool { return false }

func busyCode(t *testing.T, err error) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil || ae.Code() != "conversation_import_busy" {
		t.Fatalf("err = %v, want coded conversation_import_busy", err)
	}
}

func TestReserveImportRoomsIdleAndAbsent(t *testing.T) {
	app := importTestApp(t)
	w := worker.New(worker.Options{QueueCap: 4})
	app.mu.Lock()
	app.workers["c_live"] = w
	app.mu.Unlock()

	release, err := app.reserveImportRooms("c_live", "c_absent")
	if err != nil {
		t.Fatalf("reserve idle+absent: %v", err)
	}
	app.mu.Lock()
	if !app.importing["c_live"] || !app.importing["c_absent"] {
		t.Fatalf("importing = %+v", app.importing)
	}
	app.mu.Unlock()
	release()
	app.mu.Lock()
	if app.importing["c_live"] || app.importing["c_absent"] {
		t.Fatalf("release left marks: %+v", app.importing)
	}
	app.mu.Unlock()
}

func TestReserveImportRoomsRefusesInFlight(t *testing.T) {
	cases := []struct {
		name   string
		mark   func(app *ConversationApp, id string)
		worker bool
	}{
		{"turning", func(app *ConversationApp, id string) { app.turning[id] = 1 }, false},
		{"wakeQueued", func(app *ConversationApp, id string) { app.wakeQueued[id] = true }, false},
		{"drainActive", func(app *ConversationApp, id string) { app.drainActive[id] = true }, false},
		{"continueActive", func(app *ConversationApp, id string) { app.continueActive[id] = true }, false},
		{"roomAdmission", func(app *ConversationApp, id string) {
			rel, err := app.beginRoomAdmission(id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(rel)
		}, false},
		{"reserved", func(app *ConversationApp, id string) {
			rel, err := app.reserveImportRooms(id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(rel)
		}, false},
		{"workerBusy", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := importTestApp(t)
			id := "c_" + tc.name
			if tc.worker {
				block := &busyBlockJob{release: make(chan struct{}), done: make(chan struct{})}
				w := worker.New(worker.Options{QueueCap: 4})
				if err := w.Submit(block); err != nil {
					t.Fatal(err)
				}
				app.mu.Lock()
				app.workers[id] = w
				app.mu.Unlock()
				deadline := time.Now().Add(2 * time.Second)
				for w.Running() == nil {
					if time.Now().After(deadline) {
						t.Fatal("worker did not start its job")
					}
					time.Sleep(time.Millisecond)
				}
				t.Cleanup(func() {
					close(block.release)
					<-block.done
					w.Terminate()
				})
			} else {
				tc.mark(app, id)
			}
			if _, err := app.reserveImportRooms(id); err == nil {
				t.Fatal("reservation over in-flight work must fail")
			} else {
				busyCode(t, err)
			}
			// The "reserved" setup holds the mark itself, so only the
			// other cases can assert the refused call left nothing.
			if tc.name == "reserved" {
				return
			}
			app.mu.Lock()
			marked := app.importing[id]
			app.mu.Unlock()
			if marked {
				t.Fatal("refused reservation left a mark")
			}
		})
	}
}

func TestReserveImportRoomsGroupedNoPartialMarks(t *testing.T) {
	app := importTestApp(t)
	app.mu.Lock()
	app.turning["c_busy"] = 1
	app.mu.Unlock()

	if _, err := app.reserveImportRooms("c_free1", "c_busy", "c_free2"); err == nil {
		t.Fatal("grouped reservation with one busy id must fail")
	} else {
		busyCode(t, err)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, id := range []string{"c_free1", "c_busy", "c_free2"} {
		if app.importing[id] {
			t.Fatalf("partial mark left on %s", id)
		}
	}
}

func TestImportAdmissionMutualExclusion(t *testing.T) {
	app := importTestApp(t)
	id := "c_gate"

	// An admission permit blocks the reservation.
	rel, err := app.beginRoomAdmission(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.reserveImportRooms(id); err == nil {
		t.Fatal("reservation over a held admission must fail")
	} else {
		busyCode(t, err)
	}
	rel()

	// A reservation blocks new admissions.
	release, err := app.reserveImportRooms(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.beginRoomAdmission(id); err == nil {
		t.Fatal("admission under a reservation must fail")
	} else {
		busyCode(t, err)
	}
	release()

	// Released, both directions admit again; double-release is a no-op.
	release()
	if _, err := app.beginRoomAdmission(id); err != nil {
		t.Fatalf("admission after release: %v", err)
	}
}

func TestImportReservationRefusesPosts(t *testing.T) {
	app := importTestApp(t)
	id := "c_reserved"
	release, err := app.reserveImportRooms(id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// Public post: coded 409 delivered through Reply.
	public := newImportFakeJob()
	if _, err := app.post(id, public); err == nil {
		t.Fatal("public post under reservation must fail")
	} else {
		busyCode(t, err)
	}
	select {
	case rerr := <-public.replied:
		busyCode(t, rerr)
	case <-time.After(2 * time.Second):
		t.Fatal("public post refusal never reached Reply")
	}
	select {
	case <-public.executed:
		t.Fatal("refused job executed")
	default:
	}

	// Guarded post: the busy identity, no Reply — the caller retries.
	guarded := newImportFakeJob()
	if _, err := app.postIdle(id, guarded); err == nil {
		t.Fatal("guarded post under reservation must fail")
	} else if err != errRoomBusy {
		t.Fatalf("guarded post err = %v, want errRoomBusy", err)
	}
	select {
	case <-guarded.replied:
		t.Fatal("guarded refusal must not Reply")
	default:
	}

	// No worker was spawned for the refused room.
	app.mu.Lock()
	_, spawned := app.workers[id]
	app.mu.Unlock()
	if spawned {
		t.Fatal("refused posts spawned a worker")
	}

	// An unrelated room is unaffected.
	other := newImportFakeJob()
	if _, err := app.post("c_other", other); err != nil {
		t.Fatalf("unrelated room post: %v", err)
	}
	select {
	case <-other.executed:
	case <-time.After(2 * time.Second):
		t.Fatal("unrelated room job never ran")
	}
}

func TestReserveImportRoomsAdmissionClosed(t *testing.T) {
	app := importTestApp(t)
	app.CloseAdmission()
	_, err := app.reserveImportRooms("c_x")
	if err == nil {
		t.Fatal("reservation after CloseAdmission must fail")
	}
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 503 {
		t.Fatalf("closed admission err = %v, want 503", err)
	}
}

func TestShutdownWaitsOnImportReservation(t *testing.T) {
	app := importTestApp(t)
	release, err := app.reserveImportRooms("c_hold")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- app.Shutdown(context.Background()) }()

	// Shutdown marks admission closed, then waits on the worker waitgroup
	// the reservation holds.
	deadline := time.Now().Add(2 * time.Second)
	for {
		app.mu.Lock()
		closed := app.shuttingDown
		app.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Shutdown never closed admission")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("Shutdown returned while an import reservation was held")
	case <-time.After(50 * time.Millisecond):
	}

	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not finish after the reservation released")
	}
}

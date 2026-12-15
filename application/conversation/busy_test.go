package appconversation

import (
	"context"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

type busyBlockJob struct {
	release chan struct{}
	done    chan struct{}
}

func (j *busyBlockJob) Execute(ctx context.Context) error {
	select {
	case <-j.release:
	case <-ctx.Done():
	}
	close(j.done)
	return nil
}

func (j *busyBlockJob) Interrupt() {}

func TestBusyThreads(t *testing.T) {
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers, map[enum.Environment]appjob.EnvironmentDriver{}, config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))

	save := func(id, title string) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		conv.SetTitle(title)
		if err := convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
	}
	save("c_run", "Running Room")
	save("c_queue", "Queued Room")
	save("c_idle", "Idle Room")

	newWorker := func() *worker.Worker {
		return worker.New(worker.Options{QueueCap: 4})
	}

	// c_run: one job executing. c_queue: one executing plus one waiting —
	// both flags set. c_idle has no worker at all.
	runJob := &busyBlockJob{release: make(chan struct{}), done: make(chan struct{})}
	wRun := newWorker()
	if err := wRun.Submit(runJob); err != nil {
		t.Fatal(err)
	}
	queueJob := &busyBlockJob{release: make(chan struct{}), done: make(chan struct{})}
	queued := &busyBlockJob{release: make(chan struct{}), done: make(chan struct{})}
	wQueue := newWorker()
	if err := wQueue.Submit(queueJob); err != nil {
		t.Fatal(err)
	}
	if err := wQueue.Submit(queued); err != nil {
		t.Fatal(err)
	}

	app.mu.Lock()
	app.workers["c_run"] = wRun
	app.workers["c_queue"] = wQueue
	app.mu.Unlock()

	// Let both workers pick up their first job before reading state.
	for deadline := time.Now().Add(2 * time.Second); ; {
		if wRun.Running() != nil && wQueue.Running() != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("workers did not start their jobs")
		}
		time.Sleep(time.Millisecond)
	}

	busy, err := app.BusyThreads(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(busy) != 2 {
		t.Fatalf("busy = %+v, want 2 threads", busy)
	}
	byID := map[string]int{}
	for i, b := range busy {
		byID[b.ConversationID] = i
	}
	run := busy[byID["c_run"]]
	if run.Title != "Running Room" || !run.Running || run.Queued {
		t.Fatalf("c_run = %+v", run)
	}
	queue := busy[byID["c_queue"]]
	if queue.Title != "Queued Room" || !queue.Running || !queue.Queued {
		t.Fatalf("c_queue = %+v", queue)
	}

	close(runJob.release)
	close(queueJob.release)
	close(queued.release)
	<-runJob.done
	<-queueJob.done
	<-queued.done
}

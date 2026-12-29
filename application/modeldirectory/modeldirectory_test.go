package modeldirectory

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type memStore struct {
	db  valueobject.ModelDatabase
	err error
}

func (s *memStore) Load(context.Context) (valueobject.ModelDatabase, error) {
	return s.db, s.err
}

func (s *memStore) Save(_ context.Context, db valueobject.ModelDatabase) error {
	s.db = db
	return nil
}

var _ drepo.ModelDatabase = (*memStore)(nil)

type fakeFetcher struct {
	db  valueobject.ModelDatabase
	err error
}

func (f *fakeFetcher) Fetch(context.Context) (valueobject.ModelDatabase, error) {
	return f.db, f.err
}

var _ dservice.ModelDatabaseFetcher = (*fakeFetcher)(nil)

func snapshot() valueobject.ModelDatabase {
	return valueobject.ModelDatabase{
		FetchedAt: time.Now(),
		Models: map[string]valueobject.ModelRecord{
			"openai/gpt-6-sol": {Inputs: []enum.Modality{enum.ModalityText}},
		},
	}
}

// Resolve reads the stored snapshot lazily — a turn right after a restart
// sees it without Run ever having been called.
func TestResolveReadsStoredSnapshot(t *testing.T) {
	store := &memStore{db: snapshot()}
	svc := New(Deps{Store: store, Fetcher: &fakeFetcher{err: errors.New("down")}})
	match, inputs := svc.Resolve(context.Background(), "gpt-6-sol-high")
	if match != "gpt-6-sol" || len(inputs) != 1 || inputs[0] != enum.ModalityText {
		t.Fatalf("Resolve = %q %v", match, inputs)
	}
	if match, inputs := svc.Resolve(context.Background(), "unknown-model"); match != "" || inputs != nil {
		t.Fatalf("unknown Resolve = %q %v", match, inputs)
	}
}

// A failed fetch keeps the last good snapshot: Run refreshes a stale copy,
// the fetcher fails, and Resolve still answers from what was stored.
func TestFailedFetchKeepsLastGood(t *testing.T) {
	old := snapshot()
	old.FetchedAt = time.Now().Add(-48 * time.Hour) // stale: Run refreshes
	store := &memStore{db: old}
	svc := New(Deps{Store: store, Fetcher: &fakeFetcher{err: errors.New("down")}})
	done := make(chan struct{})
	go func() { svc.Run(context.Background()); close(done) }()
	// Run blocks on its ticker; give the refresh a moment, then resolve.
	time.Sleep(50 * time.Millisecond)
	match, inputs := svc.Resolve(context.Background(), "gpt-6-sol")
	if match != "gpt-6-sol" || len(inputs) != 1 {
		t.Fatalf("after failed refresh Resolve = %q %v", match, inputs)
	}
	if store.db.FetchedAt != old.FetchedAt {
		t.Fatal("a failed fetch overwrote the snapshot")
	}
}

// A fresh snapshot is not refetched at start; a stale one is, and the new
// copy is what Resolve serves.
func TestRunRefreshesStaleSnapshot(t *testing.T) {
	old := snapshot()
	old.FetchedAt = time.Now().Add(-48 * time.Hour)
	store := &memStore{db: old}
	fresh := snapshot()
	fresh.FetchedAt = time.Now()
	fresh.Models["google/gemini-helium"] = valueobject.ModelRecord{Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}}
	svc := New(Deps{Store: store, Fetcher: &fakeFetcher{db: fresh}})
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { svc.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	match, inputs := svc.Resolve(context.Background(), "gemini-helium")
	if match != "gemini-helium" || len(inputs) != 2 {
		t.Fatalf("Resolve after refresh = %q %v", match, inputs)
	}
}

// A fetch that reports no models keeps the last good copy too.
func TestEmptyFetchKeepsLastGood(t *testing.T) {
	store := &memStore{db: snapshot()}
	svc := New(Deps{Store: store, Fetcher: &fakeFetcher{db: valueobject.ModelDatabase{Models: map[string]valueobject.ModelRecord{}}}})
	svc.refresh(context.Background())
	if len(store.db.Models) != 1 {
		t.Fatal("an empty fetch replaced the snapshot")
	}
}

// onceFailStore fails its first Load, then answers.
type onceFailStore struct {
	db     valueobject.ModelDatabase
	failed bool
}

func (s *onceFailStore) Load(context.Context) (valueobject.ModelDatabase, error) {
	if !s.failed {
		s.failed = true
		return valueobject.ModelDatabase{}, errors.New("corrupt snapshot")
	}
	return s.db, nil
}

func (s *onceFailStore) Save(_ context.Context, db valueobject.ModelDatabase) error {
	s.db = db
	return nil
}

var _ drepo.ModelDatabase = (*onceFailStore)(nil)

// Resolve reads the stored copy even under a cancelled context, and a Load
// that fails once is retried on the next lookup rather than remembered.
func TestResolveCancelledContextAndLoadRetry(t *testing.T) {
	store := &onceFailStore{db: snapshot()}
	svc := New(Deps{Store: store, Fetcher: &fakeFetcher{err: errors.New("down")}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if match, _ := svc.Resolve(ctx, "gpt-6-sol"); match != "" {
		t.Fatalf("first Resolve after failed Load = %q, want empty", match)
	}
	match, inputs := svc.Resolve(ctx, "gpt-6-sol")
	if match != "gpt-6-sol" || len(inputs) != 1 {
		t.Fatalf("Resolve after Load retry = %q %v", match, inputs)
	}
}

// flakyFetcher fails its first Fetch, then answers db.
type flakyFetcher struct {
	calls int32
	db    valueobject.ModelDatabase
}

func (f *flakyFetcher) Fetch(context.Context) (valueobject.ModelDatabase, error) {
	if atomic.AddInt32(&f.calls, 1) == 1 {
		return valueobject.ModelDatabase{}, errors.New("down")
	}
	return f.db, nil
}

var _ dservice.ModelDatabaseFetcher = (*flakyFetcher)(nil)

// Run retries a refresh that stored nothing after retryInterval; the
// retried snapshot is what Resolve serves.
func TestRunRetriesFailedRefresh(t *testing.T) {
	store := &memStore{}
	fetcher := &flakyFetcher{db: snapshot()}
	svc := New(Deps{Store: store, Fetcher: fetcher})
	svc.retry = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if match, _ := svc.Resolve(context.Background(), "gpt-6-sol"); match == "gpt-6-sol" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("retry never stored a snapshot Resolve could see")
		}
		time.Sleep(time.Millisecond)
	}
}

package appconversation

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// parkedStore holds the first config Read after it has loaded the file's
// bytes, so a test can keep one refresh's snapshot in flight while a newer
// reload publishes. Later reads pass straight through.
type parkedStore struct {
	inner   config.Store
	parked  chan struct{}
	release chan struct{}
	gated   atomic.Bool
}

func (s *parkedStore) Read(path string) ([]byte, error) {
	if s.gated.CompareAndSwap(false, true) {
		raw, err := s.inner.Read(path)
		close(s.parked)
		<-s.release
		return raw, err
	}
	return s.inner.Read(path)
}

func (s *parkedStore) WriteAtomic(path string, raw []byte) error {
	return s.inner.WriteAtomic(path, raw)
}

func (s *parkedStore) Exists(path string) (bool, error) {
	return s.inner.Exists(path)
}

// A refresh whose read was parked on an older snapshot must not publish it
// over a newer reload: the generation check sends it back to re-read, so the
// last publish always carries the newest file.
func TestRefreshConfigDoesNotPublishAnOlderRead(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeModelsThreadsEffort(t, cfgPath, "max")

	app := fixtureWithConfig(t, cfgPath)
	store := &parkedStore{
		inner:   app.configStore,
		parked:  make(chan struct{}),
		release: make(chan struct{}),
	}
	app.configStore = store
	release := sync.OnceFunc(func() { close(store.release) })
	t.Cleanup(release)

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.refreshConfig()
	}()

	<-store.parked

	// The parked refresh holds the file's "max" snapshot; a second reload
	// reads "low" and publishes it while the first is still in flight.
	writeModelsThreadsEffort(t, cfgPath, "low")
	app.refreshConfig()
	if got := app.depsSnapshot().ThreadsEffort; got != enum.EffortLow {
		t.Fatalf("thread effort after the newer reload = %q, want low", got)
	}

	release()
	<-done

	if got := app.depsSnapshot().ThreadsEffort; got != enum.EffortLow {
		t.Fatalf("thread effort after the parked read = %q, want low", got)
	}
}

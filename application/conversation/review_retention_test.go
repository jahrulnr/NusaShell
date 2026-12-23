package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The sweep's delete closure is the idle-guarded DeleteReport against real
// storage: an expired review room with no work goes, a busy one is refused
// — its running turn is not canceled — and an ordinary room of the same
// age is never offered to the delete at all.
func TestCleanupReviewRoomsIdleGuardedDelete(t *testing.T) {
	release := make(chan struct{})
	var gate atomic.Bool
	entered := make(chan struct{})
	var enteredOnce sync.Once
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, func(w http.ResponseWriter, r *http.Request) {
		if gate.Load() {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		okHandler(w, r)
	}, nil)
	ctx := t.Context()

	save := func(id, reviewOf string) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if reviewOf != "" {
			if err := conv.SetReviewOf(reviewOf); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	save("idle-review", "conv:c_src")
	save("busy-review", "conv:c_src")
	save("ordinary", "")

	// Every room is older than the retention age before its first turn:
	// the sends below preserve the stored creation time, and age alone
	// must not make the ordinary room eligible.
	old := time.Now().Add(-48 * time.Hour)
	for _, id := range []string{"idle-review", "busy-review", "ordinary"} {
		backdateRoomCreated(t, dir, id, old)
	}

	if _, err := app.Send(ctx, "idle-review", "gw1", "m1", "idle", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "ordinary", "gw1", "m1", "plain", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	gate.Store(true)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "busy-review", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered: // the busy room is provably holding its upstream
	case <-time.After(10 * time.Second):
		t.Fatal("busy send did not reach the upstream")
	}

	err := appskill.CleanupReviewRooms(ctx, app.deps.Convs, func(delCtx context.Context, id string) error {
		_, derr := app.DeleteReport(delCtx, id, true)
		return derr
	}, time.Now())
	if err == nil {
		t.Fatal("the busy room's refusal must surface")
	}
	if !strings.Contains(err.Error(), "busy-review") {
		t.Fatalf("sweep error must name the refused room: %v", err)
	}
	if _, err := app.deps.Convs.Load(ctx, "idle-review"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("idle expired review must be gone: %v", err)
	}
	if _, err := app.deps.Convs.Load(ctx, "busy-review"); err != nil {
		t.Fatalf("busy review must remain: %v", err)
	}
	if _, err := app.deps.Convs.Load(ctx, "ordinary"); err != nil {
		t.Fatalf("ordinary room must remain: %v", err)
	}

	// The refused delete did not cancel the running job: releasing the
	// upstream lets it finish cleanly.
	close(release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("busy send after release: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("busy send did not finish after release")
	}
	waitIdle(t, app, "busy-review")
}

// backdateRoomCreated rewrites a scratch room's meta.json creation time.
// The store stamps CreatedAt at first save and offers no backdate path;
// the sweep reads the field through the same Info projection production
// does, so the test writes the value the format already carries. Later
// saves preserve it.
func backdateRoomCreated(t *testing.T, root, convID string, at time.Time) {
	t.Helper()
	path := filepath.Join(root, convID, "meta.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	meta["createdAt"] = at.UTC().Format(time.RFC3339Nano)
	out, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

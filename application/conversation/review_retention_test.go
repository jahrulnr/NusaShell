package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The sweep's delete closure is the idle-guarded DeleteReport against real
// storage: an expired skill room — review or builder — with no work goes,
// a busy one is refused — its running turn is not canceled — and an
// ordinary room of the same age is never offered to the delete at all.
func TestCleanupSkillRoomsIdleGuardedDelete(t *testing.T) {
	release := make(chan struct{})
	var gate atomic.Bool
	entered := make(chan struct{}, 2)
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, func(w http.ResponseWriter, r *http.Request) {
		if gate.Load() {
			entered <- struct{}{}
			<-release
		}
		okHandler(w, r)
	}, nil)
	ctx := t.Context()

	save := func(id string, mark func(*aggregate.Conversation) error) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if mark != nil {
			if err := mark(conv); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	review := func(c *aggregate.Conversation) error { return c.SetReviewOf("conv:c_src") }
	build := func(c *aggregate.Conversation) error {
		b, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
		if err != nil {
			return err
		}
		return c.SetBuild(b)
	}
	save("idle-review", review)
	save("busy-review", review)
	save("idle-build", build)
	save("busy-build", build)
	save("ordinary", nil)

	// Every room is older than the retention age before its first turn:
	// the sends below preserve the stored creation time, and age alone
	// must not make the ordinary room eligible.
	old := time.Now().Add(-48 * time.Hour)
	for _, id := range []string{"idle-review", "busy-review", "idle-build", "busy-build", "ordinary"} {
		backdateRoomCreated(t, dir, id, old)
	}

	if _, err := app.Send(ctx, "idle-review", "gw1", "m1", "idle", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "idle-build", "gw1", "m1", "idle build", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "ordinary", "gw1", "m1", "plain", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	gate.Store(true)
	sent := make(chan error, 2)
	go func() {
		_, err := app.Send(ctx, "busy-review", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	go func() {
		_, err := app.Send(ctx, "busy-build", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-entered: // the busy rooms are provably holding their upstream
		case <-time.After(10 * time.Second):
			t.Fatal("busy sends did not reach the upstream")
		}
	}

	err := appskill.CleanupSkillRooms(ctx, app.deps.Convs, emptyBuildOutcomes{}, func(delCtx context.Context, id string) error {
		_, derr := app.DeleteReport(delCtx, id, true)
		return derr
	}, time.Now())
	if err == nil {
		t.Fatal("the busy rooms' refusal must surface")
	}
	for _, id := range []string{"busy-review", "busy-build"} {
		if !strings.Contains(err.Error(), id) {
			t.Fatalf("sweep error must name the refused room %s: %v", id, err)
		}
	}
	for _, id := range []string{"idle-review", "idle-build"} {
		if _, err := app.deps.Convs.Load(ctx, id); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("idle expired skill room %s must be gone: %v", id, err)
		}
	}
	for _, id := range []string{"busy-review", "busy-build", "ordinary"} {
		if _, err := app.deps.Convs.Load(ctx, id); err != nil {
			t.Fatalf("room %s must remain: %v", id, err)
		}
	}

	// The refused deletes did not cancel the running jobs: releasing the
	// upstream lets them finish cleanly.
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-sent:
			if err != nil {
				t.Fatalf("busy send after release: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("busy send did not finish after release")
		}
	}
	waitIdle(t, app, "busy-review")
	waitIdle(t, app, "busy-build")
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

// emptyBuildOutcomes is the sweep's outcome store with no rows: every
// builder room reads as having submitted nothing, so the day applies.
type emptyBuildOutcomes struct{}

func (emptyBuildOutcomes) Record(context.Context, drepo.SkillBuildOutcome) error { return nil }
func (emptyBuildOutcomes) All(context.Context) (map[string]drepo.SkillBuildOutcome, error) {
	return map[string]drepo.SkillBuildOutcome{}, nil
}
func (emptyBuildOutcomes) Prune(context.Context, []string, time.Time) error { return nil }

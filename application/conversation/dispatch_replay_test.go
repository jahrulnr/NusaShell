package appconversation

import (
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// An automation input accepted while the room is busy survives a restart:
// the replayed line carries the full dispatch record.
func TestAutomationDispatchSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_auto", "gw1", "m1", "seed room", nil, appjob.SendOptions{Origin: origin(enum.TurnOriginWeb)}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_auto")
	dispatch := valueobject.NewAutomationDispatch("au_9", "WEC CVE watch")
	if _, err := app.Enqueue(ctx, "c_auto", "gw1", "m1", "run the watch", nil, appjob.SendOptions{
		Origin: origin(enum.TurnOriginAutomation), Dispatch: &dispatch, AutomationWorkspace: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	release()

	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	restarted.InputSweep(ctx)
	waitFor(t, "the replayed automation line", func() bool {
		conv, err := restarted.deps.Convs.Load(ctx, "c_auto")
		if err != nil {
			return false
		}
		for _, m := range conv.Messages() {
			if m.Content() == "run the watch" {
				return m.UserType() == enum.LLMUserTypeDispatch && m.Dispatch().ID == "au_9" && m.Dispatch().Name == "WEC CVE watch"
			}
		}
		return false
	})
}

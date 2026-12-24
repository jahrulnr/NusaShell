package appcontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// flagProjects answers every project id with a project whose local-models
// switch the test set — the fixture stands in for the project repository.
type flagProjects struct {
	drepo.Project
	on  map[string]bool
	ids []string
}

func (p flagProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	proj, err := aggregate.NewProject(id, "P-"+id, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		return nil, err
	}
	if p.on[id] {
		proj.SetLocalModelsOnly(true)
	}
	return proj, nil
}

func (p flagProjects) List(ctx context.Context) ([]aggregate.Project, error) {
	out := make([]aggregate.Project, 0, len(p.ids))
	for _, id := range p.ids {
		proj, err := p.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *proj)
	}
	return out, nil
}

func setupLocal(t *testing.T, projects drepo.Project, infos ...drepo.ConversationInfo) (*App, *fakeRooms, *fakeTurns, *fakeQueue) {
	t.Helper()
	rooms := &fakeRooms{msgs: map[string][]entity.Message{}, named: map[string]string{}, infos: infos}
	turns := &fakeTurns{runs: make(chan run, 8), busy: map[string]bool{}, rooms: rooms}
	queue := &fakeQueue{}
	queue.onIdle = func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
		_, _, _ = turns.Run(context.Background(), convID, "", "", text, attachments, opts, nil)
	}
	queue.canStart = func(convID string) bool { return !turns.Busy(convID) }
	outputsRoot := t.TempDir()
	for _, i := range infos {
		if err := os.MkdirAll(filepath.Join(outputsRoot, i.ID), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outputs, err := repoconversation.NewToolOutputRepository(outputsRoot)
	if err != nil {
		t.Fatal(err)
	}
	app := New(context.Background(), rooms, turns, nil, queue, &fakeSteers{}, nil, projects, nil, nil, outputs, nil, nil, nil)
	app.UseThreadDefault(func() (ThreadDefault, error) { return ThreadDefault{Provider: "prov", Model: "m1"}, nil })
	app.UseWorkerDefault(func() (WorkerDefault, error) { return WorkerDefault{Provider: "prov", Model: "m1"}, nil })
	return app, rooms, turns, queue
}

func localFixture(t *testing.T) (*App, *fakeRooms, *fakeTurns, *fakeQueue) {
	t.Helper()
	projects := flagProjects{on: map[string]bool{"p_on": true}, ids: []string{"p_on", "p_off"}}
	return setupLocal(t, projects,
		drepo.ConversationInfo{ID: "c_out", Title: "Outside", ProviderID: "prov", ModelID: "m1"},
		drepo.ConversationInfo{ID: "c_in", Title: "Inside", ProjectID: "p_on"},
		drepo.ConversationInfo{ID: "c_in2", Title: "Inside two", ProjectID: "p_on"},
		drepo.ConversationInfo{ID: "c_off", Title: "Off project", ProjectID: "p_off"},
	)
}

func threadIDs(t *testing.T, out map[string]any) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	for _, th := range out["threads"].([]Thread) {
		ids[th.ID] = true
	}
	return ids
}

func wantCode(t *testing.T, err error, status int, text string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want refusal %d %q, got nil", status, text)
	}
	ae := apperror.As(err)
	if ae.StatusCode() != status || ae.Code() != "local_models_only" || ae.Error() != text {
		t.Fatalf("err = %v (status %d code %q msg %q), want %d local_models_only %q", err, ae.StatusCode(), ae.Code(), ae.Error(), status, text)
	}
}

func TestLocalOnlyListHidesRoomsFromOutsideCaller(t *testing.T) {
	app, rooms, _, _ := localFixture(t)
	rooms.add("c_in", enum.RoleUser, "secret")

	out, err := app.List(context.Background(), "c_out", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	ids := threadIDs(t, out)
	for _, hidden := range []string{"c_in", "c_in2"} {
		if ids[hidden] {
			t.Fatalf("outside caller listed %s: %v", hidden, ids)
		}
	}
	for _, shown := range []string{"c_out", "c_off"} {
		if !ids[shown] {
			t.Fatalf("outside caller lost %s: %v", shown, ids)
		}
	}

	// A caller inside the rule sees every room, switched-on or not.
	out, err = app.List(context.Background(), "c_in", ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	ids = threadIDs(t, out)
	for _, want := range []string{"c_out", "c_in", "c_in2", "c_off"} {
		if !ids[want] {
			t.Fatalf("inside caller lost %s: %v", want, ids)
		}
	}
}

func TestLocalOnlyContentCallsRefuseOutsideAllowInside(t *testing.T) {
	app, rooms, _, _ := localFixture(t)
	ctx := context.Background()
	rooms.add("c_in", enum.RoleUser, "secret words")
	rooms.add("c_in", enum.RoleAssistant, "secret reply")

	readText := "This thread belongs to a project that uses local models only. Only threads under the same rule can read it."
	if _, err := app.Read(ctx, "c_out", ReadInput{Thread: "c_in"}); true {
		wantCode(t, err, 403, readText)
	}
	if _, err := app.Wait(ctx, "c_out", WaitInput{Thread: "c_in", Timeout: 1}); true {
		wantCode(t, err, 403, readText)
	}
	if _, err := app.Search(ctx, "c_out", SearchInput{Query: "secret", Thread: "c_in"}); true {
		wantCode(t, err, 403, readText)
	}
	if _, err := app.Export(ctx, "c_out", ExportInput{Thread: "c_in"}); true {
		wantCode(t, err, 403, readText)
	}
	if _, err := app.Export(ctx, "c_out", ExportInput{Project: "p_on"}); true {
		wantCode(t, err, 403, readText)
	}
	// The switched-off project exports as before.
	if _, err := app.Export(ctx, "c_out", ExportInput{Project: "p_off"}); err != nil {
		t.Fatalf("off-project export refused: %v", err)
	}

	// Inside callers read across the boundary: content comes in, it does
	// not leave.
	if _, err := app.Read(ctx, "c_in2", ReadInput{Thread: "c_in"}); err != nil {
		t.Fatalf("inside read refused: %v", err)
	}
	if _, err := app.Read(ctx, "c_in", ReadInput{Thread: "c_out"}); err != nil {
		t.Fatalf("inside read of outside room refused: %v", err)
	}
	// A room in the switched-off project is outside the rule too.
	if _, err := app.Read(ctx, "c_off", ReadInput{Thread: "c_in"}); true {
		wantCode(t, err, 403, readText)
	}
}

func TestLocalOnlySearchSkipsSwitchedRooms(t *testing.T) {
	app, rooms, _, _ := localFixture(t)
	ctx := context.Background()
	rooms.add("c_in", enum.RoleAssistant, "needle inside")
	rooms.add("c_out", enum.RoleAssistant, "needle outside")

	out, err := app.Search(ctx, "c_out", SearchInput{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range out["hits"].([]Hit) {
		if h.ThreadID == "c_in" || h.ThreadID == "c_in2" {
			t.Fatalf("outside search hit a switched-on room: %+v", h)
		}
	}
	found := false
	for _, h := range out["hits"].([]Hit) {
		found = found || h.ThreadID == "c_out"
	}
	if !found {
		t.Fatalf("outside search lost the outside room: %+v", out["hits"])
	}

	out, err = app.Search(ctx, "c_in", SearchInput{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, h := range out["hits"].([]Hit) {
		found = found || h.ThreadID == "c_in"
	}
	if !found {
		t.Fatalf("inside search lost its own room: %+v", out["hits"])
	}
}

func TestLocalOnlySendDirections(t *testing.T) {
	app, _, turns, queue := localFixture(t)
	ctx := context.Background()
	writeText := "This project uses local models only, so its content can only go to threads under the same rule."

	// Inside → outside and inside → off-project are refused before anything
	// is queued or sent.
	if _, err := app.Send(ctx, "c_in", SendInput{Thread: "c_out", Text: "take this"}); true {
		wantCode(t, err, 403, writeText)
	}
	if _, err := app.Send(ctx, "c_in", SendInput{Thread: "c_off", Text: "take this"}); true {
		wantCode(t, err, 403, writeText)
	}
	queue.mu.Lock()
	deferred := len(queue.enqueued)
	queue.mu.Unlock()
	if deferred != 0 {
		t.Fatalf("refused sends still queued: %v", queue.enqueued)
	}

	// Inside → inside (same or another switched-on project) is fine.
	if _, err := app.Send(ctx, "c_in", SendInput{Thread: "c_in2", Text: "share"}); err != nil {
		t.Fatalf("inside send refused: %v", err)
	}
	select {
	case r := <-turns.runs:
		if !strings.Contains(r.text, "share") || r.conv != "c_in2" {
			t.Fatalf("unexpected run: %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the admitted send never ran")
	}
	// Outside → inside is fine: content enters the rule, it does not leave.
	if _, err := app.Send(ctx, "c_out", SendInput{Thread: "c_in", Text: "hello"}); err != nil {
		t.Fatalf("outside send into the rule refused: %v", err)
	}
	select {
	case r := <-turns.runs:
		if !strings.Contains(r.text, "hello") || r.conv != "c_in" {
			t.Fatalf("unexpected run: %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the admitted send never ran")
	}
}

func TestLocalOnlySpawnRules(t *testing.T) {
	app, rooms, turns, _ := localFixture(t)
	ctx := context.Background()
	writeText := "This project uses local models only, so its content can only go to threads under the same rule."

	// A worker is its parent's arm: inside the rule it joins the parent's
	// project, so the brief it carries stays under it.
	out, err := app.Spawn(ctx, "c_in", SpawnInput{Prompt: "survey", Lifecycle: "worker", Group: "g"})
	if err != nil {
		t.Fatalf("worker spawn refused: %v", err)
	}
	thread := out["thread"].(Thread)
	if thread.ProjectID != "p_on" {
		t.Fatalf("worker project = %q, want p_on", thread.ProjectID)
	}
	select {
	case r := <-turns.runs:
		if r.project != "p_on" {
			t.Fatalf("worker run project = %q, want p_on", r.project)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker spawn never ran")
	}

	// A thread spawn from inside must land in a room under the rule.
	if _, err := app.Spawn(ctx, "c_in", SpawnInput{Prompt: "new thread"}); true {
		wantCode(t, err, 403, writeText)
	}
	if _, err := app.Spawn(ctx, "c_in", SpawnInput{Prompt: "new thread", Project: "p_off"}); true {
		wantCode(t, err, 403, writeText)
	}
	out, err = app.Spawn(ctx, "c_in", SpawnInput{Prompt: "new thread", Project: "p_on", Title: "Inner"})
	if err != nil {
		t.Fatalf("inside spawn into the rule refused: %v", err)
	}
	if out["thread"].(Thread).ProjectID != "p_on" {
		t.Fatalf("spawned thread project = %q", out["thread"].(Thread).ProjectID)
	}
	<-turns.runs

	// An outside caller may still open a room inside the rule.
	_, err = app.Spawn(ctx, "c_out", SpawnInput{Prompt: "join", Project: "p_on", Title: "Joined"})
	if err != nil {
		t.Fatalf("outside spawn into the rule refused: %v", err)
	}
	<-turns.runs

	// With every project off the spawn is what it was: no project bound.
	rooms.mu.Lock()
	for i := range rooms.infos {
		if rooms.infos[i].ID == "c_out" {
			rooms.infos[i].ProjectID = ""
		}
	}
	rooms.mu.Unlock()
	offProjects := flagProjects{on: map[string]bool{}, ids: []string{"p_on"}}
	app2, _, turns2, _ := setupLocal(t, offProjects,
		drepo.ConversationInfo{ID: "c_out", Title: "Outside", ProviderID: "prov", ModelID: "m1"},
	)
	out, err = app2.Spawn(ctx, "c_out", SpawnInput{Prompt: "plain", Title: "Plain"})
	if err != nil {
		t.Fatalf("off-path spawn refused: %v", err)
	}
	if out["thread"].(Thread).ProjectID != "" {
		t.Fatalf("off-path spawn bound a project: %+v", out["thread"])
	}
	select {
	case r := <-turns2.runs:
		if r.project != "" {
			t.Fatalf("off-path run carried project %q", r.project)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("off-path spawn never ran")
	}
	_ = turns
	_ = rooms
}

func TestWorkerSettlementStaysInsideTheRule(t *testing.T) {
	projects := flagProjects{on: map[string]bool{"p_on": true}, ids: []string{"p_on"}}
	app, rooms, turns, queue := setupLocal(t, projects,
		drepo.ConversationInfo{ID: "c_parent", Title: "Parent", ProviderID: "prov", ModelID: "m1"},
		drepo.ConversationInfo{ID: "c_worker", Title: "Worker", ProjectID: "p_on", WorkerOf: "c_parent"},
	)
	rooms.add("c_worker", enum.RoleUser, "task")
	rooms.add("c_worker", enum.RoleAssistant, "SECRET RESULT")

	app.WorkerSettled("c_worker", nil, true)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		queue.mu.Lock()
		n := len(queue.enqueued)
		queue.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if len(queue.enqueued) != 1 {
		t.Fatalf("settlements queued = %v", queue.enqueued)
	}
	if strings.Contains(queue.enqueued[0], "SECRET RESULT") || strings.Contains(queue.enqueued[0], `Worker "`) {
		t.Fatalf("settlement leaked worker content to an outside parent: %q", queue.enqueued[0])
	}
	if !strings.Contains(queue.enqueued[0], "settled") {
		t.Fatalf("settlement lost its notice: %q", queue.enqueued[0])
	}
	select {
	case <-turns.runs:
	case <-time.After(2 * time.Second):
	}
}

func TestWorkerSettlementReachesParentUnderTheRule(t *testing.T) {
	projects := flagProjects{on: map[string]bool{"p_on": true}, ids: []string{"p_on"}}
	app, rooms, _, queue := setupLocal(t, projects,
		drepo.ConversationInfo{ID: "c_parent", Title: "Parent", ProjectID: "p_on", ProviderID: "prov", ModelID: "m1"},
		drepo.ConversationInfo{ID: "c_worker", Title: "Worker", ProjectID: "p_on", WorkerOf: "c_parent"},
	)
	rooms.add("c_worker", enum.RoleUser, "task")
	rooms.add("c_worker", enum.RoleAssistant, "the result")

	app.WorkerSettled("c_worker", nil, true)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		queue.mu.Lock()
		n := len(queue.enqueued)
		queue.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if len(queue.enqueued) != 1 || !strings.Contains(queue.enqueued[0], "the result") {
		t.Fatalf("settlement inside the rule lost its content: %v", queue.enqueued)
	}
}

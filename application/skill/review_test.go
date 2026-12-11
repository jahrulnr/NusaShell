package skill

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// reviewConvs is the pass's conversation store: Load and LoadAt over a
// fixed set of rooms. LoadAt ignores the requested range — the fixtures'
// histories are shorter than the window the pass asks for.
type reviewConvs struct {
	drepo.Conversation
	mu    sync.Mutex
	rooms map[string]*aggregate.Conversation
}

func newReviewConvs() *reviewConvs {
	return &reviewConvs{rooms: map[string]*aggregate.Conversation{}}
}

func (f *reviewConvs) add(c *aggregate.Conversation) { f.rooms[c.ID()] = c }

func (f *reviewConvs) Load(_ context.Context, id string) (*aggregate.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.rooms[id]
	if !ok {
		return nil, fmt.Errorf("no such conversation %s", id)
	}
	return c, nil
}

func (f *reviewConvs) LoadAt(_ context.Context, id string, _, _ int) ([]entity.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.rooms[id]
	if !ok {
		return nil, fmt.Errorf("no such conversation %s", id)
	}
	return c.Messages(), nil
}

// reviewStates is the cadence store: rows plus the room→scope index, with
// the claim's live-window rule the SQL implements.
type reviewStates struct {
	mu        sync.Mutex
	rows      map[string]drepo.SkillReviewState
	roomScope map[string]string
}

func newReviewStates() *reviewStates {
	return &reviewStates{rows: map[string]drepo.SkillReviewState{}, roomScope: map[string]string{}}
}

func (f *reviewStates) Get(_ context.Context, scope string) (drepo.SkillReviewState, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.rows[scope]
	return st, ok, nil
}

func (f *reviewStates) List(_ context.Context) ([]drepo.SkillReviewState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]drepo.SkillReviewState, 0, len(f.rows))
	for _, st := range f.rows {
		out = append(out, st)
	}
	return out, nil
}

func (f *reviewStates) Save(_ context.Context, st drepo.SkillReviewState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[st.Scope] = st
	if st.RoomID != "" {
		f.roomScope[st.RoomID] = st.Scope
	}
	return nil
}

func (f *reviewStates) ClaimInFlight(_ context.Context, scope string, now, until time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.rows[scope]
	if st.InFlightUntil.After(now) {
		return false, nil
	}
	st.InFlightUntil = until
	f.rows[scope] = st
	return true, nil
}

func (f *reviewStates) RoomScope(_ context.Context, convID string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	scope, ok := f.roomScope[convID]
	return scope, ok, nil
}

func (f *reviewStates) row(scope string) drepo.SkillReviewState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[scope]
}

// reviewProjects answers one project or nothing.
type reviewProjects struct {
	drepo.Project
	p   *aggregate.Project
	err error
}

func (f reviewProjects) Get(context.Context, string) (*aggregate.Project, error) {
	if f.p == nil {
		return nil, errors.New("no such project")
	}
	return f.p, f.err
}

// reviewLaunch records every request and can gate the pass: block holds the
// turn open until the test releases it, roomMsgs are appended to the review
// room before the launch answers — the agent's work the result scan reads.
type reviewLaunch struct {
	mu        sync.Mutex
	reqs      []ReviewLaunch
	block     chan struct{}
	err       error
	roomMsgs  []entity.Message
	convs     *reviewConvs
	states    *reviewStates
	newRoomID string
}

func (l *reviewLaunch) launch(_ context.Context, req ReviewLaunch) (string, error) {
	l.mu.Lock()
	l.reqs = append(l.reqs, req)
	l.mu.Unlock()
	if l.block != nil {
		<-l.block
	}
	if l.err != nil {
		return "", l.err
	}
	roomID := req.ConvID
	if roomID == "" {
		c, err := aggregate.NewConversation("")
		if err != nil {
			return "", err
		}
		c.SetTitle(req.Title)
		if req.Project != "" {
			_ = c.SetProject(req.Project)
		}
		c.SetWorkspace(req.Workspace)
		l.convs.add(c)
		roomID = c.ID()
	}
	if c, err := l.convs.Load(context.Background(), roomID); err == nil {
		for _, m := range l.roomMsgs {
			// The pass reads only messages newer than the trigger — the
			// scripted work lands "now", inside that window.
			m.SetCreatedAt(time.Now())
			c.Append(m)
		}
	}
	return roomID, nil
}

func (l *reviewLaunch) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.reqs)
}

func (l *reviewLaunch) last() ReviewLaunch {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reqs[len(l.reqs)-1]
}

// reviewCalls is the telemetry read the log line's token sums come from.
type reviewCalls struct {
	drepo.ModelCalls
	rows []valueobject.ModelCall
}

func (f reviewCalls) List(_ context.Context, q drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	var out []valueobject.ModelCall
	for _, c := range f.rows {
		if c.ConversationID != q.Filter.ConversationID {
			continue
		}
		if !c.At.Before(q.From) {
			out = append(out, c)
		}
	}
	return out, nil
}

// reviewDeps wires a pass over the fakes; cadence is the trigger knob.
func reviewDeps(convs *reviewConvs, states *reviewStates, launch ReviewLauncher, cadence func() int) ReviewDeps {
	return ReviewDeps{
		Convs:        convs,
		Projects:     reviewProjects{},
		State:        states,
		Calls:        nil,
		Fallback:     "/fallback",
		Launch:       launch,
		Resolve:      func(context.Context) (string, string, error) { return "prov", "model", nil },
		Instructions: "Review {{scope}} after {{iterations}} calls.\n{{evidence}}",
		Cadence:      cadence,
		Now:          func() time.Time { return time.Now() },
	}
}

func cadence15() int { return 15 }

// workRoom is a source room holding owner line + n tool-call rounds, all
// finished, the newest owner line last so the turn reads eligible.
func workRoom(t *testing.T, convID string, projectID string, calls int, at time.Time) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	if projectID != "" {
		if err := c.SetProject(projectID); err != nil {
			t.Fatal(err)
		}
	}
	msgs := []entity.Message{
		newMsg(t, "m1", enum.RoleUser, "work the method"),
		originRecord(t, "o1", "web"),
	}
	for i := 0; i < calls; i++ {
		msgs = append(msgs, callRound(t, fmt.Sprintf("a%d", i), "search", "hits", false))
	}
	msgs = append(msgs, finalReply(t, "z", "done"))
	for _, m := range msgs {
		m.SetCreatedAt(at)
		c.Append(m)
	}
	return c
}

// waitPass polls the scope's row until the pass clears its claim — the
// finish write is the completion signal.
func waitPass(t *testing.T, states *reviewStates, scope string) drepo.SkillReviewState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := states.row(scope)
		if st.LastResult != "" && !st.InFlightUntil.After(time.Now()) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("pass for %s never finished: %+v", scope, states.row(scope))
	return drepo.SkillReviewState{}
}

func TestReviewTriggerBelowCadenceCountsAndWaits(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 3, now)
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)

	if launch.count() != 0 {
		t.Fatalf("launched %d passes under cadence", launch.count())
	}
	st := states.row("conv:" + conv.ID())
	if st.Iterations != 3 {
		t.Fatalf("iterations = %d, want 3", st.Iterations)
	}
	if st.LastResult != "" {
		t.Fatalf("last_result = %q before any pass", st.LastResult)
	}
}

func TestReviewTriggerAtCadenceLaunchesExactlyOnePass(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 15, now)
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if launch.count() != 1 {
		t.Fatalf("launched %d passes at cadence, want 1", launch.count())
	}
	if st.LastResult != reviewResultNone {
		t.Fatalf("result = %q, want none", st.LastResult)
	}
	if st.RoomID == "" {
		t.Fatal("state never learned the review room id")
	}
	if st.LastPassAt.IsZero() {
		t.Fatal("last_pass_at never recorded")
	}
	req := launch.last()
	if req.Title != "Skill review — workspace" {
		t.Fatalf("room title = %q", req.Title)
	}
	if req.Project != "" {
		t.Fatalf("unscoped room got project %q", req.Project)
	}
	if !strings.Contains(req.Message, "Review ") || !strings.Contains(req.Message, "owner #m1") {
		t.Fatalf("brief missing instructions or evidence:\n%s", req.Message[:min(300, len(req.Message))])
	}
}

func TestReviewTriggerTwoSimultaneousClaimsLaunchOnePass(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	gate := make(chan struct{})
	launch := &reviewLaunch{convs: convs, states: states, block: gate}
	now := time.Now()
	conv := workRoom(t, "", "", 15, now)
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	// Wait until the first pass holds the claim, then fire a second trigger.
	deadline := time.Now().Add(2 * time.Second)
	for states.row("conv:" + conv.ID()).InFlightUntil.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("first pass never claimed the scope")
		}
		time.Sleep(2 * time.Millisecond)
	}
	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	// A second trigger while the claim is held must not launch — the count
	// is only deterministic once the held pass has finished.
	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	close(gate)
	waitPass(t, states, "conv:"+conv.ID())
	if launch.count() != 1 {
		t.Fatalf("launched %d passes for one claim window, want 1", launch.count())
	}
}

func TestReviewTriggerCountsOnlyIterationsSinceLastPass(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	old := time.Now().Add(-time.Hour)
	conv := workRoom(t, "", "", 10, old)
	convs.add(conv)
	scope := "conv:" + conv.ID()
	states.rows[scope] = drepo.SkillReviewState{Scope: scope, LastPassAt: old.Add(30 * time.Minute)}
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	if launch.count() != 0 {
		t.Fatal("launched a pass over iterations older than the last pass")
	}
	if got := states.row(scope).Iterations; got != 0 {
		t.Fatalf("iterations = %d, want 0 — every call predates last_pass_at", got)
	}
}

func TestReviewTriggerSkipsEventOriginAndReviewRooms(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 15, now)
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	scope := "conv:" + conv.ID()

	// An event-origin turn — what the review room's own passes produce —
	// is never eligible, so a review room cannot feed the cadence.
	ReviewTrigger(context.Background(), deps, conv.ID(), valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "skill_review"})
	if launch.count() != 0 {
		t.Fatal("an event-origin turn triggered a pass")
	}

	// Belt and suspenders: a room the state names as a review room is
	// refused before any gate runs, whatever origin its turn claims.
	states.roomScope["review-room-1"] = scope
	reviewRoom := workRoom(t, "review-room-1", "", 15, now)
	convs.add(reviewRoom)
	ReviewTrigger(context.Background(), deps, reviewRoom.ID(), webTurn)
	if launch.count() != 0 {
		t.Fatal("a review room's own turn triggered a pass")
	}
}

func TestReviewTriggerDisabledAtZeroCadence(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 50, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, func() int { return 0 })

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	if launch.count() != 0 {
		t.Fatal("cadence 0 launched a pass")
	}
	if len(states.rows) != 0 {
		t.Fatalf("cadence 0 wrote state: %+v", states.rows)
	}
}

func TestReviewPassResultApplied(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	manageOut := callRound(t, "rm1", "skill_manage", "skill change applied: deploy-notes (create)\nchange: sprop_abc\ndigest: d1", false)
	launch := &reviewLaunch{convs: convs, states: states, roomMsgs: []entity.Message{manageOut}}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultApplied {
		t.Fatalf("result = %q, want applied", st.LastResult)
	}
	if st.LastChangeID != "sprop_abc" {
		t.Fatalf("change id = %q, want sprop_abc", st.LastChangeID)
	}
}

func TestReviewPassResultRejectedCarriesTheReason(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	manageOut := callRound(t, "rm1", "skill_manage", "skill change refused:\n- evidence-cited: the call cites nothing the pass ran\n- note: retry", false)
	launch := &reviewLaunch{convs: convs, states: states, roomMsgs: []entity.Message{manageOut}}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultRejected {
		t.Fatalf("result = %q, want rejected", st.LastResult)
	}
	if !strings.Contains(st.LastReason, "evidence-cited") {
		t.Fatalf("reason = %q, want the violation", st.LastReason)
	}
}

func TestReviewPassResultUnavailableOnLaunchError(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states, err: errors.New("no provider bound")}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultUnavailable {
		t.Fatalf("result = %q, want unavailable", st.LastResult)
	}
	if !strings.Contains(st.LastReason, "no provider bound") {
		t.Fatalf("reason = %q", st.LastReason)
	}
	if st.InFlightUntil.After(time.Now()) {
		t.Fatal("claim never released after a failed pass")
	}
}

func TestReviewPassResultUnavailableWhenTheRoomCannotBeRead(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	// The launch answers a room id the store does not hold — the pass ran,
	// but its record cannot be read, so the outcome is unavailable, not none.
	launch := func(context.Context, ReviewLaunch) (string, error) { return "c_ghost", nil }
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultUnavailable {
		t.Fatalf("result = %q, want unavailable", st.LastResult)
	}
	if !strings.Contains(st.LastReason, "could not be read") {
		t.Fatalf("reason = %q", st.LastReason)
	}
}

func TestReviewPassAppliedWinsOverRefused(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	refused := callRound(t, "rm1", "skill_manage", "skill change refused:\n- evidence-cited: nothing", false)
	applied := callRound(t, "rm2", "skill_manage", "skill change applied: x (patch)\nchange: sprop_9\ndigest: d", false)
	launch := &reviewLaunch{convs: convs, states: states, roomMsgs: []entity.Message{refused, applied}}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())
	if st.LastResult != reviewResultApplied || st.LastChangeID != "sprop_9" {
		t.Fatalf("result = %q change = %q, want applied/sprop_9", st.LastResult, st.LastChangeID)
	}
}

func TestReviewPassReusesTheRecordedRoom(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	scope := "conv:" + conv.ID()
	room, err := aggregate.NewConversation("review-room")
	if err != nil {
		t.Fatal(err)
	}
	convs.add(room)
	states.rows[scope] = drepo.SkillReviewState{Scope: scope, RoomID: room.ID()}
	states.roomScope[room.ID()] = scope
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitPass(t, states, scope)

	req := launch.last()
	if req.ConvID != room.ID() {
		t.Fatalf("launch went to %q, want the recorded room %q", req.ConvID, room.ID())
	}
	if req.Title != "" || req.Project != "" {
		t.Fatalf("an existing room got creation fields: %+v", req)
	}
}

func TestReviewPassOpensAFreshRoomWhenTheRecordedOneIsGone(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	scope := "conv:" + conv.ID()
	states.rows[scope] = drepo.SkillReviewState{Scope: scope, RoomID: "c_deleted"}
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, scope)

	if st.RoomID == "" || st.RoomID == "c_deleted" {
		t.Fatalf("room id = %q, want a fresh room", st.RoomID)
	}
	if req := launch.last(); req.ConvID != "" {
		t.Fatalf("launch reused the deleted room id %q", req.ConvID)
	}
}

func TestReviewPassProjectScopeNamesProjectAndTitle(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	p, err := aggregate.NewProject("alpha", "Alpha", []string{"/work/alpha"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conv := workRoom(t, "", p.ID(), 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Projects = reviewProjects{p: p}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, p.ID())

	req := launch.last()
	if req.Project != p.ID() {
		t.Fatalf("project = %q, want %q", req.Project, p.ID())
	}
	if req.Title != "Skill review — Alpha" {
		t.Fatalf("title = %q, want the project name", req.Title)
	}
	if req.Workspace != "/work/alpha" {
		t.Fatalf("workspace = %q, want the project's primary folder", req.Workspace)
	}
	if st.Label != "Alpha" {
		t.Fatalf("label = %q", st.Label)
	}
}

func TestReviewDigestDropsOldestRoundsUnderCap(t *testing.T) {
	var msgs []entity.Message
	for i := 0; i < 30; i++ {
		msgs = append(msgs, callRound(t, fmt.Sprintf("a%d", i), "search", strings.Repeat("x", 2000), false))
	}
	msgs = append(msgs, newMsg(t, "m1", enum.RoleUser, "keep me"))
	out := reviewDigest(msgs, 8000)
	if !strings.Contains(out, "dropped for size") {
		t.Fatalf("no drop note in digest")
	}
	if !strings.Contains(out, "owner #m1") {
		t.Fatal("the owner line did not survive")
	}
	if len(out) > 12000 {
		t.Fatalf("digest = %d bytes, far over the cap", len(out))
	}
}

func TestReviewIterationsCountsModelCallsOnly(t *testing.T) {
	msgs := []entity.Message{
		originRecord(t, "o1", "web"), // injection — not a model call
		callRound(t, "a1", "search", "ok", false),
		callRound(t, "a2", "read_file", "ok", false),
		newMsg(t, "m1", enum.RoleUser, "hi"),
	}
	if got := reviewIterations(msgs); got != 2 {
		t.Fatalf("iterations = %d, want 2", got)
	}
}

func TestReviewTriggerSkipsNonConversationalRooms(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	for _, mt := range []enum.ModelType{enum.ModelTypeImage, enum.ModelTypeVideo, enum.ModelTypeSpeech} {
		c, err := aggregate.NewConversation("")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetStudio(mt); err != nil {
			t.Fatal(err)
		}
		// Even an eligible-looking finished turn on a studio room is not a
		// conversation the review pass reads.
		c.Append(newMsg(t, "m1", enum.RoleUser, "make an image"))
		c.Append(finalReply(t, "a1", "done"))
		for i := 0; i < 15; i++ {
			c.Append(callRound(t, fmt.Sprintf("a%d", i), "search", "hits", false))
		}
		convs.add(c)
		ReviewTrigger(context.Background(), deps, c.ID(), webTurn)
	}
	if launch.count() != 0 || len(states.rows) != 0 {
		t.Fatalf("a studio room fed the cadence: launches=%d rows=%d", launch.count(), len(states.rows))
	}
}

func TestReviewPassWorkspacePrefersProjectThenRoomThenFallback(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	// A room outside every project binds its own workspace.
	room, err := aggregate.NewConversation("ws-room")
	if err != nil {
		t.Fatal(err)
	}
	room.SetWorkspace("/work/room")
	room.Append(newMsg(t, "m1", enum.RoleUser, "work"))
	room.Append(finalReply(t, "a1", "done"))
	for i := 0; i < 15; i++ {
		room.Append(callRound(t, fmt.Sprintf("a%d", i), "search", "hits", false))
	}
	convs.add(room)
	ReviewTrigger(context.Background(), deps, room.ID(), webTurn)
	waitPass(t, states, "conv:"+room.ID())
	if got := launch.last().Workspace; got != "/work/room" {
		t.Fatalf("workspace = %q, want the room's folder", got)
	}

	// A room with no workspace of its own takes the composition fallback.
	bare := workRoom(t, "", "", 15, time.Now())
	convs.add(bare)
	ReviewTrigger(context.Background(), deps, bare.ID(), webTurn)
	waitPass(t, states, "conv:"+bare.ID())
	if got := launch.last().Workspace; got != "/fallback" {
		t.Fatalf("workspace = %q, want the fallback", got)
	}
}

func TestReviewTriggerReadsOnlyEligibleTurns(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	// A room whose newest owner line has no finished reply yet is not an
	// eligible turn — the count must not run.
	c, err := aggregate.NewConversation("live")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{
		newMsg(t, "m1", enum.RoleUser, "still working"),
		callRound(t, "a1", "search", "ok", false),
		newMsg(t, "m2", enum.RoleUser, "and more"),
	} {
		c.Append(m)
	}
	convs.add(c)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, c.ID(), webTurn)
	if launch.count() != 0 || len(states.rows) != 0 {
		t.Fatal("an unfinished turn fed the cadence")
	}
}

func TestReviewPassLogsTheOutcomeLine(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	var buf bytes.Buffer
	logger := logTo(&buf)
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Log = logger
	deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
		{ConversationID: "", At: time.Now(), Input: 1, Output: 1}, // wrong room — excluded
	}}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	line := strings.TrimSpace(buf.String())
	if !strings.Contains(line, "skill_review") || !strings.Contains(line, "conv="+st.RoomID) ||
		!strings.Contains(line, "calls=") || !strings.Contains(line, "result="+reviewResultNone) {
		t.Fatalf("log line = %q", line)
	}
}

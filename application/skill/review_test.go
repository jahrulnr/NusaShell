package skill

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// reviewConvs is the pass's conversation store: Load and LoadAt over a
// fixed set of rooms. LoadAt ignores the requested range — the fixtures'
// histories are shorter than the window the pass asks for.
type reviewConvs struct {
	drepo.Conversation
	mu        sync.Mutex
	rooms     map[string]*aggregate.Conversation
	sidekicks map[string]drepo.ConversationInfo
}

func newReviewConvs() *reviewConvs {
	return &reviewConvs{rooms: map[string]*aggregate.Conversation{}, sidekicks: map[string]drepo.ConversationInfo{}}
}

func (f *reviewConvs) Sidekick(_ context.Context, leadID string) (drepo.ConversationInfo, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.sidekicks[leadID]
	return info, ok, nil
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

// reviewStates is the cadence store: rows plus the per-room counters, with
// the claim's live-window rule the SQL implements.
type reviewStates struct {
	mu    sync.Mutex
	rows  map[string]drepo.SkillReviewState
	rooms map[string]drepo.SkillReviewRoom
	// failSave refuses a write the test names — the binding-store failure a
	// pass must not send through.
	failSave func(drepo.SkillReviewState) error
}

func newReviewStates() *reviewStates {
	return &reviewStates{rows: map[string]drepo.SkillReviewState{}, rooms: map[string]drepo.SkillReviewRoom{}}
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
	if f.failSave != nil {
		if err := f.failSave(st); err != nil {
			return err
		}
	}
	f.rows[st.Scope] = st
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

func roomKey(scope, roomID string) string { return scope + "\x00" + roomID }

func (f *reviewStates) AddRoomIterations(_ context.Context, scope, roomID string, n int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	room := f.rooms[roomKey(scope, roomID)]
	room.Scope, room.RoomID = scope, roomID
	room.Iterations += n
	f.rooms[roomKey(scope, roomID)] = room
	return room.Iterations, nil
}

func (f *reviewStates) RoomIterations(_ context.Context, scope, roomID string) (drepo.SkillReviewRoom, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	room, ok := f.rooms[roomKey(scope, roomID)]
	return room, ok, nil
}

func (f *reviewStates) RoomProgress(_ context.Context, scope string) ([]drepo.SkillReviewRoom, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []drepo.SkillReviewRoom
	for _, room := range f.rooms {
		if room.Scope == scope {
			out = append(out, room)
		}
	}
	slices.SortFunc(out, func(a, b drepo.SkillReviewRoom) int { return strings.Compare(a.RoomID, b.RoomID) })
	return out, nil
}

func (f *reviewStates) ReviewedRoom(_ context.Context, scope, roomID string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	room := f.rooms[roomKey(scope, roomID)]
	room.Scope, room.RoomID = scope, roomID
	room.Iterations = 0
	room.LastReviewedAt = at
	f.rooms[roomKey(scope, roomID)] = room
	return nil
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
	mu       sync.Mutex
	reqs     []ReviewLaunch
	block    chan struct{}
	err      error
	roomMsgs []entity.Message
	convs    *reviewConvs
	states   *reviewStates
}

func (l *reviewLaunch) launch(_ context.Context, req ReviewLaunch) (string, error) {
	l.mu.Lock()
	l.reqs = append(l.reqs, req)
	l.mu.Unlock()
	if l.block != nil {
		<-l.block
	}
	roomID := req.ConvID
	// Every pass opens its own room: the fake creates it under the id the
	// pass pre-minted — exactly what a send to a fresh id does in
	// production, whether or not the turn that follows settles.
	c, err := aggregate.NewConversation(roomID)
	if err != nil {
		return "", err
	}
	c.SetTitle(req.Title)
	if req.Project != "" {
		_ = c.SetProject(req.Project)
	}
	c.SetWorkspace(req.Workspace)
	_ = c.SetReviewOf(req.ReviewOf)
	l.convs.add(c)
	if l.err != nil {
		return roomID, l.err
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

// reviewDeps wires a pass over the fakes; cadence is the trigger knob and
// mode answers "suggest" unless a test swaps it. The state port is the
// interface so a test can swap in the real store.
// reviewDeps wires a pass over an empty library with room to spare; a test
// that needs a fuller library replaces Catalog, Ownership, or Budget.
func reviewDeps(convs *reviewConvs, states drepo.SkillReviewStates, launch ReviewLauncher, cadence func() int) ReviewDeps {
	w := &decideWorld{}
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
		Mode:         modeFunc("suggest"),
		Now:          func() time.Time { return time.Now() },
		Catalog:      decideCatalog{w},
		Ownership:    decideOwnership{w},
		Budget:       func() int { return 1 << 20 },
	}
}

// TestReviewPassSkipsALibraryThatCanTakeNoChange: the learned library is full,
// and the loop owns none of it, so every change the pass could make is refused.
// The pass records why and opens no room.
func TestReviewPassSkipsALibraryThatCanTakeNoChange(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	w := &decideWorld{files: map[string]string{}, support: map[string]map[string]string{}}
	content := decideRender(decideDoc())
	w.files["nusashell/release-notes"] = content
	w.support["nusashell/release-notes"] = map[string]string{}
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Catalog, deps.Ownership = decideCatalog{w}, decideOwnership{w}
	deps.Budget = func() int { return len("release-notes") + len(decideDescription(content)) }

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if len(launch.reqs) != 0 {
		t.Fatalf("a frozen library started %d review room(s)", len(launch.reqs))
	}
	if st.LastResult != reviewResultUnavailable || !strings.Contains(st.LastReason, "no room") || !strings.Contains(st.LastReason, "no turn ran") {
		t.Fatalf("result %q reason %q, want unavailable naming the full library and no turn", st.LastResult, st.LastReason)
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
	for i := range calls {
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
	scope := "conv:" + conv.ID()
	room, ok, err := states.RoomIterations(context.Background(), scope, conv.ID())
	if err != nil || !ok {
		t.Fatalf("room counter missing: ok=%v err=%v", ok, err)
	}
	if room.Iterations != 3 {
		t.Fatalf("iterations = %d, want 3", room.Iterations)
	}
	st := states.row(scope)
	if st.LastResult != "" {
		t.Fatalf("last_result = %q before any pass", st.LastResult)
	}
}

// A room in a local-models-only project never feeds the cadence: the
// review's proposals are visible to every thread, so its content may not
// leave the rule (ADR-0021 point 5).
func TestReviewTriggerLeavesLocalOnlyProjectOut(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	p, err := aggregate.NewProject("p_local", "Local", []string{"/work/local"}, now)
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocalModelsOnly(true)
	conv := workRoom(t, "", p.ID(), 15, now)
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Projects = reviewProjects{p: p}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)

	if launch.count() != 0 {
		t.Fatalf("launched %d passes for a local-only room", launch.count())
	}
	if _, ok, err := states.RoomIterations(context.Background(), p.ID(), conv.ID()); err != nil || ok {
		t.Fatalf("a local-only room accrued review iterations: ok=%v err=%v", ok, err)
	}
	// The same room in a project without the switch still counts.
	p2, err := aggregate.NewProject("p_open", "Open", []string{"/work/open"}, now)
	if err != nil {
		t.Fatal(err)
	}
	conv2 := workRoom(t, "", p2.ID(), 3, now)
	convs.add(conv2)
	deps.Projects = reviewProjects{p: p2}
	ReviewTrigger(context.Background(), deps, conv2.ID(), webTurn)
	room, ok, err := states.RoomIterations(context.Background(), p2.ID(), conv2.ID())
	if err != nil || !ok || room.Iterations != 3 {
		t.Fatalf("an ordinary project's room must still count: %+v ok=%v err=%v", room, ok, err)
	}
}

// A sandboxed room's turns read untrusted input under confinement (#395):
// they never feed the cadence and never become a pass's evidence.
func TestReviewTriggerLeavesSandboxedRoomOut(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 15, now)
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)

	if launch.count() != 0 {
		t.Fatalf("launched %d passes for a sandboxed room", launch.count())
	}
	scope := "conv:" + conv.ID()
	if _, ok, err := states.RoomIterations(context.Background(), scope, conv.ID()); err != nil || ok {
		t.Fatalf("a sandboxed room accrued review iterations: ok=%v err=%v", ok, err)
	}
	// An ordinary room still counts.
	plain := workRoom(t, "", "", 3, now)
	convs.add(plain)
	ReviewTrigger(context.Background(), deps, plain.ID(), webTurn)
	room, ok, err := states.RoomIterations(context.Background(), "conv:"+plain.ID(), plain.ID())
	if err != nil || !ok || room.Iterations != 3 {
		t.Fatalf("an ordinary room must still count: %+v ok=%v err=%v", room, ok, err)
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
	if !strings.HasPrefix(req.Title, "Skill review — workspace · ") {
		t.Fatalf("room title = %q, want the label and the pass's time", req.Title)
	}
	if req.ReviewOf != "conv:"+conv.ID() {
		t.Fatalf("reviewOf = %q, want the room's scope", req.ReviewOf)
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

// The counter accrues per finished turn: each trigger adds only the calls
// its own turn window holds, so two turns of ten calls read twenty — never
// the whole window counted a second time.
func TestReviewTriggerCountsOnlyTheFinishedTurnsCalls(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 10, now)
	convs.add(conv)
	scope := "conv:" + conv.ID()
	deps := reviewDeps(convs, states, launch.launch, func() int { return 25 })
	ctx := context.Background()

	ReviewTrigger(ctx, deps, conv.ID(), webTurn)
	room, ok, err := states.RoomIterations(ctx, scope, conv.ID())
	if err != nil || !ok || room.Iterations != 10 {
		t.Fatalf("after the first turn the room counter = %+v ok=%v err=%v, want 10", room, ok, err)
	}

	conv.Append(newMsg(t, "m9", enum.RoleUser, "more work"))
	for i := range 10 {
		m := callRound(t, fmt.Sprintf("b%d", i), "search", "hits", false)
		m.SetCreatedAt(now.Add(time.Minute))
		conv.Append(m)
	}
	reply := finalReply(t, "z2", "done again")
	reply.SetCreatedAt(now.Add(time.Minute))
	conv.Append(reply)
	ReviewTrigger(ctx, deps, conv.ID(), webTurn)

	room, _, _ = states.RoomIterations(ctx, scope, conv.ID())
	if room.Iterations != 20 {
		t.Fatalf("after the second turn iterations = %d, want 20 — each turn adds its own calls", room.Iterations)
	}
	if launch.count() != 0 {
		t.Fatalf("launched %d passes under cadence 25", launch.count())
	}
}

// The pass's evidence is the triggering room's turns since that room's own
// last reviewed mark — work before the mark is not re-reviewed, and the
// finish resets only that room's counter and advances only its mark.
func TestReviewTriggerEvidenceStartsAtTheRoomsOwnMark(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	t0 := time.Now().Add(-time.Hour)
	t1 := time.Now()
	conv := workRoom(t, "", "", 8, t0)
	owner := newMsg(t, "m9", enum.RoleUser, "second stretch")
	owner.SetCreatedAt(t1)
	conv.Append(owner)
	for i := range 15 {
		m := callRound(t, fmt.Sprintf("b%d", i), "search", fmt.Sprintf("hits %d", i), false)
		m.SetCreatedAt(t1)
		conv.Append(m)
	}
	reply := finalReply(t, "z2", "done again")
	reply.SetCreatedAt(t1)
	conv.Append(reply)
	convs.add(conv)
	scope := "conv:" + conv.ID()
	// The room was last reviewed through the middle of its first turn's
	// window: only the second stretch is new evidence.
	if err := states.ReviewedRoom(context.Background(), scope, conv.ID(), t0.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitPass(t, states, scope)

	req := launch.last()
	if !strings.Contains(req.Message, "second stretch") {
		t.Fatal("the brief lacks the post-mark turn")
	}
	if strings.Contains(req.Message, "work the method") {
		t.Fatal("the brief re-reviewed work from before the room's mark")
	}
	room, _, _ := states.RoomIterations(context.Background(), scope, conv.ID())
	if room.Iterations != 0 || !room.LastReviewedAt.After(t0.Add(30*time.Minute)) {
		t.Fatalf("room row = %+v, want a reset counter and an advanced mark", room)
	}
}

// Two rooms in one project accrue independently: each finish writes only its
// own counter, a finish under cadence never touches the scope row, and the
// room that crosses cadence triggers the one pass — after which only its
// counter resets while the other room keeps its progress.
func TestReviewTriggerMultiRoomCadenceIsPerRoom(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	p, err := aggregate.NewProject("alpha", "Alpha", []string{"/work/alpha"}, now)
	if err != nil {
		t.Fatal(err)
	}
	roomA := workRoom(t, "", p.ID(), 8, now)
	roomB := workRoom(t, "", p.ID(), 8, now)
	convs.add(roomA)
	convs.add(roomB)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Projects = reviewProjects{p: p}
	scope := p.ID()
	ctx := context.Background()

	ReviewTrigger(ctx, deps, roomA.ID(), webTurn)
	ReviewTrigger(ctx, deps, roomB.ID(), webTurn)

	for _, id := range []string{roomA.ID(), roomB.ID()} {
		room, ok, err := states.RoomIterations(ctx, scope, id)
		if err != nil || !ok || room.Iterations != 8 {
			t.Fatalf("room %s counter = %+v ok=%v err=%v, want 8", id, room, ok, err)
		}
	}
	if launch.count() != 0 {
		t.Fatalf("launched %d passes with every room under cadence", launch.count())
	}
	if _, ok, _ := states.Get(ctx, scope); ok {
		t.Fatal("a below-cadence finish wrote the scope row — that was the clobber")
	}

	// Room B finishes another turn: 8 + 8 crosses the cadence, and only B's
	// counter is at stake.
	owner := newMsg(t, "m9", enum.RoleUser, "keep going")
	owner.SetCreatedAt(now.Add(time.Minute))
	roomB.Append(owner)
	for i := range 8 {
		m := callRound(t, fmt.Sprintf("b%d", i), "search", "hits", false)
		m.SetCreatedAt(now.Add(time.Minute))
		roomB.Append(m)
	}
	reply := finalReply(t, "z2", "done again")
	reply.SetCreatedAt(now.Add(time.Minute))
	roomB.Append(reply)
	ReviewTrigger(ctx, deps, roomB.ID(), webTurn)
	waitPass(t, states, scope)

	if launch.count() != 1 {
		t.Fatalf("launched %d passes, want exactly 1", launch.count())
	}
	roomAAfter, _, _ := states.RoomIterations(ctx, scope, roomA.ID())
	if roomAAfter.Iterations != 8 {
		t.Fatalf("room A counter = %d after B's pass, want its 8 untouched", roomAAfter.Iterations)
	}
	roomBAfter, _, _ := states.RoomIterations(ctx, scope, roomB.ID())
	if roomBAfter.Iterations != 0 || roomBAfter.LastReviewedAt.IsZero() {
		t.Fatalf("room B counter = %+v, want reset with an advanced mark", roomBAfter)
	}
}

// A finish during another room's in-flight pass still accrues its own
// counter — the claim guards passes, not counting — and it cannot start a
// second pass.
func TestReviewTriggerFinishDuringAPassStillAccrues(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	block := make(chan struct{})
	launch := &reviewLaunch{convs: convs, states: states, block: block}
	now := time.Now()
	p, err := aggregate.NewProject("alpha", "Alpha", []string{"/work/alpha"}, now)
	if err != nil {
		t.Fatal(err)
	}
	roomA := workRoom(t, "", p.ID(), 15, now)
	roomB := workRoom(t, "", p.ID(), 8, now)
	convs.add(roomA)
	convs.add(roomB)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Projects = reviewProjects{p: p}
	scope := p.ID()
	ctx := context.Background()

	ReviewTrigger(ctx, deps, roomA.ID(), webTurn)
	// The pass launches beside the hook; the blocked launch is in flight
	// once its request lands.
	deadline := time.Now().Add(3 * time.Second)
	for launch.count() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("launched %d passes, want the cadence crossing to start one", launch.count())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Room B finishes while A's pass is blocked in flight: under cadence it
	// accrues and stops.
	ReviewTrigger(ctx, deps, roomB.ID(), webTurn)
	room, ok, err := states.RoomIterations(ctx, scope, roomB.ID())
	if err != nil || !ok || room.Iterations != 8 {
		t.Fatalf("room B counter during the pass = %+v ok=%v err=%v, want its 8 accrued", room, ok, err)
	}

	// A second B turn crosses the cadence mid-flight: the count still
	// lands, the in-flight claim still refuses a second pass.
	owner := newMsg(t, "m9", enum.RoleUser, "keep going")
	owner.SetCreatedAt(now.Add(time.Minute))
	roomB.Append(owner)
	for i := range 8 {
		m := callRound(t, fmt.Sprintf("b%d", i), "search", "hits", false)
		m.SetCreatedAt(now.Add(time.Minute))
		roomB.Append(m)
	}
	reply := finalReply(t, "z2", "done again")
	reply.SetCreatedAt(now.Add(time.Minute))
	roomB.Append(reply)
	ReviewTrigger(ctx, deps, roomB.ID(), webTurn)
	room, _, _ = states.RoomIterations(ctx, scope, roomB.ID())
	if room.Iterations != 16 {
		t.Fatalf("room B counter at cadence during the pass = %d, want 16 accrued", room.Iterations)
	}
	if launch.count() != 1 {
		t.Fatalf("launched %d passes during the flight, want still 1", launch.count())
	}

	close(block)
	waitPass(t, states, scope)
	room, _, _ = states.RoomIterations(ctx, scope, roomB.ID())
	if room.Iterations != 16 {
		t.Fatalf("room B counter after the pass = %d, want its 16 kept — only the reviewed room resets", room.Iterations)
	}
}

// Two rooms finishing at once against the real store: the per-room upserts
// cannot lose either count, and the scope's one in-flight claim lets exactly
// one pass run.
func TestReviewTriggerConcurrentRoomsClaimOnceAndKeepBothCounts(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	states := reposkill.NewReviewStates(db)
	convs := newReviewConvs()
	// The pass is held open while both rooms cross: its claim stays live for
	// the whole window, so a second crossing must be refused by that claim
	// rather than slipping in after a fast pass finished. Asserting after a
	// sleep raced the wall clock; holding the pass makes the outcome a fact.
	launch := &reviewLaunch{convs: convs, block: make(chan struct{})}
	now := time.Now()
	p, err := aggregate.NewProject("alpha", "Alpha", []string{"/work/alpha"}, now)
	if err != nil {
		t.Fatal(err)
	}
	roomA := workRoom(t, "", p.ID(), 15, now)
	roomB := workRoom(t, "", p.ID(), 15, now)
	convs.add(roomA)
	convs.add(roomB)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Projects = reviewProjects{p: p}
	scope := p.ID()
	ctx := context.Background()

	var wg sync.WaitGroup
	for _, id := range []string{roomA.ID(), roomB.ID()} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			ReviewTrigger(ctx, deps, id, webTurn)
		}(id)
	}
	wg.Wait()

	// Bounded wait for the one launch that may start while the claim is live.
	deadline := time.Now().Add(3 * time.Second)
	for launch.count() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("launched %d passes for two crossings inside one live claim, want 1", launch.count())
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(launch.block)

	// Now let the pass finish and prove nothing else launched after the claim
	// was released.
	finished := time.Now().Add(3 * time.Second)
	for {
		st, _, _ := states.Get(ctx, scope)
		if st.LastResult != "" && !st.InFlightUntil.After(time.Now()) {
			break
		}
		if time.Now().After(finished) {
			t.Fatalf("the pass never finished: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if launch.count() != 1 {
		t.Fatalf("launched %d passes for two crossings inside one live claim, want 1", launch.count())
	}
	progress, err := states.RoomProgress(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) != 2 {
		t.Fatalf("room progress = %+v, want both rooms' rows", progress)
	}
	zero, full := 0, 0
	for _, room := range progress {
		switch room.Iterations {
		case 0:
			zero++
		case 15:
			full++
		default:
			t.Fatalf("room %s iterations = %d, want 0 (reviewed) or 15 (kept)", room.RoomID, room.Iterations)
		}
	}
	if zero != 1 || full != 1 {
		t.Fatalf("progress = %+v, want one reviewed room and one untouched", progress)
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

	// A room carrying the review mark ran a pass, not owner work: its own
	// turn is refused right after load, whatever origin it claims.
	reviewRoom := workRoom(t, "review-room-1", "", 15, now)
	if err := reviewRoom.SetReviewOf(scope); err != nil {
		t.Fatal(err)
	}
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

// TestReviewPassReportsTheUsageAFailedPassSpent is #101's deterministic case:
// a pass whose turn reached the iteration limit has already spent its model
// calls, and both the log line and the state row must say so. Before the fix
// this read calls=0 in=0 out=0 — "spent nothing" — for a turn that spent all
// of it.

// syncBuffer is a log sink a pass goroutine may still be writing while the
// test reads it: the finish saves the state before it logs, so waitPass can
// observe the row while the Info call is in flight. A bare bytes.Buffer there
// is a data race under -race (#97 review).
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitLine waits, bounded, for the pass's log line to carry every fragment.
// Reading once after waitPass races the write; waiting on the line is the
// same "wait for the real state" rule the trigger itself follows.
func waitLine(t *testing.T, b *syncBuffer, want ...string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		line := strings.TrimSpace(b.String())
		missing := ""
		for _, w := range want {
			if !strings.Contains(line, w) {
				missing = w
				break
			}
		}
		if missing == "" {
			return line
		}
		if time.Now().After(deadline) {
			t.Fatalf("log line = %q, want it to carry %q", line, missing)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReviewPassReportsTheUsageAFailedPassSpent(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	var buf syncBuffer
	launch := &reviewLaunch{convs: convs, states: states, err: errors.New("tool loop limit reached")}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Log = logTo(&buf)
	// Twelve model calls the room really made before the limit cut the turn.
	deps.Calls = fixedUsage{calls: 12, per: valueobject.ModelCall{Input: 14_383, Output: 217}}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultUnavailable {
		t.Fatalf("result = %q, want unavailable", st.LastResult)
	}
	if !strings.Contains(st.LastReason, "tool loop limit reached") {
		t.Fatalf("reason = %q, want the turn's own failure", st.LastReason)
	}
	if st.LastCalls != 12 || st.LastInput != 12*14_383 || st.LastOutput != 12*217 {
		t.Fatalf("state usage = calls %d in %d out %d, want 12/%d/%d",
			st.LastCalls, st.LastInput, st.LastOutput, 12*14_383, 12*217)
	}
	waitLine(t, &buf, "calls=12", "in=172596", "out=2604", "result=unavailable")
}

// TestReviewPassSaysWhenNoTurnRan keeps the genuine zero distinguishable: a
// pass refused before the send never spent anything, and its reason has to
// say that rather than leave a bare 0 next to "unavailable".
func TestReviewPassSaysWhenNoTurnRan(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	states.failSave = func(st drepo.SkillReviewState) error {
		if st.RoomID != "" && st.LastResult == "" {
			return errors.New("the state store is unavailable")
		}
		return nil
	}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Calls = fixedUsage{calls: 9, per: valueobject.ModelCall{Input: 1000, Output: 100}}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if st.LastResult != reviewResultUnavailable {
		t.Fatalf("result = %q, want unavailable", st.LastResult)
	}
	if st.LastCalls != 0 || st.LastInput != 0 || st.LastOutput != 0 {
		t.Fatalf("a pass that never sent reports %d/%d/%d, want zeros", st.LastCalls, st.LastInput, st.LastOutput)
	}
	if !strings.Contains(st.LastReason, "could not be stored") || !strings.Contains(st.LastReason, "no turn ran") {
		t.Fatalf("reason = %q, want it to name the binding and say no turn ran", st.LastReason)
	}
}

// fixedUsage answers the telemetry read with a fixed number of calls for
// whichever room is asked — the fake launcher mints the review room's id
// inside the pass, so a fixture keyed by id cannot be written ahead of it.
type fixedUsage struct {
	drepo.ModelCalls
	calls int
	per   valueobject.ModelCall
}

func (f fixedUsage) List(_ context.Context, q drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	out := make([]valueobject.ModelCall, 0, f.calls)
	for i := 0; i < f.calls; i++ {
		c := f.per
		c.ConversationID = q.Filter.ConversationID
		c.At = time.Now()
		out = append(out, c)
	}
	return out, nil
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

// While the pass's turn runs, skill_manage reads the source window's facts
// bound to the review room; when the pass ends the binding is gone.
func TestReviewPassBindsTheSourceWindowFactsForSkillManage(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	passes := NewReviewPasses()
	src := workRoom(t, "source-room", "", 1, time.Now())
	convs.add(src)
	var bound Facts
	var boundOK bool
	var roomID string
	launch := func(_ context.Context, req ReviewLaunch) (string, error) {
		roomID = req.ConvID
		bound, boundOK = passes.factsOf(req.ConvID)
		return req.ConvID, nil
	}
	deps := reviewDeps(convs, states, launch, cadence15)
	deps.Passes = passes
	st := drepo.SkillReviewState{Scope: "conv:" + src.ID(), Label: "workspace"}

	deps.reviewPass(st, src, src.Messages(), time.Time{}, time.Now())

	if !boundOK {
		t.Fatal("the pass launched with no facts bound for its room")
	}
	if len(bound.OwnerLines) != 1 || bound.OwnerLines[0].Turn != "m1" || bound.OwnerLines[0].Text != "work the method" {
		t.Fatalf("bound owner lines = %+v, want the source room's owner line", bound.OwnerLines)
	}
	if len(bound.Calls) != 1 || bound.Calls[0].ID() != "a0-call" || bound.Calls[0].Name() != "search" {
		t.Fatalf("bound calls = %+v, want the source room's model call", bound.Calls)
	}
	if _, ok := passes.factsOf(roomID); ok {
		t.Fatal("the pass's facts outlived the pass")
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

// Every pass opens its own room: a recorded room from an earlier pass is
// never reused, so no pass carries another pass's transcript as context.
// Each launch carries the scope mark and a title naming the scope's label
// and the pass's time.
func TestReviewPassesEachOpenTheirOwnRoom(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	scope := "conv:" + conv.ID()
	// The state names an earlier pass's room, and that room still exists —
	// reuse is exactly what must not happen.
	earlier, err := aggregate.NewConversation("review-earlier")
	if err != nil {
		t.Fatal(err)
	}
	convs.add(earlier)
	states.rows[scope] = drepo.SkillReviewState{Scope: scope, Label: "workspace", RoomID: earlier.ID()}
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, scope)

	first := launch.last()
	if first.ConvID == "" || first.ConvID == earlier.ID() {
		t.Fatalf("launch went to %q, want a fresh room — never the recorded %q", first.ConvID, earlier.ID())
	}
	if st.RoomID != first.ConvID {
		t.Fatalf("state room = %q, want the pass's own room %q", st.RoomID, first.ConvID)
	}
	if first.ReviewOf != scope {
		t.Fatalf("reviewOf = %q, want the scope %q", first.ReviewOf, scope)
	}
	if !strings.HasPrefix(first.Title, "Skill review — workspace · ") {
		t.Fatalf("title = %q, want the label and the pass's time", first.Title)
	}
	if first.LabelBase != "skill-review-workspace" {
		t.Fatalf("label base = %q, want skill-review-workspace", first.LabelBase)
	}

	// The next pass mints another room: two consecutive passes, two ids.
	deps.reviewPass(st, conv, nil, time.Time{}, time.Now())
	again := launch.last()
	if again.ConvID == "" || again.ConvID == first.ConvID {
		t.Fatalf("second pass launched %q, want a different fresh room", again.ConvID)
	}
	if again.ReviewOf != scope || !strings.HasPrefix(again.Title, "Skill review — workspace · ") {
		t.Fatalf("second launch = %+v, want the scope mark and a titled room", again)
	}
}

// TestReviewPassBindsTheRoomBeforeTheFirstTurn is the boundary proof: the
// room's review mark, the tool allowlist, and the turn limits all resolve
// through the room itself on its first turn, so the state row must already
// name the room when the send is entered — not after it returns, which is
// how the field's first pass ran with the full catalog.
func TestReviewPassBindsTheRoomBeforeTheFirstTurn(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	scope := "conv:" + conv.ID()
	var (
		launched      ReviewLaunch
		boundAtLaunch bool
	)
	launch := func(ctx context.Context, req ReviewLaunch) (string, error) {
		launched = req
		boundAtLaunch = req.ConvID != "" && states.row(scope).RoomID == req.ConvID
		return req.ConvID, nil
	}
	deps := reviewDeps(convs, states, launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, scope)

	if launched.ConvID == "" {
		t.Fatal("first pass launched no room")
	}
	if !boundAtLaunch {
		t.Fatalf("at launch the state did not name %q — the first turn would run unbound", launched.ConvID)
	}
	if launched.ReviewOf != scope {
		t.Fatalf("reviewOf = %q, want the scope %q", launched.ReviewOf, scope)
	}
	if st.RoomID != launched.ConvID {
		t.Fatalf("room id = %q, want the bound room %q", st.RoomID, launched.ConvID)
	}
}

// A failed turn leaves its room stored — the state names it until the next
// pass — but the next pass still opens its own room rather than reusing the
// failed one's transcript.
func TestReviewPassOpensAFreshRoomAfterAFailedLaunch(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states, err: errors.New("the provider closed the stream")}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	scope := "conv:" + conv.ID()

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, scope)

	first := launch.last()
	if st.RoomID == "" || st.RoomID != first.ConvID {
		t.Fatalf("state room = %q, launch room = %q, want the pass's room recorded after a failed turn", st.RoomID, first.ConvID)
	}

	launch.mu.Lock()
	launch.err = nil
	launch.mu.Unlock()
	deps.reviewPass(st, conv, nil, time.Time{}, time.Now())
	again := launch.last()
	if again.ConvID == first.ConvID {
		t.Fatalf("second pass reused room %q — every pass opens its own", first.ConvID)
	}
	if again.ReviewOf != scope || !strings.HasPrefix(again.Title, "Skill review — ") {
		t.Fatalf("second launch = %+v, want the scope mark and a titled room", again)
	}
}

// TestReviewPassDoesNotLaunchWhenTheBindingCannotBeStored fails closed: an
// id the state did not keep is an unbounded tool surface, so no turn runs.
func TestReviewPassDoesNotLaunchWhenTheBindingCannotBeStored(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	// Only the pre-bind write fails: a room id with no outcome yet is the
	// binding, and that write refusing must stop the pass before the send.
	states.failSave = func(st drepo.SkillReviewState) error {
		if st.RoomID != "" && st.LastResult == "" {
			return errors.New("the state store is unavailable")
		}
		return nil
	}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if launch.count() != 0 {
		t.Fatalf("launched %d passes without a stored binding", launch.count())
	}
	if st.LastResult != reviewResultUnavailable || !strings.Contains(st.LastReason, "could not be stored") {
		t.Fatalf("result = %q reason = %q, want unavailable naming the binding", st.LastResult, st.LastReason)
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
	if !strings.HasPrefix(req.Title, "Skill review — Alpha · ") {
		t.Fatalf("title = %q, want the project name and the pass's time", req.Title)
	}
	if req.Workspace != "/work/alpha" {
		t.Fatalf("workspace = %q, want the project's primary folder", req.Workspace)
	}
	if req.LabelBase != "skill-review-alpha" {
		t.Fatalf("label base = %q, want skill-review-alpha", req.LabelBase)
	}
	if st.Label != "Alpha" {
		t.Fatalf("label = %q", st.Label)
	}
}

func TestReviewDigestDropsOldestRoundsUnderCap(t *testing.T) {
	var msgs []entity.Message
	for i := range 30 {
		msgs = append(msgs, callRound(t, fmt.Sprintf("a%d", i), "search", strings.Repeat("x", 2000), false))
	}
	msgs = append(msgs, newMsg(t, "m1", enum.RoleUser, "keep me"))
	out := reviewDigest(msgs, nil, 8000)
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

// One message may carry many calls; the digest drops them one at a time,
// so the newest survive and the note counts calls and lines, not messages.
func TestReviewDigestDropsCallsNotWholeMessages(t *testing.T) {
	m := newMsg(t, "big", enum.RoleAssistant, "working")
	m.SetFinishReason(enum.FinishReasonToolCalls)
	for i := range 30 {
		id := fmt.Sprintf("call-%02d", i)
		tc, err := entity.NewToolCall(id, "search", `{"q":"x"}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
		if err := m.SetToolOutput(id, strings.Repeat("o", 2000)); err != nil {
			t.Fatal(err)
		}
	}
	out := reviewDigest([]entity.Message{m}, nil, 8000)
	t.Logf("digest head:\n%s", out[:min(600, len(out))])
	if !strings.HasPrefix(out, "the oldest ") || !strings.Contains(out, " calls and 1 lines were dropped for size\n") {
		t.Fatalf("drop note = %q, want calls and lines counted", out[:min(200, len(out))])
	}
	for _, want := range []string{"#call-29", "#call-28", "#call-25"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the newest call %s did not survive the cap", want)
		}
	}
	for _, gone := range []string{"#call-00", "#call-01", "#call-05"} {
		if strings.Contains(out, gone) {
			t.Fatalf("the oldest call %s survived the cap", gone)
		}
	}
}

// A pasted wall of owner text is clipped at ownerClip, so the calls after
// it still reach the digest.
func TestReviewDigestClipsALongOwnerLine(t *testing.T) {
	msgs := []entity.Message{
		newMsg(t, "own", enum.RoleUser, strings.Repeat("o", 10000)),
		callRound(t, "a1", "search", "hits", false),
	}
	out := reviewDigest(msgs, nil, 24000)
	if !strings.Contains(out, " … [clipped: kept 4000 of 10000 runes]") {
		t.Fatalf("the owner line was not clipped at ownerClip with the marker:\n%.300s", out)
	}
	if !strings.Contains(out, "#a1-call") {
		t.Fatal("the call after the long owner line did not survive")
	}
}

// The clip is a render bound, not a facts bound: a quote from the tail the
// digest clipped off still proves against the full stored line.
func TestReviewDigestClippedOwnerLineStillProvesAQuote(t *testing.T) {
	tail := "the deploy checklist goes in the release room"
	msgs := []entity.Message{newMsg(t, "own", enum.RoleUser, strings.Repeat("o", 10000)+" "+tail)}
	f := passFacts(msgs)
	d := validateDraft()
	d.Cite = Citation{Kind: "quote", Quote: tail}
	if r := Validate(validateCheck(d, f)); validateReported(r)[RuleEvidenceCited] {
		t.Fatalf("a quote from the clipped-off tail was refused: %v", r.Violations)
	}
}

func TestReviewIterationsCountsModelCallsOnly(t *testing.T) {
	msgs := []entity.Message{
		originRecord(t, "o1", "web"), // reminder — not a model call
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
		for i := range 15 {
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
	for i := range 15 {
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
	var buf syncBuffer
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

	waitLine(t, &buf, "skill_review", "conv="+st.RoomID, "calls=", "result="+reviewResultNone)
}

// The mode gate is the trigger's first statement — above all
// AddRoomIterations — so a turn finished while the loop is off leaves no
// count behind: switching suggest back on cannot fire a pass on work the
// loop was never allowed to see.
func TestReviewTriggerModeGatePrecedesCounting(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	now := time.Now()
	conv := workRoom(t, "", "", 3, now)
	convs.add(conv)
	scope := "conv:" + conv.ID()
	ctx := context.Background()

	mode := "off"
	deps := reviewDeps(convs, states, launch.launch, func() int { return 5 })
	deps.Mode = func() string { return mode }

	// Off: the finished turn counts nothing and launches nothing.
	ReviewTrigger(ctx, deps, conv.ID(), webTurn)
	if _, ok, _ := states.RoomIterations(ctx, scope, conv.ID()); ok {
		t.Fatal("off mode wrote a room counter")
	}
	if len(states.rows) != 0 || launch.count() != 0 {
		t.Fatalf("off mode wrote state or launched: rows=%d launches=%d", len(states.rows), launch.count())
	}

	// Suggest: the same finished turn now counts toward the cadence.
	mode = "suggest"
	ReviewTrigger(ctx, deps, conv.ID(), webTurn)
	room, ok, err := states.RoomIterations(ctx, scope, conv.ID())
	if err != nil || !ok || room.Iterations != 3 {
		t.Fatalf("suggest mode counter = %+v ok=%v err=%v, want 3", room, ok, err)
	}

	// Off again: the next turn's five calls must not accrue. Counted, they
	// would carry the scope to 8 — over the cadence of 5 — and the
	// re-enabled trigger below would launch a pass on stale work.
	mode = "off"
	owner := newMsg(t, "m9", enum.RoleUser, "more work")
	owner.SetCreatedAt(now.Add(time.Minute))
	conv.Append(owner)
	for i := range 5 {
		m := callRound(t, fmt.Sprintf("b%d", i), "search", "hits", false)
		m.SetCreatedAt(now.Add(time.Minute))
		conv.Append(m)
	}
	reply := finalReply(t, "z2", "done again")
	reply.SetCreatedAt(now.Add(time.Minute))
	conv.Append(reply)
	ReviewTrigger(ctx, deps, conv.ID(), webTurn)
	room, _, _ = states.RoomIterations(ctx, scope, conv.ID())
	if room.Iterations != 3 {
		t.Fatalf("off turn accrued: iterations = %d, want the earlier 3 untouched", room.Iterations)
	}
	if st := states.row(scope); st.LastPassAt != (time.Time{}) || st.LastResult != "" {
		t.Fatalf("off turn ran a pass: %+v", st)
	}

	// Re-enabled, only the turns finished under suggest count: one new
	// call lands the counter at 4 — under cadence, no pass, no backlog.
	mode = "suggest"
	owner2 := newMsg(t, "m10", enum.RoleUser, "once more")
	owner2.SetCreatedAt(now.Add(2 * time.Minute))
	conv.Append(owner2)
	call := callRound(t, "c1", "search", "hits", false)
	call.SetCreatedAt(now.Add(2 * time.Minute))
	conv.Append(call)
	reply2 := finalReply(t, "z3", "done once more")
	reply2.SetCreatedAt(now.Add(2 * time.Minute))
	conv.Append(reply2)
	ReviewTrigger(ctx, deps, conv.ID(), webTurn)
	room, _, _ = states.RoomIterations(ctx, scope, conv.ID())
	if room.Iterations != 4 {
		t.Fatalf("iterations after re-enable = %d, want 4 — off turns left no backlog", room.Iterations)
	}
	if launch.count() != 0 {
		t.Fatalf("launched %d passes on re-enable, want none under cadence", launch.count())
	}
}

// A deps without a mode reader fails closed: nil is not suggest.
func TestReviewTriggerNilModeFailsClosed(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 50, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Mode = nil

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	if launch.count() != 0 || len(states.rows) != 0 {
		t.Fatal("a nil mode ran the pass")
	}
	if _, ok, _ := states.RoomIterations(context.Background(), "conv:"+conv.ID(), conv.ID()); ok {
		t.Fatal("a nil mode wrote a room counter")
	}
}

// --- actor attribution (#165) ---

// actorRoom is a bound provider room for the attribution tests.
func actorRoom(t *testing.T, providerID, modelID string) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	c.SetProviderID(providerID)
	c.SetModelID(modelID)
	return c
}

// modelCallRow is one telemetry row; rows are stored newest-first, the
// order the repository answers.
func modelCallRow(convID string, at time.Time, runtime enum.Runtime, runtimeID, model string) valueobject.ModelCall {
	return valueobject.ModelCall{
		At: at, ConversationID: convID, Runtime: runtime,
		RuntimeID: runtimeID, Model: model,
	}
}

// TestReviewActorsSegmentsAtEachModelChange: consecutive calls by one
// actor are one segment; a model change starts the next, and each segment's
// bucket comes from the Verdict port — never from the model's name.
func TestReviewActorsSegmentsAtEachModelChange(t *testing.T) {
	convs := newReviewConvs()
	conv := actorRoom(t, "prov-a", "m1")
	convs.add(conv)
	t0 := time.Now().Add(-time.Hour)
	deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
	deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
		modelCallRow(conv.ID(), t0.Add(3*time.Minute), enum.RuntimeHarness, "prov-b", "m2"),
		modelCallRow(conv.ID(), t0.Add(time.Minute), enum.RuntimeHarness, "prov-a", "m1"),
		modelCallRow(conv.ID(), t0, enum.RuntimeHarness, "prov-a", "m1"),
	}}
	deps.Verdict = func(_ context.Context, _, model string, _ enum.Effort) (valueobject.Verdict, error) {
		if model == "m1" {
			return valueobject.Verdict{Tier: valueobject.TierFrontier}, nil
		}
		return valueobject.Verdict{Tier: valueobject.TierSmall}, nil
	}

	actors := deps.reviewActors(context.Background(), conv, t0.Add(-time.Minute))
	if len(actors) != 2 {
		t.Fatalf("segments = %d, want 2 (one per model)", len(actors))
	}
	if actors[0].Model != "m1" || actors[0].Bucket != "frontier" || actors[0].RuntimeID != "prov-a" {
		t.Fatalf("segment 1 = %+v, want prov-a/m1 frontier", actors[0])
	}
	if actors[1].Model != "m2" || actors[1].Bucket != "small" || actors[1].RuntimeID != "prov-b" {
		t.Fatalf("segment 2 = %+v, want prov-b/m2 small", actors[1])
	}
	if actors[0].From != t0 || actors[0].To != t0.Add(time.Minute) {
		t.Fatalf("segment 1 span = %v → %v, want the run's first and last call", actors[0].From, actors[0].To)
	}
}

// TestReviewActorsAgentRoomStaysUnknown: an agent runtime's recorded model
// is the requested binding, not what the harness saw — the segment names
// the agent and says the model is unknown, and Verdict is never asked.
func TestReviewActorsAgentRoomStaysUnknown(t *testing.T) {
	convs := newReviewConvs()
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent("agent-1"); err != nil {
		t.Fatal(err)
	}
	convs.add(conv)
	t0 := time.Now().Add(-time.Hour)
	deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
	deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
		modelCallRow(conv.ID(), t0, enum.RuntimeAgent, "agent-1", "claude-opus-4.5"),
	}}
	deps.Verdict = func(context.Context, string, string, enum.Effort) (valueobject.Verdict, error) {
		t.Fatal("an agent segment must never ask the leaderboard for a tier")
		return valueobject.Verdict{}, nil
	}

	actors := deps.reviewActors(context.Background(), conv, t0.Add(-time.Minute))
	if len(actors) != 1 {
		t.Fatalf("segments = %d, want 1", len(actors))
	}
	a := actors[0]
	if !a.Agent || a.Bucket != "unknown" || !strings.Contains(a.label(), "agent-1") ||
		!strings.Contains(a.label(), "model unknown to harness") {
		t.Fatalf("agent segment = %+v label %q, want the honest unknown", a, a.label())
	}
}

// TestReviewActorsUnmatchedModelStaysUnknown: a model the cache cannot
// place — or a failed verdict read, or no port at all — is bucket
// "unknown"; nothing infers a tier from the model's name.
func TestReviewActorsUnmatchedModelStaysUnknown(t *testing.T) {
	convs := newReviewConvs()
	conv := actorRoom(t, "prov-a", "mystery-model")
	convs.add(conv)
	t0 := time.Now().Add(-time.Hour)
	window := t0.Add(-time.Minute)

	for name, verdict := range map[string]func(context.Context, string, string, enum.Effort) (valueobject.Verdict, error){
		"unmatched": func(context.Context, string, string, enum.Effort) (valueobject.Verdict, error) {
			return valueobject.Verdict{Tier: valueobject.TierUnknown, Reason: valueobject.ReasonUnmatched}, nil
		},
		"error": func(context.Context, string, string, enum.Effort) (valueobject.Verdict, error) {
			return valueobject.Verdict{}, errors.New("cache unreadable")
		},
		"nil port": nil,
	} {
		t.Run(name, func(t *testing.T) {
			deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
			deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
				modelCallRow(conv.ID(), t0, enum.RuntimeHarness, "prov-a", "mystery-model"),
			}}
			deps.Verdict = verdict
			actors := deps.reviewActors(context.Background(), conv, window)
			if len(actors) != 1 || actors[0].Bucket != "unknown" {
				t.Fatalf("segments = %+v, want one unknown bucket", actors)
			}
		})
	}
}

// TestReviewActorsFallsBackToTheRoomBinding: a window with no telemetry
// rows still names its actor — the room's own binding, bucket asked of the
// same port.
func TestReviewActorsFallsBackToTheRoomBinding(t *testing.T) {
	convs := newReviewConvs()
	conv := actorRoom(t, "prov-a", "m1")
	convs.add(conv)
	deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
	deps.Verdict = func(context.Context, string, string, enum.Effort) (valueobject.Verdict, error) {
		return valueobject.Verdict{Tier: valueobject.TierMid}, nil
	}
	actors := deps.reviewActors(context.Background(), conv, time.Time{})
	if len(actors) != 1 || actors[0].Model != "m1" || actors[0].Bucket != "mid" {
		t.Fatalf("fallback segment = %+v, want the binding's prov-a/m1 mid", actors)
	}
}

// TestReviewActorsFusionAddsTheSidekick: a lead room's pass lists the
// sidekick room's own segments, labelled sidekick — the settlement reports
// in the evidence are its words.
func TestReviewActorsFusionAddsTheSidekick(t *testing.T) {
	convs := newReviewConvs()
	lead := actorRoom(t, "prov-lead", "lead-model")
	if err := lead.SetFusion("fusion-1"); err != nil {
		t.Fatal(err)
	}
	convs.add(lead)
	convs.sidekicks[lead.ID()] = drepo.ConversationInfo{
		ID: "c_side", Title: "Sidekick room", ProviderID: "prov-side", ModelID: "side-model", Effort: "high",
	}
	t0 := time.Now().Add(-time.Hour)
	deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
	deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
		modelCallRow("c_side", t0, enum.RuntimeHarness, "prov-side", "side-model"),
		modelCallRow(lead.ID(), t0, enum.RuntimeHarness, "prov-lead", "lead-model"),
	}}
	deps.Verdict = func(_ context.Context, providerID, _ string, _ enum.Effort) (valueobject.Verdict, error) {
		if providerID == "prov-lead" {
			return valueobject.Verdict{Tier: valueobject.TierFrontier}, nil
		}
		return valueobject.Verdict{Tier: valueobject.TierSmall}, nil
	}

	actors := deps.reviewActors(context.Background(), lead, t0.Add(-time.Minute))
	if len(actors) != 2 {
		t.Fatalf("segments = %d, want lead + sidekick", len(actors))
	}
	if actors[0].Role != "lead" || actors[0].Bucket != "frontier" {
		t.Fatalf("lead segment = %+v", actors[0])
	}
	if actors[1].Role != "sidekick" || actors[1].RoomID != "c_side" || actors[1].Bucket != "small" || actors[1].Effort != enum.EffortHigh {
		t.Fatalf("sidekick segment = %+v, want c_side small at the room's effort", actors[1])
	}
}

// TestReviewDigestMarksSegmentBoundaries: each actor change opens a
// `--- actor ---` header before the first item it produced.
func TestReviewDigestMarksSegmentBoundaries(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	segs := []reviewActor{
		{RoomID: "c1", RuntimeID: "prov-a", Model: "m1", Bucket: "frontier", From: t0, To: t0.Add(30 * time.Minute)},
		{RoomID: "c1", RuntimeID: "prov-b", Model: "m2", Bucket: "small", From: t0.Add(30 * time.Minute), To: t0.Add(time.Hour)},
	}
	m1 := callRound(t, "a1", "search", "hits", false)
	m1.SetCreatedAt(t0.Add(10 * time.Minute))
	m2 := callRound(t, "a2", "search", "hits", false)
	m2.SetCreatedAt(t0.Add(40 * time.Minute))
	out := reviewDigest([]entity.Message{m1, m2}, segs, 24000)
	if strings.Count(out, "--- ") != 2 {
		t.Fatalf("segment headers = %d, want 2:\n%s", strings.Count(out, "--- "), out)
	}
	if !strings.Contains(out, "prov-a/m1 · tier frontier") || !strings.Contains(out, "prov-b/m2 · tier small") {
		t.Fatalf("headers lack the actor labels:\n%s", out)
	}
}

// TestReviewDigestSplitsFusionCallEvidence: a sidekick call renders as two
// labelled items — the lead's brief and the sidekick's settlement report —
// each clipped at the handoff bound, not the generic call clip.
func TestReviewDigestSplitsFusionCallEvidence(t *testing.T) {
	m := toolRound(t, "h1", "sidekick_wait", enum.TooltypeOrigin,
		`{"report":"`+strings.Repeat("r", 2500)+`"}`, false)
	// Give the call a brief-sized input too.
	for _, tc := range m.ToolCalls() {
		_ = tc
	}
	out := reviewDigest([]entity.Message{m}, nil, 24000)
	if !strings.Contains(out, "handoff brief (lead) #h1-call") || !strings.Contains(out, "settlement report (sidekick) #h1-call") {
		t.Fatalf("fusion call did not split into labelled items:\n%.400s", out)
	}
	if !strings.Contains(out, strings.Repeat("r", 2500)) {
		t.Fatal("the report was clipped below the handoff bound")
	}
}

// TestReviewDigestHandoffSurvivesTheDropPolicy: under the cap ordinary
// evidence drops first; the fusion handoff items outlive it, and the loss
// is still stated.
func TestReviewDigestHandoffSurvivesTheDropPolicy(t *testing.T) {
	msgs := []entity.Message{
		toolRound(t, "h1", "sidekick_wait", enum.TooltypeOrigin, `{"report":"settled fine"}`, false),
	}
	for i := range 30 {
		msgs = append(msgs, callRound(t, fmt.Sprintf("a%d", i), "search", strings.Repeat("x", 2000), false))
	}
	out := reviewDigest(msgs, nil, 8000)
	if !strings.Contains(out, "settlement report (sidekick) #h1-call") {
		t.Fatal("the settlement report did not survive the cap")
	}
	if !strings.Contains(out, "dropped for size") {
		t.Fatal("the drop note is missing — the loss must stay honest")
	}
	if strings.Contains(out, "#a00-call") {
		t.Fatal("the oldest ordinary call survived ahead of the handoff item")
	}
}

// TestReviewDigestHandoffLineIsNotAnOwnerLine: a sidekick room's incoming
// brief carries its handoff record and renders as the lead's brief — wider
// clip, handoff rank — never as the owner's words.
func TestReviewDigestHandoffLineIsNotAnOwnerLine(t *testing.T) {
	m := newMsg(t, "brief1", enum.RoleUser, strings.Repeat("b", 3000))
	m.SetHandoff(valueobject.Handoff{Kind: enum.HandoffFirst})
	out := reviewDigest([]entity.Message{m}, nil, 24000)
	if !strings.Contains(out, "handoff brief (lead) #brief1") {
		t.Fatalf("handoff line rendered as something else:\n%.300s", out)
	}
	if strings.Contains(out, "owner #brief1") {
		t.Fatal("the lead's brief was labelled as the owner's line")
	}
	if !strings.Contains(out, strings.Repeat("b", 3000)) {
		t.Fatal("the brief was clipped below the handoff bound")
	}
}

// TestReviewBriefRendersTheActorsSection: {{actors}} lists every segment
// with room, actor, bucket, and role; {{evidence}} carries the matching
// segment headers.
func TestReviewBriefRendersTheActorsSection(t *testing.T) {
	convs := newReviewConvs()
	lead := actorRoom(t, "prov-lead", "lead-model")
	if err := lead.SetFusion("fusion-1"); err != nil {
		t.Fatal(err)
	}
	convs.add(lead)
	convs.sidekicks[lead.ID()] = drepo.ConversationInfo{
		ID: "c_side", Title: "Sidekick room", ProviderID: "prov-side", ModelID: "side-model",
	}
	t0 := time.Now().Add(-time.Hour)
	deps := reviewDeps(convs, newReviewStates(), nil, cadence15)
	deps.Instructions = "Scope {{scope}} after {{iterations}}.\nActors:\n{{actors}}\nEvidence:\n{{evidence}}"
	deps.Calls = reviewCalls{rows: []valueobject.ModelCall{
		modelCallRow(lead.ID(), t0, enum.RuntimeHarness, "prov-lead", "lead-model"),
		modelCallRow("c_side", t0, enum.RuntimeHarness, "prov-side", "side-model"),
	}}
	deps.Verdict = func(_ context.Context, providerID, _ string, _ enum.Effort) (valueobject.Verdict, error) {
		if providerID == "prov-lead" {
			return valueobject.Verdict{Tier: valueobject.TierFrontier}, nil
		}
		return valueobject.Verdict{Tier: valueobject.TierSmall}, nil
	}
	m := callRound(t, "a1", "search", "hits", false)
	m.SetCreatedAt(t0.Add(time.Minute))

	out := deps.brief(context.Background(), drepo.SkillReviewState{Label: "ws"}, lead, []entity.Message{m}, t0.Add(-time.Minute), libraryLine(0, 1<<20))
	for _, want := range []string{
		"segment 1", "segment 2", "prov-lead/lead-model · tier frontier · lead",
		"prov-side/side-model · tier small · sidekick", "c_side", "--- prov-lead/lead-model",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("brief lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "{{actors}}") || strings.Contains(out, "{{evidence}}") {
		t.Fatal("a placeholder survived rendering")
	}
}

// The brief's library section is one line while a new skill still fits; once
// it cannot, the line says how much room is left — never negative — and what
// the pass may still do.
func TestLibraryLine(t *testing.T) {
	if got := libraryLine(100, 1000); got != "The learned skills use 100 of 1000 bytes (names and descriptions together)." {
		t.Fatalf("room line = %q", got)
	}
	full := libraryLine(900, 1000)
	for _, want := range []string{
		"The learned skills use 900 of 1000 bytes (names and descriptions together), so only 100 bytes are left for a new skill's name and description.",
		"A `create` that needs more is refused, and so is every `skill_nominate`.",
		"A `patch` that does not lengthen a description still passes.",
		"name that class in your reply and make no change.",
	} {
		if !strings.Contains(full, want) {
			t.Fatalf("full line lacks %q:\n%s", want, full)
		}
	}
	if got := libraryLine(1200, 1000); !strings.Contains(got, "so only 0 bytes are left") {
		t.Fatalf("over-budget line = %q, want a clamped zero", got)
	}
}

// The rendered brief carries the library line and leaves no placeholder.
func TestBriefRendersTheLibraryLine(t *testing.T) {
	deps := ReviewDeps{Instructions: "Scope {{scope}}.\nLibrary:\n{{library}}\nEvidence:\n{{evidence}}"}
	out := deps.brief(context.Background(), drepo.SkillReviewState{Label: "ws"}, nil, nil, time.Now(), libraryLine(900, 1000))
	if !strings.Contains(out, "so only 100 bytes are left") {
		t.Fatalf("brief lacks the library line:\n%s", out)
	}
	if strings.Contains(out, "{{") {
		t.Fatalf("a placeholder survived rendering:\n%s", out)
	}
}

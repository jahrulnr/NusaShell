package appbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// recStoreFake is the Recordings port the native recording tests drive:
// Start hands out a recWriterFake and records the session label.
type recStoreFake struct {
	mu       sync.Mutex
	started  []recStartArgs
	writers  []*recWriterFake
	startErr error
}

type recStartArgs struct {
	sessionID string
	convID    string
	profile   string
	env       string
}

func (s *recStoreFake) Start(sessionID, conversationID, profile, env string, mask func(string) string) (drepo.RecordingWriter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, recStartArgs{sessionID, conversationID, profile, env})
	if s.startErr != nil {
		return nil, s.startErr
	}
	w := newRecWriterFake()
	s.writers = append(s.writers, w)
	return w, nil
}

func (s *recStoreFake) Get(string) (drepo.RecordingReader, error) {
	return nil, errors.New("no recording")
}
func (s *recStoreFake) List(string) []drepo.RecordingMeta { return nil }
func (s *recStoreFake) Purge(context.Context) error       { return nil }
func (s *recStoreFake) DeleteConversation(context.Context, string) (int, error) {
	return 0, nil
}

func (s *recStoreFake) starts() []recStartArgs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recStartArgs(nil), s.started...)
}
func (s *recStoreFake) lastWriter() *recWriterFake {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.writers) == 0 {
		return nil
	}
	return s.writers[len(s.writers)-1]
}

// recWriterFake mirrors the real Recorder's contract the native path
// relies on: Append* drop everything unless the status is "recording",
// Pause/Resume flip it, Stop finalizes and closes Done.
type recWriterFake struct {
	mu     sync.Mutex
	status string
	done   chan struct{}
	once   sync.Once

	events []recWriterEvent
	nets   []map[string]any
	doms   []recDomEvent
	meta   drepo.RecordingMeta
}

type recWriterEvent struct {
	origin string
	typ    string
	data   any
}
type recDomEvent struct {
	typ string
	ts  int64
	raw json.RawMessage
}

func newRecWriterFake() *recWriterFake {
	return &recWriterFake{
		status: "recording",
		done:   make(chan struct{}),
		meta:   drepo.RecordingMeta{ID: "rec-1", Status: "recording"},
	}
}

func (w *recWriterFake) Append(origin, typ string, data any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "recording" {
		return
	}
	w.events = append(w.events, recWriterEvent{origin, typ, data})
}

func (w *recWriterFake) AppendRaw(origin, typ string, ts int64, raw json.RawMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "recording" {
		return
	}
	w.events = append(w.events, recWriterEvent{origin, typ, json.RawMessage(raw)})
}

func (w *recWriterFake) AppendNet(fields map[string]any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "recording" || fields == nil {
		return
	}
	w.nets = append(w.nets, fields)
}

// AppendDOMBatch parses the payload like the real store does — a JSON
// array, or the same array inside a JSON string — and records one dom
// event per entry.
func (w *recWriterFake) AppendDOMBatch(payload []byte) {
	var evs []json.RawMessage
	if json.Unmarshal(payload, &evs) != nil {
		var nested string
		if json.Unmarshal(payload, &nested) != nil || json.Unmarshal([]byte(nested), &evs) != nil {
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "recording" {
		return
	}
	for _, raw := range evs {
		var head struct {
			T  string `json:"t"`
			TS int64  `json:"ts"`
		}
		if json.Unmarshal(raw, &head) != nil || head.T == "" {
			continue
		}
		w.doms = append(w.doms, recDomEvent{typ: head.T, ts: head.TS, raw: raw})
	}
}

func (w *recWriterFake) DownloadsDir() string  { return "/tmp/rec-downloads" }
func (w *recWriterFake) Done() <-chan struct{} { return w.done }

func (w *recWriterFake) Pause() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "recording" {
		return errors.New("recording is " + w.status)
	}
	w.status = "paused"
	w.meta.Status = "paused"
	return nil
}
func (w *recWriterFake) Resume() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status != "paused" {
		return errors.New("recording is " + w.status)
	}
	w.status = "recording"
	w.meta.Status = "recording"
	return nil
}
func (w *recWriterFake) Stop() (*drepo.RecordingMeta, error) {
	w.mu.Lock()
	w.status = "completed"
	w.meta.Status = "completed"
	m := w.meta
	w.mu.Unlock()
	w.once.Do(func() { close(w.done) })
	return &m, nil
}

func (w *recWriterFake) Meta() drepo.RecordingMeta {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.meta
}
func (w *recWriterFake) Events(int64, int, []string) ([]drepo.RecordingEvent, int64, bool) {
	return nil, 0, true
}
func (w *recWriterFake) Network(int64, int) ([]json.RawMessage, int64, bool) {
	return nil, 0, true
}
func (w *recWriterFake) Summary() (string, error) { return "", errors.New("none") }
func (w *recWriterFake) Artifact(string) ([]byte, string, error) {
	return nil, "", errors.New("none")
}

func (w *recWriterFake) snapshot() (events []recWriterEvent, nets []map[string]any, doms []recDomEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]recWriterEvent(nil), w.events...),
		append([]map[string]any(nil), w.nets...),
		append([]recDomEvent(nil), w.doms...)
}

// drainMaps lazily initializes the fake's per-tab drain sources — the
// constructor leaves them nil like the other optional sources.
func (f *nativeFake) drainMaps() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.netEvents == nil {
		f.netEvents = map[string][]dservice.NativeNetEvent{}
	}
	if f.navEvents == nil {
		f.navEvents = map[string][]dservice.NativeNavEvent{}
	}
}

// lastTabID is the room's newest tab — the one the room acts on.
func (f *nativeFake) lastTabID(roomID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	tabs := f.tabs[roomID]
	if len(tabs) == 0 {
		return ""
	}
	return tabs[len(tabs)-1].ID
}

// tabsOf copies the room's tab list.
func (f *nativeFake) tabsOf(roomID string) []dservice.NativeBrowserTab {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.NativeBrowserTab(nil), f.tabs[roomID]...)
}

// nativeRecFixture is the native fixture plus a fast recording tick and
// a store the test can inspect.
func nativeRecFixture(t *testing.T) (*App, *connectorFake, *nativeFake, *recStoreFake) {
	t.Helper()
	app, conn, _, _ := nativeFixture(t)
	app.recTick = time.Millisecond
	store := &recStoreFake{}
	app.recordings = store
	return app, conn, conn.live(t), store
}

// recDrainControl is the canned answer the recording drain evaluate
// gets; the default is an empty batch.
type recDrainControl struct {
	batch atomic.Value // json.RawMessage
	lives atomic.Value // []bool, parallel to drain calls
}

func (c *recDrainControl) install(nb *nativeFake) *int64 {
	var drains int64
	c.batch.Store(json.RawMessage("[]"))
	c.lives.Store([]bool{})
	nb.evalFunc = func(expr string, _, live bool) (json.RawMessage, error) {
		if !strings.Contains(expr, "__nusaRecTake") {
			return json.RawMessage("null"), nil
		}
		atomic.AddInt64(&drains, 1)
		lives := append([]bool(nil), c.lives.Load().([]bool)...)
		lives = append(lives, live)
		c.lives.Store(lives)
		return c.batch.Load().(json.RawMessage), nil
	}
	return &drains
}

func (c *recDrainControl) setBatch(raw string) { c.batch.Store(json.RawMessage(raw)) }
func (c *recDrainControl) drainLives() []bool {
	return append([]bool(nil), c.lives.Load().([]bool)...)
}

func waitForCond(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// eventData marshals an appended event's data for field assertions.
func eventData(t *testing.T, ev recWriterEvent) map[string]any {
	t.Helper()
	raw, err := json.Marshal(ev.data)
	if err != nil {
		t.Fatalf("event data: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("event data not an object: %s", raw)
	}
	return m
}

// hasEvent reports whether the writer saw an event of origin/type whose
// data marshals to want (a subset match on the given keys).
func hasEvent(events []recWriterEvent, origin, typ string, want map[string]any) bool {
	for _, ev := range events {
		if ev.origin != origin || ev.typ != typ {
			continue
		}
		raw, err := json.Marshal(ev.data)
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		ok := true
		for k, v := range want {
			if m[k] != v {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// Start on a native room opens the labelled recording, installs the tap
// on every live tab, and the loop drains each tab into it.
func TestNativeStartRecordingCapturesTabs(t *testing.T) {
	app, _, nb, store := nativeRecFixture(t)
	ctx := context.Background()
	drn := &recDrainControl{}
	drains := drn.install(nb)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	tabID := nb.lastTabID("c1")
	// Pre-start ring history must not backfill into the recording.
	nb.drainMaps()
	nb.mu.Lock()
	nb.netEvents[tabID] = []dservice.NativeNetEvent{
		{Seq: 1, Kind: "request", RequestID: "old1", URL: "https://a.test/old", Method: "GET", ResourceType: "Document", Time: 1000},
	}
	nb.navEvents[tabID] = []dservice.NativeNavEvent{
		{Seq: 1, Kind: "navigate", URL: "https://a.test/old", Time: 1000},
	}
	nb.mu.Unlock()
	drn.setBatch(`[{"t":"click","ts":42,"x":1}]`)

	meta, err := app.StartRecording(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Status != "recording" {
		t.Fatalf("meta = %+v", meta)
	}
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok || st.Recording == nil || st.Recording.ID != meta.ID || st.Recording.Status != "recording" {
		t.Fatalf("status recording = %+v ok=%v err=%v", st.Recording, ok, err)
	}
	starts := store.starts()
	if len(starts) != 1 || starts[0] != (recStartArgs{"c1/native", "c1", "native", ""}) {
		t.Fatalf("recordings.Start = %+v", starts)
	}
	w := store.lastWriter()
	if w == nil {
		t.Fatal("no writer")
	}

	// The tap installs as a non-immediate init script on the live tab.
	waitForCond(t, "recording tap install", func() bool {
		for _, c := range nb.callsOf("AddInitScript") {
			args, ok := c.args.(struct {
				TabID          string
				Source         string
				RunImmediately bool
			})
			if ok && args.TabID == tabID && args.Source == pagescript.RecordingTap && !args.RunImmediately {
				return true
			}
		}
		return false
	})

	// Cursor init discard-drains the rings, then live events flow.
	waitForCond(t, "cursor init drains", func() bool {
		return nb.count("NetDrain") > 0 && nb.count("NavDrain") > 0
	})
	nb.mu.Lock()
	nb.netEvents[tabID] = append(nb.netEvents[tabID], dservice.NativeNetEvent{
		Seq: 2, Kind: "request", RequestID: "r2", URL: "https://a.test/new", Method: "GET", ResourceType: "Document", Time: 2000,
	})
	nb.navEvents[tabID] = append(nb.navEvents[tabID], dservice.NativeNavEvent{
		Seq: 2, Kind: "navigate", URL: "https://a.test/new", Title: "New", Time: 2000,
	})
	nb.mu.Unlock()

	waitForCond(t, "post-start events recorded", func() bool {
		_, nets, doms := w.snapshot()
		return len(nets) > 0 && len(doms) > 0
	})
	events, nets, doms := w.snapshot()
	// The start-of-recording navigate carries the tab's page; ring
	// history seq 1 never lands, and drain navigates carry no title.
	if !hasEvent(events, "browser", "navigate", map[string]any{"url": "https://a.test/"}) {
		t.Fatalf("no start navigate event in %+v", events)
	}
	foundNav := false
	for _, ev := range events {
		if ev.origin == "browser" && ev.typ == "navigate" {
			m := eventData(t, ev)
			if m["url"] == "https://a.test/old" {
				t.Fatalf("pre-start nav event recorded: %+v", m)
			}
			if m["url"] == "https://a.test/new" {
				foundNav = true
				if _, hasTitle := m["title"]; hasTitle {
					t.Fatalf("drain navigate carried a title: %+v", m)
				}
			}
		}
	}
	if !foundNav {
		t.Fatalf("post-start navigate missing in %+v", events)
	}
	foundNet := false
	for _, line := range nets {
		if line["url"] == "https://a.test/old" {
			t.Fatalf("pre-start net event recorded: %+v", line)
		}
		if line["url"] == "https://a.test/new" && line["stage"] == "request" {
			foundNet = true
		}
	}
	if !foundNet {
		t.Fatalf("post-start net request missing in %+v", nets)
	}
	if len(doms) == 0 || doms[0].typ != "click" {
		t.Fatalf("dom events = %+v", doms)
	}
	// Every drain evaluate ran live — it must not wait on tab.busy.
	for i, live := range drn.drainLives() {
		if !live {
			t.Fatalf("drain call %d ran live=false", i)
		}
	}
	if atomic.LoadInt64(drains) == 0 {
		t.Fatal("no drain evaluates ran")
	}
}

// Pause flips the writer's status — the loop keeps draining (cursors
// advance) but the recorder drops every write, exactly like chromedp.
func TestNativeRecordingPauseResume(t *testing.T) {
	app, _, nb, store := nativeRecFixture(t)
	ctx := context.Background()
	drn := &recDrainControl{}
	drn.install(nb)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	tabID := nb.lastTabID("c1")
	nb.drainMaps()
	drn.setBatch(`[{"t":"click","ts":7}]`)
	if _, err := app.StartRecording(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	w := store.lastWriter()
	waitForCond(t, "first dom event", func() bool {
		_, _, doms := w.snapshot()
		return len(doms) > 0
	})

	if err := app.PauseRecording("c1"); err != nil {
		t.Fatal(err)
	}
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok || st.Recording == nil || st.Recording.Status != "paused" {
		t.Fatalf("paused status = %+v ok=%v err=%v", st.Recording, ok, err)
	}
	// Push events while paused; several ticks must pass with no writes.
	nb.mu.Lock()
	nb.netEvents[tabID] = append(nb.netEvents[tabID], dservice.NativeNetEvent{
		Seq: 50, Kind: "request", RequestID: "p1", URL: "https://a.test/paused", Method: "GET", ResourceType: "XHR", Time: 5000,
	})
	nb.navEvents[tabID] = append(nb.navEvents[tabID], dservice.NativeNavEvent{
		Seq: 50, Kind: "navigate", URL: "https://a.test/paused", Time: 5000,
	})
	nb.mu.Unlock()
	drainsBefore := nb.count("NetDrain")
	time.Sleep(30 * time.Millisecond)
	if drains := nb.count("NetDrain"); drains <= drainsBefore {
		t.Fatalf("loop stopped draining while paused: %d -> %d", drainsBefore, drains)
	}
	events, nets, doms := w.snapshot()
	for _, line := range nets {
		if line["url"] == "https://a.test/paused" {
			t.Fatalf("paused net event recorded: %+v", line)
		}
	}
	for _, ev := range events {
		if m := eventData(t, ev); m["url"] == "https://a.test/paused" {
			t.Fatalf("paused navigate recorded: %+v", m)
		}
	}
	_ = doms

	if err := app.ResumeRecording("c1"); err != nil {
		t.Fatal(err)
	}
	st, _, err = app.Status(ctx, "c1")
	if err != nil || st.Recording == nil || st.Recording.Status != "recording" {
		t.Fatalf("resumed status = %+v err=%v", st.Recording, err)
	}
	nb.mu.Lock()
	nb.netEvents[tabID] = append(nb.netEvents[tabID], dservice.NativeNetEvent{
		Seq: 51, Kind: "request", RequestID: "r1", URL: "https://a.test/resumed", Method: "GET", ResourceType: "XHR", Time: 6000,
	})
	nb.mu.Unlock()
	waitForCond(t, "post-resume net event", func() bool {
		_, nets, _ := w.snapshot()
		for _, line := range nets {
			if line["url"] == "https://a.test/resumed" {
				return true
			}
		}
		return false
	})
}

// Stop flushes every tab's drains once more, removes the tap, stops the
// loop, and finalizes the writer.
func TestNativeRecordingStop(t *testing.T) {
	app, _, nb, store := nativeRecFixture(t)
	ctx := context.Background()
	drn := &recDrainControl{}
	drn.install(nb)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	tabID := nb.lastTabID("c1")
	nb.drainMaps()
	if _, err := app.StartRecording(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	w := store.lastWriter()
	waitForCond(t, "tap install", func() bool {
		return nb.count("AddInitScript") > 0
	})
	// Events pushed just before stop must land via the final flush.
	nb.mu.Lock()
	nb.navEvents[tabID] = append(nb.navEvents[tabID], dservice.NativeNavEvent{
		Seq: 9, Kind: "navigate", URL: "https://a.test/final", Time: 9000,
	})
	nb.mu.Unlock()

	meta, err := app.StopRecording("c1")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Status != "completed" {
		t.Fatalf("meta = %+v", meta)
	}
	// Final flush: the pushed navigate is in the writer.
	events, _, _ := w.snapshot()
	found := false
	for _, ev := range events {
		if ev.typ == "navigate" && eventData(t, ev)["url"] == "https://a.test/final" {
			found = true
		}
	}
	if !found {
		t.Fatalf("final flush missed the navigate: %+v", events)
	}
	// The tap is removed from the tab.
	waitForCond(t, "tap removal", func() bool {
		for _, c := range nb.callsOf("RemoveInitScript") {
			if id, ok := c.args.(string); ok && strings.HasPrefix(id, "init-") {
				return true
			}
		}
		return false
	})
	// The last drain precedes the removal in the bridge call log.
	var lastDrain, firstRemove = -1, -1
	nb.mu.Lock()
	for i, c := range nb.calls {
		if c.name == "NetDrain" || c.name == "NavDrain" || c.name == "Evaluate" {
			lastDrain = i
		}
		if c.name == "RemoveInitScript" && firstRemove < 0 {
			firstRemove = i
		}
	}
	nb.mu.Unlock()
	if firstRemove < 0 || lastDrain > firstRemove {
		t.Fatalf("flush did not precede tap removal: lastDrain=%d firstRemove=%d", lastDrain, firstRemove)
	}
	// The loop is dead: no more drains after a beat.
	time.Sleep(20 * time.Millisecond)
	drains := nb.count("NetDrain") + nb.count("NavDrain")
	time.Sleep(20 * time.Millisecond)
	if got := nb.count("NetDrain") + nb.count("NavDrain"); got != drains {
		t.Fatalf("loop still draining after stop: %d -> %d", drains, got)
	}
	// A second stop is the chromedp 409.
	if _, err := app.StopRecording("c1"); err == nil || !strings.Contains(err.Error(), "no recording is running") {
		t.Fatalf("second stop = %v", err)
	}
}

// A tab opened while a recording runs gets the tap at arm time and its
// cursors start at the arm-time seq — no backfill of earlier history.
func TestNativeRecordingArmDuringRecording(t *testing.T) {
	app, _, nb, store := nativeRecFixture(t)
	ctx := context.Background()
	drn := &recDrainControl{}
	drn.install(nb)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.StartRecording(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	w := store.lastWriter()
	waitForCond(t, "first tab tap", func() bool { return nb.count("AddInitScript") > 0 })

	// tab-2's rings already hold pre-arm history; the arm-time cursor
	// must start past it. The fake's ids are sequential, so the entries
	// can be seeded before the tab exists — Open does not clear them.
	nb.drainMaps()
	nb.mu.Lock()
	nb.netEvents["tab-2"] = []dservice.NativeNetEvent{
		{Seq: 1, Kind: "request", RequestID: "old", URL: "https://b.test/old", Method: "GET", ResourceType: "Document", Time: 100},
	}
	nb.navEvents["tab-2"] = []dservice.NativeNavEvent{
		{Seq: 1, Kind: "navigate", URL: "https://b.test/", Time: 100},
	}
	nb.mu.Unlock()
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	tabs := nb.tabsOf("c1")
	if len(tabs) != 2 {
		t.Fatalf("tabs = %+v", tabs)
	}
	tab2 := tabs[1].ID
	// Post-arm traffic lands after the cursor.
	nb.mu.Lock()
	nb.netEvents[tab2] = append(nb.netEvents[tab2], dservice.NativeNetEvent{
		Seq: 2, Kind: "request", RequestID: "new", URL: "https://b.test/new", Method: "GET", ResourceType: "XHR", Time: 200,
	})
	nb.navEvents[tab2] = append(nb.navEvents[tab2], dservice.NativeNavEvent{
		Seq: 2, Kind: "navigate", URL: "https://b.test/two", Time: 200,
	})
	nb.mu.Unlock()

	// The arm installs the tap on tab2; the loop syncs it — cursor at
	// arm-time seq, so seq 2 lands but seq 1 does not.
	waitForCond(t, "tab2 events", func() bool {
		_, nets, _ := w.snapshot()
		for _, line := range nets {
			if line["url"] == "https://b.test/new" {
				return true
			}
		}
		return false
	})
	_, nets, _ := w.snapshot()
	for _, line := range nets {
		if line["url"] == "https://b.test/old" {
			t.Fatalf("pre-arm net event backfilled: %+v", line)
		}
	}
	var tap2 bool
	for _, c := range nb.callsOf("AddInitScript") {
		args, ok := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if ok && args.TabID == tab2 && args.Source == pagescript.RecordingTap && !args.RunImmediately {
			tap2 = true
		}
	}
	if !tap2 {
		t.Fatalf("no recording tap install on tab2: %+v", nb.callsOf("AddInitScript"))
	}
}

// The network mapping mirrors the chromedp capture's network.jsonl
// lines field for field, minus the CDP-only fields the bridge cannot
// see (documentUrl, initiatorUrl, frameId, ttfb, encoded length,
// redirect detail).
func TestNativeRecNetMapping(t *testing.T) {
	pend := map[string]*nativeRecNetReq{}

	// request → the request line, no CDP-only keys.
	line, netErr := nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 1, Kind: "request", RequestID: "r1", Method: "GET",
		URL: "https://x.test/", ResourceType: "Document", Time: 1000,
	})
	if netErr != nil {
		t.Fatalf("request netErr = %+v", netErr)
	}
	want := map[string]any{
		"stage": "request", "requestId": "r1", "method": "GET",
		"url": "https://x.test/", "type": "Document", "ts": int64(1000),
	}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("request line = %+v, want %+v", line, want)
	}

	// response → status/mime/url plus the pending method; ttfb stays
	// absent (the bridge's wall time cannot express CDP's precision).
	line, netErr = nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 2, Kind: "response", RequestID: "r1", URL: "https://x.test/",
		ResourceType: "Document", Status: 200, MimeType: "text/html", Time: 1200,
	})
	if netErr != nil {
		t.Fatalf("response netErr = %+v", netErr)
	}
	want = map[string]any{
		"stage": "response", "requestId": "r1", "type": "Document", "ts": int64(1200),
		"status": int64(200), "mimeType": "text/html", "url": "https://x.test/", "method": "GET",
	}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("response line = %+v, want %+v", line, want)
	}

	// finished → terminal line with duration from the request clock.
	line, netErr = nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 3, Kind: "finished", RequestID: "r1", Time: 1500,
	})
	if netErr != nil {
		t.Fatalf("finished netErr = %+v", netErr)
	}
	want = map[string]any{
		"stage": "finished", "requestId": "r1", "method": "GET",
		"url": "https://x.test/", "type": "Document", "ts": int64(1500),
		"durationMs": int64(500),
	}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("finished line = %+v, want %+v", line, want)
	}
	if _, still := pend["r1"]; still {
		t.Fatal("pending entry not dropped")
	}

	// A >=400 response writes the line and a network_error event.
	nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 4, Kind: "request", RequestID: "r2", Method: "POST",
		URL: "https://x.test/api", ResourceType: "Fetch", Time: 2000,
	})
	line, netErr = nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 5, Kind: "response", RequestID: "r2", URL: "https://x.test/api",
		ResourceType: "Fetch", Status: 500, MimeType: "application/json", Time: 2100,
	})
	if netErr == nil || netErr["status"] != int64(500) || netErr["url"] != "https://x.test/api" ||
		netErr["method"] != "POST" || netErr["resourceType"] != "Fetch" {
		t.Fatalf("network_error = %+v", netErr)
	}
	if line["stage"] != "response" {
		t.Fatalf("response line = %+v", line)
	}

	// A canceled failure writes the failed line but no error event.
	nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 6, Kind: "request", RequestID: "r3", Method: "GET",
		URL: "https://x.test/nav", ResourceType: "Document", Time: 3000,
	})
	line, netErr = nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 7, Kind: "failed", RequestID: "r3", ErrorText: "net::ERR_ABORTED",
		Canceled: true, Time: 3100,
	})
	if netErr != nil {
		t.Fatalf("canceled failure netErr = %+v", netErr)
	}
	if line["stage"] != "failed" || line["canceled"] != true || line["errorText"] != "net::ERR_ABORTED" {
		t.Fatalf("failed line = %+v", line)
	}
	if line["method"] != "GET" || line["url"] != "https://x.test/nav" || line["type"] != "Document" {
		t.Fatalf("failed line backfill = %+v", line)
	}

	// A real failure writes the line and a network_error with duration.
	nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 8, Kind: "request", RequestID: "r4", Method: "GET",
		URL: "https://x.test/down", ResourceType: "Image", Time: 4000,
	})
	line, netErr = nativeRecNetEvent(pend, dservice.NativeNetEvent{
		Seq: 9, Kind: "failed", RequestID: "r4", ErrorText: "net::ERR_FAILED", Time: 4500,
	})
	if netErr == nil || netErr["error"] != "net::ERR_FAILED" || netErr["durationMs"] != int64(500) {
		t.Fatalf("failure netErr = %+v", netErr)
	}
	if line["stage"] != "failed" || line["durationMs"] != int64(500) {
		t.Fatalf("failed line = %+v", line)
	}
}

// The same preconditions and texts as the chromedp path.
func TestNativeRecordingPreconditions(t *testing.T) {
	ctx := context.Background()

	// No recordings store: the chromedp 503 text.
	app, conn, _, _ := nativeFixture(t)
	app.recTick = time.Millisecond
	conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.StartRecording(ctx, "c1", ""); err == nil ||
		!strings.Contains(err.Error(), "recordings are not available") {
		t.Fatalf("start without store = %v", err)
	}

	app, _, _, _ = nativeRecFixture(t)
	// Pause/Resume/Stop with nothing live: the chromedp 409 text.
	for name, call := range map[string]func() error{
		"pause":  func() error { return app.PauseRecording("c1") },
		"resume": func() error { return app.ResumeRecording("c1") },
		"stop":   func() error { _, err := app.StopRecording("c1"); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "no recording is running") {
			t.Fatalf("%s = %v", name, err)
		}
	}

	// A live lease with no tab is the native 404, like the other
	// tab-scoped controls.
	if _, err := app.StartRecording(ctx, "c1", ""); err == nil ||
		!strings.Contains(err.Error(), "has no open tab") {
		t.Fatalf("start without tab = %v", err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	// A second start conflicts like chromedp.
	if _, err := app.StartRecording(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := app.StartRecording(ctx, "c1", ""); err == nil ||
		!strings.Contains(err.Error(), "a recording is already running") {
		t.Fatalf("second start = %v", err)
	}
	if _, err := app.StopRecording("c1"); err != nil {
		t.Fatal(err)
	}
}

// Page scripts that never wired the tap refuse the recording like the
// other unwired native programs.
func TestNativeRecordingUnwiredScripts(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	app.recTick = time.Millisecond
	store := &recStoreFake{}
	app.recordings = store
	nb := conn.live(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	// Strip the recording programs the fixture wires.
	s := app.pageScripts
	s.RecordingTap = ""
	s.RecordingDrain = ""
	app.UsePageScripts(s)
	if _, err := app.StartRecording(ctx, "c1", ""); err == nil ||
		!strings.Contains(err.Error(), "page scripts are not wired") {
		t.Fatalf("start unwired = %v", err)
	}
	_ = nb
}

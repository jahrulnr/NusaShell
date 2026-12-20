package appbrowser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// chromedpFake is a dservice.Browser that records every call. A live
// native lease must never reach it; the only calls it may see are the
// constructor's OnLogin and Close's session sweep, which are no-ops on a
// room that never opened a chromedp session.
type chromedpFake struct {
	mu    sync.Mutex
	calls []string
}

func (f *chromedpFake) record(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *chromedpFake) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *chromedpFake) called(name string) bool {
	for _, c := range f.recorded() {
		if c == name {
			return true
		}
	}
	return false
}

// assertQuiet fails when the fake saw a call outside the lifecycle
// no-ops a leased room may still trigger.
func (f *chromedpFake) assertQuiet(t *testing.T) {
	t.Helper()
	for _, name := range f.recorded() {
		switch name {
		case "OnLogin", "OnLoad", "Close", "Shutdown":
		default:
			t.Fatalf("chromedp browser was called on a native room: %s (all: %v)", name, f.recorded())
		}
	}
}

func (f *chromedpFake) Open(context.Context, string) (dservice.BrowserSession, error) {
	f.record("Open")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) SwitchProfile(context.Context, string, string) (dservice.BrowserSession, error) {
	f.record("SwitchProfile")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) Profiles() []dservice.BrowserProfile {
	f.record("Profiles")
	return nil
}
func (f *chromedpFake) RestartProfile(string) { f.record("RestartProfile") }
func (f *chromedpFake) DeleteProfile(string) error {
	f.record("DeleteProfile")
	return nil
}
func (f *chromedpFake) ImportSources() []valueobject.BrowserImportSource {
	f.record("ImportSources")
	return nil
}
func (f *chromedpFake) Import(context.Context, dservice.BrowserImportRequest) (dservice.BrowserImportResult, error) {
	f.record("Import")
	return dservice.BrowserImportResult{}, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) OnLogin(func(dservice.BrowserLoginCapture)) { f.record("OnLogin") }
func (f *chromedpFake) OnLoad(func(dservice.BrowserLoaded))        { f.record("OnLoad") }
func (f *chromedpFake) Session(string) (dservice.BrowserSession, bool) {
	f.record("Session")
	return nil, false
}
func (f *chromedpFake) Tabs(string) []dservice.BrowserTab {
	f.record("Tabs")
	return nil
}
func (f *chromedpFake) NewTab(context.Context, string, string) (dservice.BrowserSession, error) {
	f.record("NewTab")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) SelectTab(string, string) (dservice.BrowserSession, error) {
	f.record("SelectTab")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) CloseTab(string, string) error {
	f.record("CloseTab")
	return errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) Close(string) { f.record("Close") }
func (f *chromedpFake) Shutdown()    { f.record("Shutdown") }

// nativeFake is a dservice.NativeBrowser with an in-memory tab set per
// room. err, when set, fails every call — the dead-bridge case.
type nativeFake struct {
	mu       sync.Mutex
	calls    []string
	tabs     map[string][]dservice.NativeBrowserTab
	seq      int
	png      []byte
	snapshot dservice.NativeBrowserSnapshot
	err      error
	// navigateErr fails only Navigate calls — a remembered tab the
	// bridge suddenly reports gone.
	navigateErr error
}

func newNativeFake() *nativeFake {
	return &nativeFake{
		tabs:     map[string][]dservice.NativeBrowserTab{},
		png:      []byte("PNG-BYTES"),
		snapshot: dservice.NativeBrowserSnapshot{Text: "page text", Truncated: true},
	}
}

func (f *nativeFake) record(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *nativeFake) called(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == name {
			return true
		}
	}
	return false
}

func (f *nativeFake) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func (f *nativeFake) len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *nativeFake) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

func (f *nativeFake) fail(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *nativeFake) find(roomID, tabID string) (int, bool) {
	for i, t := range f.tabs[roomID] {
		if t.TabID == tabID {
			return i, true
		}
	}
	return -1, false
}

func (f *nativeFake) Open(_ context.Context, roomID, url string) (dservice.NativeBrowserTab, error) {
	f.record("Open")
	if err := f.currentErr(); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	tab := dservice.NativeBrowserTab{TabID: fmt.Sprintf("tab-%d", f.seq), URL: url, Title: "Native " + url}
	f.tabs[roomID] = append(f.tabs[roomID], tab)
	return tab, nil
}

func (f *nativeFake) List(_ context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
	f.record("List")
	if err := f.currentErr(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.NativeBrowserTab(nil), f.tabs[roomID]...), nil
}

func (f *nativeFake) Navigate(_ context.Context, roomID, tabID, url string) (dservice.NativeBrowserTab, error) {
	f.record("Navigate")
	if err := f.currentErr(); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.navigateErr != nil {
		return dservice.NativeBrowserTab{}, f.navigateErr
	}
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.NativeBrowserTab{}, dservice.ErrTabNotFound
	}
	f.tabs[roomID][i].URL = url
	return f.tabs[roomID][i], nil
}

func (f *nativeFake) Show(_ context.Context, roomID, tabID string) (dservice.NativeBrowserTab, error) {
	f.record("Show")
	if err := f.currentErr(); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.NativeBrowserTab{}, dservice.ErrTabNotFound
	}
	return f.tabs[roomID][i], nil
}

func (f *nativeFake) Close(_ context.Context, roomID, tabID string) error {
	f.record("Close")
	if err := f.currentErr(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.ErrTabNotFound
	}
	f.tabs[roomID] = append(f.tabs[roomID][:i], f.tabs[roomID][i+1:]...)
	return nil
}

func (f *nativeFake) Snapshot(_ context.Context, roomID, tabID string) (dservice.NativeBrowserSnapshot, error) {
	f.record("Snapshot")
	if err := f.currentErr(); err != nil {
		return dservice.NativeBrowserSnapshot{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.NativeBrowserSnapshot{}, dservice.ErrTabNotFound
	}
	snap := f.snapshot
	snap.NativeBrowserTab = f.tabs[roomID][i]
	return snap, nil
}

func (f *nativeFake) Screenshot(_ context.Context, roomID, tabID string) ([]byte, error) {
	f.record("Screenshot")
	if err := f.currentErr(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.find(roomID, tabID); !ok {
		return nil, dservice.ErrTabNotFound
	}
	return append([]byte(nil), f.png...), nil
}

func (f *nativeFake) currentErr() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// connectorFake is the UseNativeConnector double: every connect records
// its coordinates, hands out a fresh nativeFake whose shutdown lands in
// its call log, and fails every connect when err is set. block, when
// non-nil, holds each connect until it closes — the concurrent
// registration test.
type connectorFake struct {
	mu    sync.Mutex
	calls []string
	conns []*nativeFake
	err   error
	block chan struct{}
}

func (c *connectorFake) connect(ctx context.Context, endpoint, token string) (dservice.NativeBrowser, func(), error) {
	c.mu.Lock()
	c.calls = append(c.calls, endpoint+"|"+token)
	c.mu.Unlock()
	if c.block != nil {
		select {
		case <-c.block:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	f := newNativeFake()
	c.mu.Lock()
	c.conns = append(c.conns, f)
	c.mu.Unlock()
	return f, func() { f.record("Shutdown") }, nil
}

func (c *connectorFake) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *connectorFake) conn(i int) *nativeFake {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conns[i]
}

func (c *connectorFake) fail(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
}

// live returns the connection the latest successful connect handed out.
func (c *connectorFake) live(t *testing.T) *nativeFake {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.conns) == 0 {
		t.Fatal("connector never ran")
	}
	return c.conns[len(c.conns)-1]
}

// testClock is the App's now seam, moved by hand.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock { return &testClock{now: time.Now()} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

const (
	nativeTestEndpoint = "http://127.0.0.1:4100/mcp"
	nativeTestToken    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// nativeFixture wires an App with both fakes and a live lease already
// registered; it returns the connector fake and the movable clock.
func nativeFixture(t *testing.T) (*App, *connectorFake, *chromedpFake, *testClock) {
	t.Helper()
	conn, cf, clock := &connectorFake{}, &chromedpFake{}, newTestClock()
	app := New(cf, nil, nil, nil, nil)
	app.now = clock.Now
	app.UseNativeConnector(conn.connect)
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, conn, cf, clock
}

func appErr(t *testing.T, err error) apperror.IAppError {
	t.Helper()
	ae := apperror.As(err)
	if ae.StatusCode() == http.StatusInternalServerError && !errors.Is(err, context.Canceled) {
		t.Fatalf("error did not classify: %v", err)
	}
	return ae
}

// A live lease is Core-wide: every room's supported calls route to the
// one bridge connection — chromedp is never touched.
func TestNativeLeaseSharedAcrossRooms(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	for _, convID := range []string{"c1", "c2"} {
		if _, err := app.Navigate(ctx, convID, "https://a.test/"); err != nil {
			t.Fatalf("navigate %s: %v", convID, err)
		}
	}
	if !nb.called("Open") {
		t.Fatalf("bridge calls = %v", nb.calls)
	}
	// Each room keeps its own remembered tab on the same bridge.
	for _, convID := range []string{"c1", "c2"} {
		st, ok := app.Status(convID)
		if !ok || st.Page.URL != "https://a.test/" {
			t.Fatalf("status %s = %+v %v", convID, st, ok)
		}
	}
	cf.assertQuiet(t)
}

// A lease's supported set runs entirely on the bridge and answers PNG
// screenshots; the chromedp manager is never touched.
func TestNativeRoomSupportedOps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	r, err := app.Navigate(ctx, "c1", "https://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	if r.ImageType != "image/png" || string(r.Image) != "PNG-BYTES" {
		t.Fatalf("navigate result = %+v", r)
	}
	if r.Page.URL != "https://a.test/" || r.Page.Title == "" {
		t.Fatalf("page = %+v", r.Page)
	}
	if !nb.called("Open") || !nb.called("Screenshot") {
		t.Fatalf("native calls = %v", nb.calls)
	}

	// A second Navigate reuses the open tab.
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if opens := nb.count("Open"); opens != 1 {
		t.Fatalf("Open calls = %d, want 1 (second navigate must reuse the tab)", opens)
	}

	snap, err := app.Snapshot(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.Text, "page text") || !strings.Contains(snap.Text, "[truncated]") {
		t.Fatalf("snapshot text = %q", snap.Text)
	}
	if snap.Page.URL != "https://b.test/" {
		t.Fatalf("snapshot page = %+v", snap.Page)
	}

	shot, err := app.Screenshot(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if shot.ImageType != "image/png" || string(shot.Image) != "PNG-BYTES" {
		t.Fatalf("screenshot = %+v", shot)
	}

	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 1 || tabs[0].ID != "tab-1" || !tabs[0].Active || tabs[0].URL != "https://b.test/" {
		t.Fatalf("tabs = %+v", tabs)
	}

	// NewTab opens a second tab and makes it current.
	if _, err := app.NewTab(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatal(err)
	}
	tabs, err = app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 2 || tabs[0].Active || !tabs[1].Active {
		t.Fatalf("tabs after new = %+v", tabs)
	}

	// SelectTab switches back to the first.
	if _, err := app.SelectTab(ctx, "c1", "tab-1"); err != nil {
		t.Fatal(err)
	}
	tabs, err = app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !tabs[0].Active || tabs[1].Active {
		t.Fatalf("tabs after select = %+v", tabs)
	}

	// Start with a URL navigates; empty shows the current tab.
	if err := app.Start(ctx, "c1", "https://d.test/"); err != nil {
		t.Fatal(err)
	}
	if err := app.Start(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	if !nb.called("Show") {
		t.Fatal("empty Start must Show the current tab")
	}

	// CloseTab removes it and clears the current pointer when it was that tab.
	if err := app.CloseTab(ctx, "c1", "tab-2"); err != nil {
		t.Fatal(err)
	}
	tabs, err = app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 1 || tabs[0].ID != "tab-1" {
		t.Fatalf("tabs after close = %+v", tabs)
	}

	cf.assertQuiet(t)
}

// A room with no open tab answers the fixed 404s — never a chromedp
// session.
func TestNativeRoomNoTab(t *testing.T) {
	app, _, cf, _ := nativeFixture(t)
	ctx := context.Background()

	for name, call := range map[string]func() error{
		"Snapshot": func() error { _, err := app.Snapshot(ctx, "c1"); return err },
		"Screenshot": func() error {
			_, err := app.Screenshot(ctx, "c1")
			return err
		},
	} {
		err := call()
		ae := appErr(t, err)
		if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser preview has no open tab" {
			t.Fatalf("%s: %v", name, ae)
		}
	}
	if err := app.Start(ctx, "c1", ""); appErr(t, err).StatusCode() != http.StatusBadRequest {
		t.Fatalf("empty Start on empty room: %v", err)
	}
	// An unknown tab id is the other fixed 404.
	_, err := app.SelectTab(ctx, "c1", "ghost")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser tab is not open" {
		t.Fatalf("SelectTab ghost: %v", ae)
	}
	cf.assertQuiet(t)
}

// A tab the bridge reports gone clears the remembered current and maps
// to the fixed 404; the room recovers on the next call.
func TestNativeRoomTabGone(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	st, ok := app.Status("c1")
	if !ok || st.Page.URL != "https://a.test/" {
		t.Fatalf("status before loss = %+v %v", st, ok)
	}

	nb.mu.Lock()
	nb.navigateErr = dservice.ErrTabNotFound
	nb.mu.Unlock()
	_, err := app.Navigate(ctx, "c1", "https://b.test/")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser tab is not open" {
		t.Fatalf("lost tab: %v", ae)
	}
	if _, ok := app.Status("c1"); ok {
		t.Fatal("remembered state must clear with the lost tab")
	}

	nb.mu.Lock()
	nb.navigateErr = nil
	nb.mu.Unlock()
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatalf("recovery navigate: %v", err)
	}
	cf.assertQuiet(t)
}

// Every room-scoped operation outside the supported set fails 501
// not_implemented before any side effect — and before argument checks.
func TestNativeRoomUnsupportedOps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	badPoint := Point{}
	cases := []struct {
		name string
		call func() error
	}{
		{"History", func() error { _, err := app.History(ctx, "c1", -1); return err }},
		{"Click", func() error { _, err := app.Click(ctx, "c1", ClickInput{Point: badPoint}); return err }},
		{"Hover", func() error { _, err := app.Hover(ctx, "c1", badPoint); return err }},
		{"Type", func() error { _, err := app.Type(ctx, "c1", TypeInput{}); return err }},
		{"Key", func() error { _, err := app.Key(ctx, "c1", "Enter"); return err }},
		{"Scroll", func() error { _, err := app.Scroll(ctx, "c1", ScrollInput{}); return err }},
		{"Select", func() error { _, err := app.Select(ctx, "c1", "e1", []string{"a"}); return err }},
		{"Fill", func() error { _, err := app.Fill(ctx, "c1", nil); return err }},
		{"WaitFor", func() error { _, err := app.WaitFor(ctx, "c1", WaitInput{}); return err }},
		{"Evaluate", func() error { _, err := app.Evaluate(ctx, "c1", "", ""); return err }},
		{"Console", func() error { _, err := app.Console(ctx, "c1"); return err }},
		{"PageConsole", func() error { _, err := app.PageConsole(ctx, "c1"); return err }},
		{"RunScript", func() error { _, err := app.RunScript(ctx, "c1", ""); return err }},
		{"Resize", func() error { _, err := app.Resize(ctx, "c1", 0, 0); return err }},
		{"Emulate", func() error { _, err := app.Emulate(ctx, "c1", DevicePatch{}); return err }},
		{"Profile", func() error { _, err := app.Profile(ctx, "c1", "p"); return err }},
		{"Lock", func() error { _, err := app.Lock(ctx, "c1", true); return err }},
		{"Watch", func() error { _, _, err := app.Watch(ctx, "c1"); return err }},
		{"Annotate", func() error { _, err := app.Annotate(ctx, "c1", AnnotateInput{}); return err }},
		{"PreviewAnnotate", func() error {
			_, err := app.PreviewAnnotate(ctx, "c1", 0, 0)
			return err
		}},
		{"Route", func() error {
			_, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{})
			return err
		}},
		{"Routes", func() error { _, err := app.Routes(ctx, "c1"); return err }},
		{"ClearRoutes", func() error { _, err := app.ClearRoutes(ctx, "c1", ""); return err }},
		{"RouteWS", func() error {
			_, err := app.RouteWS(ctx, "c1", dservice.BrowserWSRouteRule{}, nil)
			return err
		}},
		{"ClearWSRoutes", func() error { _, err := app.ClearWSRoutes(ctx, "c1", nil); return err }},
		{"AddInitScript", func() error {
			_, err := app.AddInitScript(ctx, "c1", "", "", false)
			return err
		}},
		{"RemoveInitScript", func() error { _, err := app.RemoveInitScript(ctx, "c1", ""); return err }},
		{"NetworkLog", func() error { _, err := app.NetworkLog(ctx, "c1", NetFilter{}); return err }},
		{"WaitForResponse", func() error { _, err := app.WaitForResponse(ctx, "c1", NetFilter{}); return err }},
		{"DecideLogin", func() error {
			return app.DecideLogin(ctx, "c1", "l1", true, nil, nil)
		}},
		{"PageLogins", func() error { _, err := app.PageLogins(ctx, "c1"); return err }},
		{"Autofill", func() error { _, err := app.Autofill(ctx, "c1", "l1"); return err }},
		{"VaultFill", func() error { _, err := app.VaultFill(ctx, "c1", "u"); return err }},
		{"StartRecording", func() error {
			_, err := app.StartRecording(ctx, "c1", "")
			return err
		}},
		{"PauseRecording", func() error { return app.PauseRecording("c1") }},
		{"ResumeRecording", func() error { return app.ResumeRecording("c1") }},
		{"StopRecording", func() error { _, err := app.StopRecording("c1"); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			ae := appErr(t, err)
			if ae.StatusCode() != http.StatusNotImplemented || ae.Code() != "not_implemented" ||
				ae.Error() != "the desktop browser preview does not support this operation" {
				t.Fatalf("%s: status=%d code=%q msg=%q", tc.name, ae.StatusCode(), ae.Code(), ae.Error())
			}
		})
	}
	// No bridge traffic and no chromedp traffic for any of them.
	if nb.len() != 0 {
		t.Fatalf("native calls during unsupported ops: %v", nb.calls)
	}
	cf.assertQuiet(t)
}

// A dead bridge is a fixed 503 for the room — never a chromedp fallback,
// and the lease itself stays live.
func TestNativeRoomBridgeDown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bridge error
		status int
		msg    string
	}{
		{"unavailable", dservice.ErrUnavailable, http.StatusServiceUnavailable, "the desktop browser preview is unavailable"},
		{"operation", dservice.ErrOperation, http.StatusBadGateway, "the desktop browser preview could not complete the operation"},
		{"invalid response", dservice.ErrInvalidResponse, http.StatusBadGateway, "the desktop browser preview could not complete the operation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, conn, cf, _ := nativeFixture(t)
			ctx := context.Background()
			nb := conn.live(t)
			nb.fail(tc.bridge)
			_, err := app.Navigate(ctx, "c1", "https://a.test/")
			ae := appErr(t, err)
			if ae.StatusCode() != tc.status || ae.Error() != tc.msg {
				t.Fatalf("got status=%d msg=%q", ae.StatusCode(), ae.Error())
			}
			// The bridge is local, not a provider: the upstream flag stays
			// clear so consumers never split these 5xx as provider failures.
			if ae.IsUpstream() {
				t.Fatalf("bridge failure marked upstream: %v", ae)
			}
			// Bridge-supplied detail never reaches the message.
			if strings.Contains(ae.Error(), tc.bridge.Error()) && tc.status == http.StatusBadGateway {
				t.Fatalf("bridge detail leaked: %q", ae.Error())
			}
			// A bridge failure does not release the lease.
			if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err == nil {
				t.Fatal("second call must still hit the bridge")
			}
			cf.assertQuiet(t)
		})
	}
}

// A caller's own cancellation or deadline comes back from the bridge
// unchanged — never remapped to the room's fixed 5xx.
func TestNativeRoomCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"canceled", context.Canceled},
		{"deadline", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, conn, cf, _ := nativeFixture(t)
			ctx := context.Background()
			nb := conn.live(t)
			nb.fail(tc.err)
			_, err := app.Navigate(ctx, "c1", "https://a.test/")
			if !errors.Is(err, tc.err) {
				t.Fatalf("Navigate = %v, want %v passthrough", err, tc.err)
			}
			_, err = app.Snapshot(ctx, "c1")
			if !errors.Is(err, tc.err) {
				t.Fatalf("Snapshot = %v, want %v passthrough", err, tc.err)
			}
			cf.assertQuiet(t)
		})
	}
}

// Close sweeps the room's tabs through the bridge, and ForgetNative
// drops only that room's remembered set — the lease stays live, so the
// next call is still native.
func TestNativeRoomCloseAndForget(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	app.Close("c1")
	for _, want := range []string{"List", "Close"} {
		if !nb.called(want) {
			t.Fatalf("Close did not %s the native tabs; calls=%v", want, nb.calls)
		}
	}
	// The lease survives: a new Navigate still routes native.
	if _, err := app.Navigate(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatalf("navigate after Close: %v", err)
	}
	if !nb.called("Open") {
		t.Fatal("post-Close navigate must still be native")
	}

	// ForgetNative drops only the room's memory: Status reports closed
	// until the next call re-lists from the still-live bridge.
	app.ForgetNative("c1")
	if _, ok := app.Status("c1"); ok {
		t.Fatal("forgotten room must report closed")
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) == 0 {
		t.Fatalf("post-Forget tabs = %v, %v — the lease must still be live", tabs, err)
	}
	cf.assertQuiet(t)
}

// Status answers from remembered state only — no bridge call — and a
// room that never opened a tab reports closed.
func TestNativeRoomStatusMemoryOnly(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	st, ok := app.Status("c1")
	if !ok {
		t.Fatal("room with tabs must report open")
	}
	if st.Page.URL != "https://b.test/" || len(st.Tabs) != 2 || !st.Tabs[1].Active || st.Tabs[0].Active {
		t.Fatalf("status = %+v", st)
	}

	// Rooms with no remembered tabs report closed — still no bridge
	// call, and the live lease keeps even a stranger room off chromedp.
	for _, convID := range []string{"c2", "c9"} {
		if _, ok := app.Status(convID); ok {
			t.Fatalf("%s must report closed", convID)
		}
	}
	if nb.len() != 0 {
		t.Fatalf("Status called the bridge: %v", nb.calls)
	}
	cf.assertQuiet(t)
}

// statusSession answers State with a fixed value; the embedded interface
// covers the methods Status never calls.
type statusSession struct {
	dservice.BrowserSession
	state dservice.BrowserState
}

func (s *statusSession) State() dservice.BrowserState { return s.state }

// statusBrowser serves one session to Status.
type statusBrowser struct {
	dservice.Browser
	session dservice.BrowserSession
}

func (b *statusBrowser) Session(string) (dservice.BrowserSession, bool) { return b.session, true }

// A single native tab still lists: the status carries Native and the
// one-tab Tabs entry marked active, from memory alone.
func TestNativeRoomStatusSingleTab(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	st, ok := app.Status("c1")
	if !ok {
		t.Fatal("room with one tab must report open")
	}
	if !st.Native {
		t.Fatal("native status must carry Native")
	}
	if len(st.Tabs) != 1 || st.Tabs[0].ID != "tab-1" || !st.Tabs[0].Active ||
		st.Tabs[0].URL != "https://a.test/" {
		t.Fatalf("tabs = %+v", st.Tabs)
	}
	if nb.len() != 0 {
		t.Fatalf("Status called the bridge: %v", nb.calls)
	}
	cf.assertQuiet(t)
}

// A chromedp session's status never sets Native.
func TestChromedpStatusNativeFalse(t *testing.T) {
	app := &App{browser: &statusBrowser{session: &statusSession{
		state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://c.test/"}},
	}}}
	st, ok := app.Status("c1")
	if !ok {
		t.Fatal("chromedp room must report open")
	}
	if st.Native {
		t.Fatal("chromedp status must not set Native")
	}
}

// The native address rule refuses anything but http(s) without
// credentials — before the bridge sees it.
func TestNativeRoomBadURL(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	for _, raw := range []string{
		"about:blank", "ftp://x.test/", "https://user:pw@x.test/",
		"example.com", "javascript:alert(1)", "//x.test/path", "",
	} {
		_, err := app.Navigate(ctx, "c1", raw)
		ae := appErr(t, err)
		if ae.StatusCode() != http.StatusBadRequest {
			t.Fatalf("Navigate(%q): status=%d msg=%q", raw, ae.StatusCode(), ae.Error())
		}
	}
	if nb.len() != 0 {
		t.Fatalf("bad URLs reached the bridge: %v", nb.calls)
	}
	cf.assertQuiet(t)
}

// Without a lease every room is chromedp — a wired connector alone
// routes nothing.
func TestNoLeaseRoomUsesChromedp(t *testing.T) {
	conn, cf := &connectorFake{}, &chromedpFake{}
	app := New(cf, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	ctx := context.Background()

	tabs, err := app.Tabs(ctx, "c9")
	if err != nil || tabs != nil {
		t.Fatalf("Tabs = %v, %v", tabs, err)
	}
	if _, ok := app.Status("c9"); ok {
		t.Fatal("room reported open")
	}
	_, err = app.Navigate(ctx, "c9", "https://a.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("navigate = %v", err)
	}
	if !cf.called("Open") {
		t.Fatal("navigate must reach the chromedp manager")
	}
	if conn.callCount() != 0 {
		t.Fatal("connector ran without a registration")
	}
}

// A same-credentials registration only refreshes the lease: no second
// connect, no shutdown — and the TTL restarts from the refresh.
func TestNativeLeaseRefresh(t *testing.T) {
	app, conn, cf, clock := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	clock.Add(14 * time.Second)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate at t+14s: %v", err)
	}
	if err := app.RegisterNative(ctx, nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	if got := conn.callCount(); got != 1 {
		t.Fatalf("connector calls = %d, want 1 (refresh must not reconnect)", got)
	}
	if nb.count("Shutdown") != 0 {
		t.Fatal("refresh shut the connection down")
	}

	clock.Add(6 * time.Second) // t+20s — inside the refreshed TTL
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatalf("navigate at t+20s: %v", err)
	}

	clock.Add(10 * time.Second) // t+30s — past refresh+TTL
	_, err := app.Navigate(ctx, "c1", "https://c.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("navigate at t+30s = %v, want chromedp", err)
	}
	if nb.count("Shutdown") != 1 {
		t.Fatalf("shutdown calls = %d, want 1", nb.count("Shutdown"))
	}
	if !cf.called("Open") {
		t.Fatal("expired lease must route to chromedp")
	}
}

// A registration on different credentials replaces the lease: the old
// connection shuts down once, remembered tabs clear, and calls move to
// the new bridge.
func TestNativeLeaseReplace(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	first := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.Status("c1"); !ok {
		t.Fatal("room must report open before replace")
	}
	callsBefore := first.len()

	if err := app.RegisterNative(ctx, "http://127.0.0.1:4101/mcp",
		"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"); err != nil {
		t.Fatal(err)
	}
	next := conn.live(t)
	if next == first {
		t.Fatal("replace must install a new connection")
	}
	if first.count("Shutdown") != 1 {
		t.Fatalf("old connection shutdown = %d, want 1", first.count("Shutdown"))
	}
	if next.count("Shutdown") != 0 {
		t.Fatal("new connection was shut down")
	}
	// Remembered tabs belonged to the dead bridge: Status is closed
	// until the new bridge lists again.
	if _, ok := app.Status("c1"); ok {
		t.Fatal("remembered tabs must clear on replace")
	}
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	// The dead connection's only new record is its Shutdown.
	if first.len() != callsBefore+1 {
		t.Fatalf("dead connection took new calls: %v", first.calls)
	}
	if !next.called("Open") {
		t.Fatalf("new connection calls = %v", next.calls)
	}
	cf.assertQuiet(t)
}

// An expired lease releases lazily on the next call: chromedp answers,
// shutdown runs once, remembered tabs clear — and a later registration
// starts with empty memory.
func TestNativeLeaseExpiry(t *testing.T) {
	app, conn, cf, clock := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.Status("c1"); !ok {
		t.Fatal("room must report open before expiry")
	}

	clock.Add(nativeLeaseTTL + time.Second)
	_, err := app.Navigate(ctx, "c1", "https://b.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("post-expiry navigate = %v, want chromedp", err)
	}
	if nb.count("Shutdown") != 1 {
		t.Fatalf("shutdown = %d, want 1", nb.count("Shutdown"))
	}
	if !cf.called("Open") {
		t.Fatal("expired lease must route to chromedp")
	}

	// A fresh registration must not resurrect the dead bridge's tabs.
	if err := app.RegisterNative(ctx, "http://127.0.0.1:4101/mcp",
		"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.Status("c1"); ok {
		t.Fatal("remembered tabs must not survive expiry + re-register")
	}
	if _, err := app.Navigate(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatalf("post-re-register navigate: %v", err)
	}
}

// ReleaseNative drops the lease only for its own token.
func TestNativeLeaseRelease(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	app.ReleaseNative("wrong-token")
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("wrong-token release must be a no-op: %v", err)
	}
	if nb.count("Shutdown") != 0 {
		t.Fatal("wrong token released the lease")
	}

	app.ReleaseNative(nativeTestToken)
	if nb.count("Shutdown") != 1 {
		t.Fatalf("shutdown = %d, want 1", nb.count("Shutdown"))
	}
	_, err := app.Navigate(ctx, "c1", "https://b.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("post-release navigate = %v, want chromedp", err)
	}
	// Releasing again is a no-op.
	app.ReleaseNative(nativeTestToken)
	if nb.count("Shutdown") != 1 {
		t.Fatal("second release shut down again")
	}
}

// StopNative releases the lease and is idempotent.
func TestNativeLeaseStop(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	app.StopNative()
	if nb.count("Shutdown") != 1 {
		t.Fatalf("shutdown = %d, want 1", nb.count("Shutdown"))
	}
	app.StopNative() // no-op, no panic
	if nb.count("Shutdown") != 1 {
		t.Fatal("second StopNative shut down again")
	}
	_, err := app.Navigate(ctx, "c1", "https://a.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("post-stop navigate = %v, want chromedp", err)
	}
}

// A failed connect installs nothing and returns the connector's error
// unchanged — sentinels keep their identity.
func TestNativeLeaseConnectError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"invalid config", dservice.ErrInvalidConfig},
		{"unavailable", dservice.ErrUnavailable},
		{"bridge error", errors.New("handshake failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, cf := &connectorFake{}, &chromedpFake{}
			conn.fail(tc.err)
			app := New(cf, nil, nil, nil, nil)
			app.UseNativeConnector(conn.connect)
			err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken)
			if !errors.Is(err, tc.err) {
				t.Fatalf("RegisterNative = %v, want %v", err, tc.err)
			}
			if conn.callCount() != 1 {
				t.Fatalf("connector calls = %d", conn.callCount())
			}
			_, err = app.Navigate(context.Background(), "c1", "https://a.test/")
			if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
				t.Fatalf("navigate = %v, want chromedp — no lease may be installed", err)
			}
		})
	}
}

// Without a connector RegisterNative is unavailable.
func TestNativeLeaseNoConnector(t *testing.T) {
	app := New(&chromedpFake{}, nil, nil, nil, nil)
	err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("RegisterNative = %v, want ErrUnavailable", err)
	}
}

// Two registrations racing install exactly one lease: the loser's
// connection is shut down once, never leaked, and calls route to the
// winner only.
func TestNativeLeaseConcurrentRegister(t *testing.T) {
	conn, cf := &connectorFake{block: make(chan struct{})}, &chromedpFake{}
	app := New(cf, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	ctx := context.Background()

	coords := [2][2]string{
		{"http://127.0.0.1:4100/mcp", strings.Repeat("a", 64)},
		{"http://127.0.0.1:4101/mcp", strings.Repeat("b", 64)},
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = app.RegisterNative(ctx, coords[i][0], coords[i][1])
		}(i)
	}
	// Both connects are in flight before either installs.
	for conn.callCount() < 2 {
		time.Sleep(time.Millisecond)
	}
	close(conn.block)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	if conn.callCount() != 2 {
		t.Fatalf("connector calls = %d, want 2", conn.callCount())
	}

	first, second := conn.conn(0), conn.conn(1)
	if got := first.count("Shutdown") + second.count("Shutdown"); got != 1 {
		t.Fatalf("total shutdowns = %d, want 1", got)
	}
	live, dead := first, second
	if first.count("Shutdown") == 1 {
		live, dead = second, first
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if !live.called("Open") {
		t.Fatalf("live connection calls = %v", live.calls)
	}
	if dead.len() != 1 { // its Shutdown record only
		t.Fatalf("dead connection calls = %v", dead.calls)
	}
	cf.assertQuiet(t)
}

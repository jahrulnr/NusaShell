package appbrowser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// chromedpFake is a dservice.Browser that records every call. A
// native-bound room must never reach it; the only calls it may see are
// the constructor's OnLogin and Close's session sweep, which are no-ops
// on a room that never opened a chromedp session.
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
// no-ops a bound room may still trigger.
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

// nativeFixture wires an App with both fakes; the room binds on demand.
func nativeFixture(t *testing.T) (*App, *nativeFake, *chromedpFake) {
	t.Helper()
	nf, cf := newNativeFake(), &chromedpFake{}
	app := New(cf, nil, nil, nil, nil)
	app.UseNative(nf)
	return app, nf, cf
}

func appErr(t *testing.T, err error) apperror.IAppError {
	t.Helper()
	ae := apperror.As(err)
	if ae.StatusCode() == http.StatusInternalServerError && !errors.Is(err, context.Canceled) {
		t.Fatalf("error did not classify: %v", err)
	}
	return ae
}

// A bound room's supported set runs entirely on the bridge and answers
// PNG screenshots; the chromedp manager is never touched.
func TestNativeRoomSupportedOps(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")
	app.BindNative("c1") // idempotent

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
	if !nf.called("Open") || !nf.called("Screenshot") {
		t.Fatalf("native calls = %v", nf.calls)
	}

	// A second Navigate reuses the open tab.
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	opens := 0
	for _, c := range nf.calls {
		if c == "Open" {
			opens++
		}
	}
	if opens != 1 {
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
	if !nf.called("Show") {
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

// A bound room with no open tab answers the fixed 404s — never a
// chromedp session.
func TestNativeRoomNoTab(t *testing.T) {
	app, _, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")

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
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	st, ok := app.Status("c1")
	if !ok || st.Page.URL != "https://a.test/" {
		t.Fatalf("status before loss = %+v %v", st, ok)
	}

	f := nf
	f.mu.Lock()
	f.navigateErr = dservice.ErrTabNotFound
	f.mu.Unlock()
	_, err := app.Navigate(ctx, "c1", "https://b.test/")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser tab is not open" {
		t.Fatalf("lost tab: %v", ae)
	}
	if _, ok := app.Status("c1"); ok {
		t.Fatal("remembered state must clear with the lost tab")
	}

	f.mu.Lock()
	f.navigateErr = nil
	f.mu.Unlock()
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatalf("recovery navigate: %v", err)
	}
	cf.assertQuiet(t)
}

// Every room-scoped operation outside the supported set fails 501
// not_implemented before any side effect — and before argument checks.
func TestNativeRoomUnsupportedOps(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")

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
	if len(nf.calls) != 0 {
		t.Fatalf("native calls during unsupported ops: %v", nf.calls)
	}
	cf.assertQuiet(t)
}

// A dead bridge is a fixed 503 for the room — never a chromedp fallback.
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
			app, nf, cf := nativeFixture(t)
			ctx := context.Background()
			app.BindNative("c1")
			nf.fail(tc.bridge)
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
			app, nf, cf := nativeFixture(t)
			ctx := context.Background()
			app.BindNative("c1")
			nf.fail(tc.err)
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

// Close sweeps the room's tabs through the bridge, keeps the binding,
// and ForgetNative drops it — the room then routes to chromedp again.
func TestNativeRoomCloseAndForget(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nf.reset()

	app.Close("c1")
	for _, want := range []string{"List", "Close"} {
		if !nf.called(want) {
			t.Fatalf("Close did not %s the native tabs; calls=%v", want, nf.calls)
		}
	}
	// The binding survives: a new Navigate still routes native.
	if _, err := app.Navigate(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatalf("navigate after Close: %v", err)
	}
	if !nf.called("Open") {
		t.Fatal("post-Close navigate must still be native")
	}

	// ForgetNative drops the binding: the same call now reaches chromedp.
	app.ForgetNative("c1")
	_, err := app.Navigate(ctx, "c1", "https://d.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("post-Forget navigate = %v, want the chromedp refusal", err)
	}
	found := false
	for _, c := range cf.recorded() {
		if c == "Open" {
			found = true
		}
	}
	if !found {
		t.Fatalf("chromedp calls = %v, want Open", cf.recorded())
	}
}

// Status answers from remembered state only — no bridge call — and a
// room that was never bound is simply closed.
func TestNativeRoomStatusMemoryOnly(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nf.reset()

	st, ok := app.Status("c1")
	if !ok {
		t.Fatal("bound room with tabs must report open")
	}
	if st.Page.URL != "https://b.test/" || len(st.Tabs) != 2 || !st.Tabs[1].Active || st.Tabs[0].Active {
		t.Fatalf("status = %+v", st)
	}
	if len(nf.calls) != 0 {
		t.Fatalf("Status called the bridge: %v", nf.calls)
	}

	// A bound room that never opened a tab reports closed.
	app.BindNative("c2")
	if _, ok := app.Status("c2"); ok {
		t.Fatal("bound room without tabs must report closed")
	}
	// An unbound room is the chromedp path: no session, closed — and the
	// probe is the only chromedp call the whole test may make.
	if _, ok := app.Status("c9"); ok {
		t.Fatal("unbound room must report closed")
	}
	got := cf.recorded()
	if len(got) != 2 || got[0] != "OnLogin" || got[1] != "Session" {
		t.Fatalf("chromedp calls = %v, want [OnLogin Session]", got)
	}
}

// The native address rule refuses anything but http(s) without
// credentials — before the bridge sees it.
func TestNativeRoomBadURL(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.BindNative("c1")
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
	if len(nf.calls) != 0 {
		t.Fatalf("bad URLs reached the bridge: %v", nf.calls)
	}
	cf.assertQuiet(t)
}

// Rooms outside the binding are untouched: chromedp routing as before.
func TestUnboundRoomUsesChromedp(t *testing.T) {
	app, nf, cf := nativeFixture(t)
	ctx := context.Background()
	app.UseNative(nf)

	tabs, err := app.Tabs(ctx, "c9")
	if err != nil || tabs != nil {
		t.Fatalf("unbound Tabs = %v, %v", tabs, err)
	}
	if _, ok := app.Status("c9"); ok {
		t.Fatal("unbound room reported open")
	}
	_, err = app.Navigate(ctx, "c9", "https://a.test/")
	if err == nil || !strings.Contains(err.Error(), "chromedp must not serve a native room") {
		t.Fatalf("unbound navigate = %v", err)
	}
	if !cf.called("Open") {
		t.Fatal("unbound navigate must reach the chromedp manager")
	}
}

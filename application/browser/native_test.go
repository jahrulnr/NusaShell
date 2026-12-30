package appbrowser

import (
	"context"
	"encoding/json"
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
	servicebrowser "github.com/jahrulnr/nusashell/infrastructure/service/browser"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// chromedpFake is a dservice.Browser that records every call. A live
// native lease must never reach it; the only calls it may see are the
// constructor's OnLogin and Close's session sweep, which are no-ops on a
// room that never opened a chromedp session.
type chromedpFake struct {
	mu    sync.Mutex
	calls []string
	// profiles is the list Profiles answers; nil stays empty.
	profiles []dservice.BrowserProfile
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
	return f.profiles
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
func (f *chromedpFake) TabIcon(string, string) (dservice.BrowserIcon, bool) {
	f.record("TabIcon")
	return dservice.BrowserIcon{}, false
}
func (f *chromedpFake) NewTab(context.Context, string, dservice.BrowserLoad) (dservice.BrowserSession, error) {
	f.record("NewTab")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) AddTab(context.Context, string, dservice.BrowserLoad, bool) (dservice.BrowserSession, error) {
	f.record("AddTab")
	return nil, errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) NavigateTab(context.Context, string, string, dservice.BrowserLoad) error {
	f.record("NavigateTab")
	return errors.New("chromedp must not serve a native room")
}
func (f *chromedpFake) TabHolding(string, string) (string, bool) {
	f.record("TabHolding")
	return "", false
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

// nativeCall is one recorded bridge call: the method name and its args.
type nativeCall struct {
	name string
	args any
}

// nativeFake is a dservice.NativeBrowser with an in-memory tab set per
// room. err fails every call; errs fails one method by name — the
// dead-bridge and per-code cases. A tab_not_found answer also drops the
// tab, as the real bridge's room scope would.
type nativeFake struct {
	// failed is the load error every page the fake loads ends on.
	failed   *dservice.BrowserLoadError
	icon     dservice.BrowserIcon // the icon of every tab
	mu       sync.Mutex
	calls    []nativeCall
	tabs     map[string][]dservice.NativeBrowserTab
	seq      int
	shot     []byte
	shotMime string
	err      error
	errs     map[string]error
	// statePage, when set, is what State answers instead of the tab's
	// remembered page — proof Status reads live, not memory.
	statePage *dservice.BrowserPage
	// notifyCalls records each Notify's title and body in order.
	notifyCalls [][2]string
	// stateCert and statePrompt are the security state State reports
	// beside the page.
	stateCert   *dservice.BrowserCertificate
	statePrompt *dservice.BrowserAuthPrompt
	noHistory   bool
	// evalFunc, when set, answers Evaluate with its own result; calls
	// and failures still record first. evalLive parallels the Evaluate
	// calls in order — the live flag each call carried.
	evalFunc func(expression string, awaitPromise, live bool) (json.RawMessage, error)
	evalLive []bool
	// initSeq numbers AddInitScript identifiers; initHeld maps
	// "roomID/tabID" to the identifiers that tab holds, so
	// RemoveInitScript answers removed like the bridge does.
	initSeq  int
	initHeld map[string]map[string]bool
	// netEvents is the per-tab drain source a test fills; netDropped
	// adds to every drain's dropped count.
	netEvents  map[string][]dservice.NativeNetEvent
	netDropped int64
	// navEvents is the per-tab navigation drain source, same shape.
	navEvents  map[string][]dservice.NativeNavEvent
	navDropped int64
	// fetchQueue is the per-tab pause source a test fills through
	// pushFetch; fetchLive holds the ids still answerable, fetchSignal
	// wakes a waiting FetchWait, fetchGate (when non-nil) parks every
	// FetchAnswer until it closes, and fetchInFlight/fetchMaxInFlight
	// count concurrent answers for the pool-cap test.
	fetchMu          sync.Mutex
	fetchQueue       map[string][]dservice.NativeFetchPause
	fetchLive        map[string]map[string]bool
	fetchSignal      chan struct{}
	fetchGate        chan struct{}
	fetchInFlight    int
	fetchMaxInFlight int
	fetchAnswers     []fetchAnswerRecord
	// openProfiles records the profile each Open carried, in order.
	openProfiles []string
	// profileApplyResult is what ProfileApply answers; applyCalls
	// records each call's proxy and extensions.
	profileApplyResult dservice.NativeProfileApply
	applyCalls         []applyCall
	// listFunc and navigateFunc let race tests hold bridge answers until
	// another tab has become current.
	listFunc     func(context.Context, string) ([]dservice.NativeBrowserTab, error)
	navigateFunc func(context.Context, string, string, dservice.BrowserLoad) (dservice.BrowserPage, error)
	// identityCalls records each Identity's fields; clears records
	// ProfileClear calls; authAnswers records each AnswerAuth.
	identityCalls []dservice.NativeIdentity
	clears        int
	authAnswers   []authAnswerRecord
}

// applyCall is one ProfileApply invocation's arguments.
type applyCall struct {
	proxy      string
	extensions []string
}

// fetchAnswerRecord is one completed FetchAnswer: the tab, the pause id,
// and the answer sent.
type fetchAnswerRecord struct {
	tabID     string
	requestID string
	answer    dservice.NativeFetchAnswer
}

func newNativeFake() *nativeFake {
	return &nativeFake{
		tabs:        map[string][]dservice.NativeBrowserTab{},
		shot:        []byte("JPEG-BYTES"),
		shotMime:    "image/jpeg",
		errs:        map[string]error{},
		fetchQueue:  map[string][]dservice.NativeFetchPause{},
		fetchLive:   map[string]map[string]bool{},
		fetchSignal: make(chan struct{}, 1),
	}
}

func (f *nativeFake) lastTabID(roomID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	tabs := f.tabs[roomID]
	if len(tabs) == 0 {
		return ""
	}
	return tabs[len(tabs)-1].ID
}

func (f *nativeFake) record(name string, args any) {
	f.mu.Lock()
	f.calls = append(f.calls, nativeCall{name: name, args: args})
	f.mu.Unlock()
}

func (f *nativeFake) called(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.name == name {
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
		if c.name == name {
			n++
		}
	}
	return n
}

// argsOf returns the args of the first call of name.
func (f *nativeFake) argsOf(name string) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.name == name {
			return c.args, true
		}
	}
	return nil, false
}

// callsOf returns every call of name, in order.
func (f *nativeFake) callsOf(name string) []nativeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []nativeCall
	for _, c := range f.calls {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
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

// failCall fails only the named method.
func (f *nativeFake) failCall(name string, err error) {
	f.mu.Lock()
	f.errs[name] = err
	f.mu.Unlock()
}

// healCall clears one method's failure.
func (f *nativeFake) healCall(name string) {
	f.mu.Lock()
	delete(f.errs, name)
	f.mu.Unlock()
}

func (f *nativeFake) find(roomID, tabID string) (int, bool) {
	for i, t := range f.tabs[roomID] {
		if t.ID == tabID {
			return i, true
		}
	}
	return -1, false
}

// callErr resolves the failure for one method; a tab_not_found also
// drops the tab so later lists match the bridge's room scope.
func (f *nativeFake) callErr(name, roomID, tabID string) error {
	f.mu.Lock()
	err := f.err
	if err == nil {
		err = f.errs[name]
	}
	f.mu.Unlock()
	if errors.Is(err, dservice.ErrTabNotFound) && tabID != "" {
		f.mu.Lock()
		if i, ok := f.find(roomID, tabID); ok {
			f.tabs[roomID] = append(f.tabs[roomID][:i], f.tabs[roomID][i+1:]...)
		}
		f.mu.Unlock()
	}
	return err
}

func (f *nativeFake) page(roomID, tabID string) (dservice.BrowserPage, error) {
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.BrowserPage{}, dservice.ErrTabNotFound
	}
	return f.tabs[roomID][i].Page, nil
}

func (f *nativeFake) Open(_ context.Context, roomID, profile string) (dservice.NativeBrowserTab, error) {
	f.record("Open", profile)
	f.mu.Lock()
	f.openProfiles = append(f.openProfiles, profile)
	f.mu.Unlock()
	if err := f.callErr("Open", roomID, ""); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	tab := dservice.NativeBrowserTab{
		ID:   fmt.Sprintf("tab-%d", f.seq),
		Page: dservice.BrowserPage{URL: "about:blank", Title: "about:blank", Width: 1280, Height: 800},
	}
	f.tabs[roomID] = append(f.tabs[roomID], tab)
	return tab, nil
}

func (f *nativeFake) List(ctx context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
	f.record("List", roomID)
	if err := f.callErr("List", roomID, ""); err != nil {
		return nil, err
	}
	f.mu.Lock()
	hook := f.listFunc
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, roomID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.NativeBrowserTab(nil), f.tabs[roomID]...), nil
}

func (f *nativeFake) Icon(_ context.Context, roomID, tabID string) (dservice.BrowserIcon, bool, error) {
	f.record("Icon", tabID)
	if err := f.callErr("Icon", roomID, tabID); err != nil {
		return dservice.BrowserIcon{}, false, err
	}
	return f.icon, f.icon.ID != "", nil
}

func (f *nativeFake) Show(_ context.Context, roomID, tabID string) (dservice.BrowserPage, error) {
	f.record("Show", tabID)
	if err := f.callErr("Show", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Close(_ context.Context, roomID, tabID string) error {
	f.record("Close", tabID)
	if err := f.callErr("Close", roomID, tabID); err != nil {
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

func (f *nativeFake) State(_ context.Context, roomID, tabID string) (dservice.NativeTabState, error) {
	f.record("State", tabID)
	if err := f.callErr("State", roomID, tabID); err != nil {
		return dservice.NativeTabState{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	state := dservice.NativeTabState{Certificate: f.stateCert, AuthPrompt: f.statePrompt}
	if f.statePage != nil {
		state.Page = *f.statePage
		return state, nil
	}
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.NativeTabState{}, dservice.ErrTabNotFound
	}
	state.Page = f.tabs[roomID][i].Page
	return state, nil
}

func (f *nativeFake) Navigate(ctx context.Context, roomID, tabID string, load dservice.BrowserLoad) (dservice.BrowserPage, error) {
	f.record("Navigate", load)
	if err := f.callErr("Navigate", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	f.mu.Lock()
	hook := f.navigateFunc
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, roomID, tabID, load)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.find(roomID, tabID)
	if !ok {
		return dservice.BrowserPage{}, dservice.ErrTabNotFound
	}
	f.tabs[roomID][i].Page.URL = load.URL
	f.tabs[roomID][i].Page.Title = "Native " + load.URL
	f.tabs[roomID][i].Page.Error = f.failed
	return f.tabs[roomID][i].Page, nil
}

func (f *nativeFake) History(_ context.Context, roomID, tabID string, delta int) (dservice.BrowserPage, error) {
	f.record("History", delta)
	if f.noHistory {
		return dservice.BrowserPage{}, dservice.ErrNoHistoryEntry
	}
	if err := f.callErr("History", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Reload(_ context.Context, roomID, tabID string, r dservice.BrowserReload) (dservice.BrowserPage, error) {
	f.record("Reload", r)
	if err := f.callErr("Reload", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Stop(_ context.Context, roomID, tabID string) (dservice.BrowserPage, error) {
	f.record("Stop", tabID)
	if err := f.callErr("Stop", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Mouse(_ context.Context, roomID, tabID string, ev dservice.NativeMouseEvent) (dservice.BrowserPage, error) {
	f.record("Mouse", ev)
	if err := f.callErr("Mouse", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Wheel(_ context.Context, roomID, tabID string, x, y, deltaX, deltaY int) (dservice.BrowserPage, error) {
	f.record("Wheel", [4]int{x, y, deltaX, deltaY})
	if err := f.callErr("Wheel", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) KeyEvent(_ context.Context, roomID, tabID string, ev dservice.NativeKeyEvent) (dservice.BrowserPage, error) {
	f.record("KeyEvent", ev)
	if err := f.callErr("KeyEvent", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) InsertText(_ context.Context, roomID, tabID, text string) (dservice.BrowserPage, error) {
	f.record("InsertText", text)
	if err := f.callErr("InsertText", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Device(_ context.Context, roomID, tabID string, d dservice.NativeDevice) (dservice.BrowserPage, error) {
	f.record("Device", d)
	if err := f.callErr("Device", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	return f.page(roomID, tabID)
}

func (f *nativeFake) Screenshot(_ context.Context, roomID, tabID, format string) ([]byte, string, error) {
	f.record("Screenshot", format)
	if err := f.callErr("Screenshot", roomID, tabID); err != nil {
		return nil, "", err
	}
	if _, ok := f.find(roomID, tabID); !ok {
		return nil, "", dservice.ErrTabNotFound
	}
	mime := "image/png"
	if format == "jpeg" {
		mime = "image/jpeg"
	}
	return append([]byte(nil), f.shot...), mime, nil
}

func (f *nativeFake) Evaluate(_ context.Context, roomID, tabID, expression string, awaitPromise, live bool) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls = append(f.calls, nativeCall{name: "Evaluate", args: expression})
	f.evalLive = append(f.evalLive, live)
	f.mu.Unlock()
	if err := f.callErr("Evaluate", roomID, tabID); err != nil {
		return nil, err
	}
	if f.evalFunc != nil {
		return f.evalFunc(expression, awaitPromise, live)
	}
	return json.RawMessage("null"), nil
}

func (f *nativeFake) AddInitScript(_ context.Context, roomID, tabID, source string, runImmediately bool) (string, error) {
	f.record("AddInitScript", struct {
		TabID          string
		Source         string
		RunImmediately bool
	}{tabID, source, runImmediately})
	if err := f.callErr("AddInitScript", roomID, tabID); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initSeq++
	identifier := fmt.Sprintf("init-%d", f.initSeq)
	key := roomID + "/" + tabID
	if f.initHeld == nil {
		f.initHeld = map[string]map[string]bool{}
	}
	if f.initHeld[key] == nil {
		f.initHeld[key] = map[string]bool{}
	}
	f.initHeld[key][identifier] = true
	return identifier, nil
}

func (f *nativeFake) RemoveInitScript(_ context.Context, roomID, tabID, identifier string) (bool, error) {
	f.record("RemoveInitScript", identifier)
	if err := f.callErr("RemoveInitScript", roomID, tabID); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := roomID + "/" + tabID
	if f.initHeld[key][identifier] {
		delete(f.initHeld[key], identifier)
		return true, nil
	}
	return false, nil
}

func (f *nativeFake) NetDrain(_ context.Context, roomID, tabID string, after int64, limit int) ([]dservice.NativeNetEvent, int64, int64, error) {
	f.record("NetDrain", struct {
		TabID string
		After int64
		Limit int
	}{tabID, after, limit})
	if err := f.callErr("NetDrain", roomID, tabID); err != nil {
		return nil, 0, 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var events []dservice.NativeNetEvent
	for _, ev := range f.netEvents[tabID] {
		if ev.Seq > after {
			events = append(events, ev)
		}
	}
	last := after
	if len(events) > limit {
		events = events[:limit]
	}
	if len(events) > 0 {
		last = events[len(events)-1].Seq
	}
	return events, last, f.netDropped, nil
}

func (f *nativeFake) NavDrain(_ context.Context, roomID, tabID string, after int64, limit int) (dservice.NativeNavDrain, error) {
	f.record("NavDrain", struct {
		TabID string
		After int64
		Limit int
	}{tabID, after, limit})
	if err := f.callErr("NavDrain", roomID, tabID); err != nil {
		return dservice.NativeNavDrain{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var events []dservice.NativeNavEvent
	for _, ev := range f.navEvents[tabID] {
		if ev.Seq > after {
			events = append(events, ev)
		}
	}
	last := after
	if len(events) > limit {
		events = events[:limit]
	}
	if len(events) > 0 {
		last = events[len(events)-1].Seq
	}
	return dservice.NativeNavDrain{Events: events, Last: last, Dropped: f.navDropped}, nil
}

// pushFetch queues one pause for the tab and wakes a waiting FetchWait,
// like the bridge's Fetch.requestPaused fold.
func (f *nativeFake) pushFetch(tabID string, p dservice.NativeFetchPause) {
	f.fetchMu.Lock()
	f.fetchQueue[tabID] = append(f.fetchQueue[tabID], p)
	if f.fetchLive[tabID] == nil {
		f.fetchLive[tabID] = map[string]bool{}
	}
	f.fetchLive[tabID][p.RequestID] = true
	f.fetchMu.Unlock()
	select {
	case f.fetchSignal <- struct{}{}:
	default:
	}
}

// fetchAnswer returns the completed answers so far.
func (f *nativeFake) fetchAnswerLog() []fetchAnswerRecord {
	f.fetchMu.Lock()
	defer f.fetchMu.Unlock()
	return append([]fetchAnswerRecord(nil), f.fetchAnswers...)
}

// fetchInFlightNow reports how many FetchAnswer calls are inside the
// gate right now.
func (f *nativeFake) fetchInFlightNow() int {
	f.fetchMu.Lock()
	defer f.fetchMu.Unlock()
	return f.fetchInFlight
}

// fetchMaxSeen reports the high-water mark of concurrent FetchAnswer
// calls — the pool-cap assertion.
func (f *nativeFake) fetchMaxSeen() int {
	f.fetchMu.Lock()
	defer f.fetchMu.Unlock()
	return f.fetchMaxInFlight
}

// blockFetchAnswers parks every FetchAnswer on gate until it closes;
// pass nil through unblockFetchAnswers to release them.
func (f *nativeFake) blockFetchAnswers(gate chan struct{}) {
	f.fetchMu.Lock()
	f.fetchGate = gate
	f.fetchMu.Unlock()
}

func (f *nativeFake) unblockFetchAnswers() {
	f.blockFetchAnswers(nil)
}

func (f *nativeFake) FetchEnable(_ context.Context, roomID, tabID string, responseStage bool) error {
	f.record("FetchEnable", struct {
		TabID         string
		ResponseStage bool
	}{tabID, responseStage})
	return f.callErr("FetchEnable", roomID, tabID)
}

func (f *nativeFake) FetchDisable(_ context.Context, roomID, tabID string) error {
	f.record("FetchDisable", tabID)
	return f.callErr("FetchDisable", roomID, tabID)
}

func (f *nativeFake) FetchWait(ctx context.Context, roomID, tabID string, timeoutMs int) (*dservice.NativeFetchPause, error) {
	f.record("FetchWait", struct {
		TabID     string
		TimeoutMs int
	}{tabID, timeoutMs})
	if err := f.callErr("FetchWait", roomID, tabID); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		f.fetchMu.Lock()
		queue := f.fetchQueue[tabID]
		if len(queue) > 0 {
			pause := queue[0]
			f.fetchQueue[tabID] = queue[1:]
			f.fetchMu.Unlock()
			return &pause, nil
		}
		f.fetchMu.Unlock()
		if timeoutMs == 0 {
			return nil, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.fetchSignal:
		case <-time.After(min(remaining, 25*time.Millisecond)):
		}
	}
}

func (f *nativeFake) FetchAnswer(ctx context.Context, roomID, tabID, requestID string, a dservice.NativeFetchAnswer) (bool, error) {
	f.record("FetchAnswer", struct {
		TabID     string
		RequestID string
		Answer    dservice.NativeFetchAnswer
	}{tabID, requestID, a})
	if err := f.callErr("FetchAnswer", roomID, tabID); err != nil {
		return false, err
	}
	f.fetchMu.Lock()
	f.fetchInFlight++
	if f.fetchInFlight > f.fetchMaxInFlight {
		f.fetchMaxInFlight = f.fetchInFlight
	}
	gate := f.fetchGate
	f.fetchMu.Unlock()
	defer func() {
		f.fetchMu.Lock()
		f.fetchInFlight--
		f.fetchMu.Unlock()
	}()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	// The id is taken when the answer is processed — a pause the bridge
	// expired while the call waited answers false, like fetchTakeAnswer.
	f.fetchMu.Lock()
	live := f.fetchLive[tabID][requestID]
	if live {
		delete(f.fetchLive[tabID], requestID)
	}
	f.fetchAnswers = append(f.fetchAnswers, fetchAnswerRecord{tabID: tabID, requestID: requestID, answer: a})
	f.fetchMu.Unlock()
	return live, nil
}

func (f *nativeFake) ProfileApply(_ context.Context, roomID, tabID, proxy string, extensions []string) (dservice.NativeProfileApply, error) {
	f.record("ProfileApply", tabID)
	if err := f.callErr("ProfileApply", roomID, tabID); err != nil {
		return dservice.NativeProfileApply{}, err
	}
	f.mu.Lock()
	f.applyCalls = append(f.applyCalls, applyCall{proxy: proxy, extensions: append([]string(nil), extensions...)})
	f.mu.Unlock()
	return f.profileApplyResult, nil
}

func (f *nativeFake) Identity(_ context.Context, roomID, tabID string, id dservice.NativeIdentity) (dservice.BrowserPage, error) {
	f.record("Identity", id)
	if err := f.callErr("Identity", roomID, tabID); err != nil {
		return dservice.BrowserPage{}, err
	}
	f.mu.Lock()
	f.identityCalls = append(f.identityCalls, id)
	f.mu.Unlock()
	return f.page(roomID, tabID)
}

func (f *nativeFake) Notify(_ context.Context, title, body string) error {
	f.record("Notify", title)
	if err := f.callErr("Notify", "", ""); err != nil {
		return err
	}
	f.mu.Lock()
	f.notifyCalls = append(f.notifyCalls, [2]string{title, body})
	f.mu.Unlock()
	return nil
}

func (f *nativeFake) ProfileClear(_ context.Context, profile string) error {
	f.record("ProfileClear", profile)
	if err := f.callErr("ProfileClear", "", ""); err != nil {
		return err
	}
	f.mu.Lock()
	f.clears++
	f.mu.Unlock()
	return nil
}

// authAnswerRecord is one AnswerAuth call's resolved fields.
type authAnswerRecord struct {
	promptID string
	cancel   bool
	username string
	password string
}

func (f *nativeFake) TrustCertificate(_ context.Context, roomID, tabID, host string) error {
	f.record("TrustCertificate", host)
	return f.callErr("TrustCertificate", roomID, tabID)
}

func (f *nativeFake) AnswerAuth(_ context.Context, roomID, tabID, promptID string, cancel bool, username, password string) error {
	f.record("AnswerAuth", promptID)
	if err := f.callErr("AnswerAuth", roomID, tabID); err != nil {
		return err
	}
	f.mu.Lock()
	f.authAnswers = append(f.authAnswers, authAnswerRecord{
		promptID: promptID, cancel: cancel, username: username, password: password,
	})
	f.mu.Unlock()
	return nil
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
	return f, func() { f.record("Shutdown", nil) }, nil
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
func nativeCurrentID(app *App, convID string) string {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.nativeRooms[convID].current.ID
}

func waitNativeSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func nativeFixture(t *testing.T) (*App, *connectorFake, *chromedpFake, *testClock) {
	t.Helper()
	conn, cf, clock := &connectorFake{}, &chromedpFake{}, newTestClock()
	app := New(cf, nil, nil, nil)
	app.now = clock.Now
	app.UseNativeConnector(conn.connect)
	app.UseKeyEvents(testKeyEvents)
	app.UsePageScripts(testPageScripts())
	// The login drain stays parked: only the login tests tick it, so
	// its List/Evaluate calls never interleave a sequence assertion.
	app.loginTick = time.Hour
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, conn, cf, clock
}

// testPageScripts is the fixture's full page-program set — every native
// operation the tests drive has its program wired.
func testPageScripts() PageScripts {
	return PageScripts{
		Snapshot:          pagescript.Snapshot,
		ActionPoint:       pagescript.ActionPoint,
		Focus:             pagescript.Focus,
		Fill:              pagescript.Fill,
		Select:            pagescript.Select,
		WaitText:          pagescript.WaitText,
		Find:              pagescript.Find,
		SnapshotText:      pagescript.SnapshotText,
		ActionPointDecode: pagescript.ActionPointDecode,
		FocusDecode:       pagescript.FocusDecode,
		SelectDecode:      pagescript.SelectDecode,
		FillDecode:        pagescript.FillDecode,
		WaitTextDecode:    pagescript.WaitTextDecode,
		ConsoleTap:        servicebrowser.ConsoleTapJS,
		ConsoleRead:       servicebrowser.ConsoleRead,
		WSShim:            pagescript.WSShim,
		SecretPrep:        pagescript.SecretPrep,
		SecretFinish:      pagescript.SecretFinish,
		LoginTap:          servicebrowser.LoginTapJS,
		LoginDrain:        pagescript.LoginDrain,
		LoginLocate:       pagescript.LoginLocate,
		LoginFocus:        pagescript.LoginFocus,
		LoginCommit:       pagescript.LoginCommit,
		Annotate: AnnotateScripts{
			DescribeAt:       pagescript.AnnotateDescribeAt,
			Picker:           pagescript.AnnotatePicker,
			PickerOff:        pagescript.AnnotatePickerOff,
			PickerRead:       pagescript.AnnotatePickerRead,
			PickerClear:      pagescript.AnnotatePickClear,
			PickerResultRead: pagescript.AnnotatePickerResultRead,
			PageInfo:         pagescript.AnnotatePageInfo,
			MarkerPaint:      pagescript.AnnotateMarkerPaint,
			RegionPaint:      pagescript.AnnotateRegionPaint,
			MarkerRemove:     pagescript.AnnotateMarkerRemove,
			ChromeHide:       pagescript.AnnotateChromeHide,
			ChromeShow:       pagescript.AnnotateChromeShow,
		},
	}
}

func appErr(t *testing.T, err error) apperror.IAppError {
	t.Helper()
	ae := apperror.As(err)
	if ae.StatusCode() == http.StatusInternalServerError && !errors.Is(err, context.Canceled) {
		t.Fatalf("error did not classify: %v", err)
	}
	return ae
}

// testKeyEvents is the fixture's DOM-name → key_event encoder: a fixed
// down/char/up triple per name so a test counts the dispatches a press
// produces without chromedp's table.
func testKeyEvents(name string, modifiers int) ([]dservice.NativeKeyEvent, error) {
	return []dservice.NativeKeyEvent{
		{Type: "keyDown", Key: name, Code: name, WindowsVirtualKeyCode: 13, Modifiers: modifiers},
		{Type: "char", Key: name, Text: name, Modifiers: modifiers},
		{Type: "keyUp", Key: name, Code: name, WindowsVirtualKeyCode: 13, Modifiers: modifiers},
	}, nil
}

// The native and chromedp page-text waits share one cadence and cap;
// this pins them so a change on one side cannot silently drift the
// other.
func TestNativeWaitTiming(t *testing.T) {
	if WaitPollInterval != servicebrowser.WaitPollInterval || WaitTextBound != servicebrowser.WaitTextBound {
		t.Fatalf("native wait timing %v/%v, chromedp %v/%v",
			WaitPollInterval, WaitTextBound, servicebrowser.WaitPollInterval, servicebrowser.WaitTextBound)
	}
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
	// Each room keeps its own tab on the same bridge; Status reads the
	// page live through State.
	for _, convID := range []string{"c1", "c2"} {
		st, ok, err := app.Status(ctx, convID)
		if err != nil {
			t.Fatalf("status %s: %v", convID, err)
		}
		if !ok || st.Page.URL != "https://a.test/" {
			t.Fatalf("status %s = %+v %v", convID, st, ok)
		}
	}
	cf.assertQuiet(t)
}

// A lease's supported set runs entirely on the bridge and answers JPEG
// screenshots; the chromedp manager is never touched.
func TestNativeRoomSupportedOps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	r, err := app.Navigate(ctx, "c1", "https://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	if r.ImageType != "image/jpeg" || string(r.Image) != "JPEG-BYTES" {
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

	shot, err := app.Screenshot(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if shot.ImageType != "image/jpeg" || string(shot.Image) != "JPEG-BYTES" {
		t.Fatalf("screenshot = %+v", shot)
	}
	if fmt, _ := nb.argsOf("Screenshot"); fmt != "jpeg" {
		t.Fatalf("screenshot format = %v, want jpeg", fmt)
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

// P1c4: under a live lease, tab create and select answer the page with
// no image — the Desktop pane already shows the tab, and a screenshot
// of a view the pane has not placed yet fails. Neither call may reach
// the Screenshot port.
func TestNativeTabCreateSelectAnswerNoImage(t *testing.T) {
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
	r, err := app.NewTab(ctx, "c1", "https://c.test/")
	if err != nil {
		t.Fatal(err)
	}
	if r.Page.URL != "https://c.test/" || r.Page.Title == "" {
		t.Fatalf("new tab page = %+v", r.Page)
	}
	if len(r.Image) != 0 || r.ImageType != "" {
		t.Fatalf("new tab result carries an image: type=%q bytes=%d", r.ImageType, len(r.Image))
	}
	if nb.count("Screenshot") != 0 {
		t.Fatalf("NewTab called Screenshot %d times", nb.count("Screenshot"))
	}
	if !nb.called("Open") {
		t.Fatal("NewTab must open a bridge tab")
	}

	nb.reset()
	r, err = app.SelectTab(ctx, "c1", "tab-1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Page.URL != "https://a.test/" {
		t.Fatalf("select tab page = %+v", r.Page)
	}
	if len(r.Image) != 0 || r.ImageType != "" {
		t.Fatalf("select tab result carries an image: type=%q bytes=%d", r.ImageType, len(r.Image))
	}
	if nb.count("Screenshot") != 0 {
		t.Fatalf("SelectTab called Screenshot %d times", nb.count("Screenshot"))
	}
	if !nb.called("Show") {
		t.Fatal("SelectTab must Show the bridge tab")
	}

	cf.assertQuiet(t)
}

// The P1b1 gates each call their port method with the contract's args:
// History takes the ±1 delta, the xy click is move+press+release, hover
// is one move, resize/emulate ride Device, and lock is Core state alone.
func TestNativeRoomPortedOps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	// History forwards the step; a missing entry is the unchanged page,
	// not an error — Session.History's own answer.
	if _, err := app.History(ctx, "c1", -1); err != nil {
		t.Fatal(err)
	}
	if _, err := app.History(ctx, "c1", 1); err != nil {
		t.Fatal(err)
	}
	var deltas []int
	for _, c := range nb.callsOf("History") {
		deltas = append(deltas, c.args.(int))
	}
	if len(deltas) != 2 || deltas[0] != -1 || deltas[1] != 1 {
		t.Fatalf("history deltas = %v", deltas)
	}
	nb.noHistory = true
	r, err := app.History(ctx, "c1", -1)
	if err != nil {
		t.Fatalf("no history entry must not fail: %v", err)
	}
	if r.Page.URL != "https://a.test/" {
		t.Fatalf("no-entry page = %+v, want the unchanged page", r.Page)
	}
	nb.noHistory = false

	// The xy click is the chromedp sequence: move, press, release —
	// fractions resolve against the tab's page like Point.resolve.
	half, quarter := 0.5, 0.25
	if _, err := app.Click(ctx, "c1", ClickInput{Point: Point{X: &half, Y: &quarter}}); err != nil {
		t.Fatal(err)
	}
	// A second room keeps its own tab; click there too for isolation.
	if _, err := app.Navigate(ctx, "c2", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Click(ctx, "c2", ClickInput{
		Point:       Point{X: &half, Y: &quarter},
		Button:      "right",
		DoubleClick: true,
	}); err != nil {
		t.Fatal(err)
	}
	clicks := nb.callsOf("Mouse")
	if len(clicks) != 6 {
		t.Fatalf("mouse calls = %d, want 3 per click", len(clicks))
	}
	want := []dservice.NativeMouseEvent{
		{Type: "move", X: 640, Y: 200, Button: "left", ClickCount: 1},
		{Type: "press", X: 640, Y: 200, Button: "left", ClickCount: 1},
		{Type: "release", X: 640, Y: 200, Button: "left", ClickCount: 1},
		{Type: "move", X: 640, Y: 200, Button: "right", ClickCount: 1},
		{Type: "press", X: 640, Y: 200, Button: "right", ClickCount: 2},
		{Type: "release", X: 640, Y: 200, Button: "right", ClickCount: 2},
	}
	for i, c := range clicks {
		if got := c.args.(dservice.NativeMouseEvent); got != want[i] {
			t.Fatalf("mouse[%d] = %+v, want %+v", i, got, want[i])
		}
	}

	// Hover is one move; fractions again resolve on the page.
	nb.reset()
	if _, err := app.Hover(ctx, "c1", Point{X: &half, Y: &quarter}); err != nil {
		t.Fatal(err)
	}
	moves := nb.callsOf("Mouse")
	if len(moves) != 1 {
		t.Fatalf("hover mouse calls = %d, want 1", len(moves))
	}
	if ev := moves[0].args.(dservice.NativeMouseEvent); ev.Type != "move" || ev.X != 640 || ev.Y != 200 {
		t.Fatalf("hover event = %+v", ev)
	}

	// Resize keeps the room's other device fields and clamps like
	// Session.UpdateDevice; the screenshot follows as jpeg.
	nb.reset()
	if _, err := app.Resize(ctx, "c1", 100, 9000); err != nil {
		t.Fatal(err)
	}
	dev, ok := nb.argsOf("Device")
	if !ok {
		t.Fatal("resize must reach Device")
	}
	nd := dev.(dservice.NativeDevice)
	if nd.Width != 200 || nd.Height != 4096 || nd.DPR != 1 || nd.Mobile || nd.Touch || nd.UserAgent != "" {
		t.Fatalf("device args = %+v", nd)
	}
	if !nb.called("Screenshot") {
		t.Fatal("resize must end in the jpeg screenshot")
	}
	// Re-applying the same size is a no-op on the bridge.
	nb.reset()
	if _, err := app.Resize(ctx, "c1", 100, 9000); err != nil {
		t.Fatal(err)
	}
	if nb.called("Device") {
		t.Fatal("unchanged device must not call the bridge")
	}

	// Lock is Core room state: a List to prove the tab exists, nothing
	// else on the wire.
	nb.reset()
	r, err = app.Lock(ctx, "c1", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Text, "locked") {
		t.Fatalf("lock text = %q", r.Text)
	}
	for _, c := range nb.calls {
		if c.name != "List" {
			t.Fatalf("lock called the bridge: %v", nb.calls)
		}
	}
	r, err = app.Lock(ctx, "c1", false)
	if err != nil || !strings.Contains(r.Text, "released") {
		t.Fatalf("unlock = %q %v", r.Text, err)
	}
	cf.assertQuiet(t)
}

// #356: a navigate that lands on an open sign-in prompt says so in the
// result text — the realm quoted when the challenge carries one — and a
// state read that fails leaves the navigation result unchanged.
func TestNativeNavigateAuthPrompt(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	// With a realm.
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://a.test", Realm: "staff"}
	r, err := app.Navigate(ctx, "c1", "https://a.test/private")
	if err != nil {
		t.Fatal(err)
	}
	want := `the page waits on an HTTP sign-in for https://a.test (realm "staff"): call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel`
	if r.Text != want {
		t.Fatalf("realm text = %q, want %q", r.Text, want)
	}

	// Without one.
	nb.statePrompt.Realm = ""
	r, err = app.Navigate(ctx, "c1", "https://a.test/other")
	if err != nil {
		t.Fatal(err)
	}
	want = `the page waits on an HTTP sign-in for https://a.test: call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel`
	if r.Text != want {
		t.Fatalf("no-realm text = %q, want %q", r.Text, want)
	}

	// No prompt: the text stays empty.
	nb.statePrompt = nil
	r, err = app.Navigate(ctx, "c1", "https://a.test/plain")
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "" {
		t.Fatalf("plain navigate text = %q, want empty", r.Text)
	}

	// A failed state read does not fail the navigate.
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://a.test", Realm: "staff"}
	nb.failCall("State", errors.New("state read failed"))
	r, err = app.Navigate(ctx, "c1", "https://a.test/down")
	if err != nil {
		t.Fatalf("navigate must survive a failed state read: %v", err)
	}
	if r.Text != "" {
		t.Fatalf("failed-read text = %q, want empty", r.Text)
	}
	nb.healCall("State")
	cf.assertQuiet(t)
}

// #366: opening a tab and loading its first page are two bridge steps.
// Open commits about:blank, the profile's settings and the room's
// scripts land while that blank document is up — a first page parked
// on a sign-in prompt answers no script install — and Navigate loads
// the real page. No init script follows the first navigation.
func TestNativeOpenArmsOnBlankBeforeFirstNavigate(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	r, err := app.Navigate(ctx, "c1", "https://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	if r.Page.URL != "https://a.test/" || string(r.Image) != "JPEG-BYTES" {
		t.Fatalf("result = %+v", r)
	}
	want := "List,Open,ProfileApply,Identity,AddInitScript,AddInitScript,Navigate,State,Screenshot"
	if got := strings.Join(namesOf(nb.calls), ","); got != want {
		t.Fatalf("calls = %v, want %s", namesOf(nb.calls), want)
	}
	// Both document-start taps carried runImmediately on the blank
	// document.
	for _, c := range nb.callsOf("AddInitScript") {
		args, ok := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if !ok || !args.RunImmediately {
			t.Fatalf("AddInitScript args = %#v", c.args)
		}
	}
	if prof, _ := nb.argsOf("Open"); prof != "default" {
		t.Fatalf("Open profile = %v, want default", prof)
	}
	cf.assertQuiet(t)
}

// #366: the sign-in prompt line reaches the result on a tab's first
// navigation too — the state read runs after Navigate while the load
// is parked, and the screenshot still answers.
func TestNativeOpenAuthPromptOnFirstPage(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://a.test", Realm: "staff"}

	r, err := app.Navigate(ctx, "c1", "https://a.test/private")
	if err != nil {
		t.Fatal(err)
	}
	want := `the page waits on an HTTP sign-in for https://a.test (realm "staff"): call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel`
	if r.Text != want {
		t.Fatalf("text = %q, want %q", r.Text, want)
	}
	if string(r.Image) != "JPEG-BYTES" {
		t.Fatalf("image = %q, want the jpeg shot", r.Image)
	}
	// The arm still preceded Navigate — the prompt could not have
	// stalled the setup.
	wantCalls := "List,Open,ProfileApply,Identity,AddInitScript,AddInitScript,Navigate,State,Screenshot"
	if got := strings.Join(namesOf(nb.calls), ","); got != wantCalls {
		t.Fatalf("calls = %v, want %s", namesOf(nb.calls), wantCalls)
	}
	cf.assertQuiet(t)
}

func TestNativeBlankTabsAndStart(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	for _, raw := range []string{"", "  "} {
		nb.reset()
		if _, err := app.NewTab(ctx, "c1", raw); err != nil {
			t.Fatalf("NewTab(%q): %v", raw, err)
		}
		if nb.count("Open") != 1 || nb.count("Navigate") != 0 {
			t.Fatalf("NewTab(%q): Open=%d Navigate=%d", raw, nb.count("Open"), nb.count("Navigate"))
		}
		tabs, err := app.Tabs(ctx, "c1")
		if err != nil || len(tabs) == 0 || !tabs[len(tabs)-1].Active || tabs[len(tabs)-1].URL != "about:blank" {
			t.Fatalf("NewTab(%q) tabs = %+v, err %v", raw, tabs, err)
		}
	}

	nb.reset()
	if err := app.Start(ctx, "c2", ""); err != nil {
		t.Fatalf("Start empty room: %v", err)
	}
	if nb.count("Open") != 1 || nb.count("Navigate") != 0 {
		t.Fatalf("Start empty room: Open=%d Navigate=%d", nb.count("Open"), nb.count("Navigate"))
	}
	nb.reset()
	if err := app.Start(ctx, "c2", ""); err != nil {
		t.Fatalf("Start with tab: %v", err)
	}
	if nb.count("Show") != 1 || nb.count("Open") != 0 {
		t.Fatalf("Start with tab: Show=%d Open=%d", nb.count("Show"), nb.count("Open"))
	}
	cf.assertQuiet(t)
}

func TestNativeBlankTabProfileSwitch(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	res, err := app.Profile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 1 || !tabs[0].Active || tabs[0].URL != "about:blank" {
		t.Fatalf("tabs after profile switch = %+v, err %v", tabs, err)
	}
	if nb.openProfiles[len(nb.openProfiles)-1] != "work" || res.Text != "profile: work" {
		t.Fatalf("profile switch = %+v, opens %v", res, nb.openProfiles)
	}
	cf.assertQuiet(t)
}

func TestNativeAdoptsPopupTabs(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddInitScript(ctx, "c1", "window.popupParent = true", "parent-script", false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{Pattern: "**/*", Action: "continue"}); err != nil {
		t.Fatal(err)
	}
	parent := nb.lastTabID("c1")
	popup := dservice.NativeBrowserTab{ID: "popup-1", OpenerID: parent, Page: dservice.BrowserPage{URL: "https://popup.test/", Title: "popup", Width: 1280, Height: 800}}
	nb.mu.Lock()
	nb.tabs["c1"] = append(nb.tabs["c1"], popup)
	nb.mu.Unlock()
	nb.reset()

	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 2 || !tabs[1].Active {
		t.Fatalf("tabs after adoption = %+v", tabs)
	}
	if got := app.nativeProfileOf("c1", popup.ID); got != app.nativeProfileOf("c1", parent) {
		t.Fatalf("popup profile = %q, parent profile = %q", got, app.nativeProfileOf("c1", parent))
	}
	if nb.count("FetchEnable") != 1 {
		t.Fatalf("adoption FetchEnable calls = %d, want 1", nb.count("FetchEnable"))
	}
	for _, method := range []string{"ProfileApply", "Identity", "Device", "AddInitScript"} {
		if nb.count(method) != 0 {
			t.Fatalf("adoption unexpectedly called %s", method)
		}
	}
	if _, err := app.Tabs(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if nb.count("FetchEnable") != 1 {
		t.Fatalf("FetchEnable called again after adoption: %d", nb.count("FetchEnable"))
	}

	app.mu.Lock()
	r := app.nativeRooms["c1"]
	id := r.initScripts[0].Tabs[parent]
	if r.initScripts[0].Tabs[popup.ID] != id || r.wsShim[popup.ID] != r.wsShim[parent] {
		app.mu.Unlock()
		t.Fatalf("adopted scripts/shim not inherited: scripts=%v shim=%v", r.initScripts[0].Tabs, r.wsShim)
	}
	app.mu.Unlock()
	if _, err := app.RemoveInitScript(ctx, "c1", "parent-script"); err != nil {
		t.Fatal(err)
	}
	if len(nb.callsOf("RemoveInitScript")) < 2 || nb.initHeld["c1/"+parent][id] || nb.initHeld["c1/"+popup.ID][id] {
		t.Fatalf("script removal did not clear both inherited identifiers: calls=%v held=%v", nb.callsOf("RemoveInitScript"), nb.initHeld)
	}

	if _, err := app.SelectTab(ctx, "c1", parent); err != nil {
		t.Fatal(err)
	}
	tabs, err = app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 2 || !tabs[0].Active || tabs[1].Active {
		t.Fatalf("select opener after adoption = %+v, err %v", tabs, err)
	}
	cf.assertQuiet(t)
}

func TestNativePopupCloseReturnsToOpener(t *testing.T) {
	for _, mode := range []string{"list disappearance", "noted before disappearance", "CloseTab"} {
		t.Run(mode, func(t *testing.T) {
			app, conn, cf, _ := nativeFixture(t)
			ctx := context.Background()
			nb := conn.live(t)
			if _, err := app.NewTab(ctx, "c1", "https://a.test/"); err != nil {
				t.Fatal(err)
			}
			opener := nb.lastTabID("c1")
			if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
				t.Fatal(err)
			}
			popup := dservice.NativeBrowserTab{ID: "popup-1", OpenerID: opener, Page: dservice.BrowserPage{URL: "https://popup.test/", Title: "popup"}}
			nb.mu.Lock()
			nb.tabs["c1"] = append(nb.tabs["c1"], popup)
			nb.mu.Unlock()
			if _, err := app.Tabs(ctx, "c1"); err != nil {
				t.Fatal(err)
			}
			if mode == "noted before disappearance" {
				if _, err := app.SelectTab(ctx, "c1", popup.ID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "CloseTab" {
				if err := app.CloseTab(ctx, "c1", popup.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				nb.mu.Lock()
				i, _ := nb.find("c1", popup.ID)
				nb.tabs["c1"] = append(nb.tabs["c1"][:i], nb.tabs["c1"][i+1:]...)
				nb.mu.Unlock()
			}
			tabs, err := app.Tabs(ctx, "c1")
			if err != nil || len(tabs) != 2 || !tabs[0].Active || tabs[1].Active {
				t.Fatalf("tabs after popup close = %+v, err %v", tabs, err)
			}
			cf.assertQuiet(t)
		})
	}
}

func TestNativeUnknownPopupOpenerDoesNotChangeCurrent(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	current := nb.lastTabID("c1")
	nb.mu.Lock()
	nb.tabs["c1"] = append(nb.tabs["c1"], dservice.NativeBrowserTab{ID: "stranger", OpenerID: "unknown", Page: dservice.BrowserPage{URL: "https://popup.test/"}})
	nb.mu.Unlock()
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 2 || !tabs[0].Active || tabs[0].ID != current {
		t.Fatalf("unknown-opener tabs = %+v, err %v", tabs, err)
	}
	cf.assertQuiet(t)
}

// #366: NewTab and the profile switch open through the same blank-tab
// sequence and answer the navigated page.
func TestNativeOpenSequenceShared(t *testing.T) {
	app, _, cf, nb, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	r, err := app.NewTab(ctx, "c1", "https://b.test/")
	if err != nil {
		t.Fatal(err)
	}
	if r.Page.URL != "https://b.test/" {
		t.Fatalf("new tab page = %+v", r.Page)
	}
	if len(r.Image) != 0 {
		t.Fatal("NewTab must not screenshot")
	}
	want := "Open,ProfileApply,Identity,AddInitScript,AddInitScript,Navigate"
	if got := strings.Join(namesOf(nb.calls), ","); got != want {
		t.Fatalf("NewTab calls = %v, want %s", namesOf(nb.calls), want)
	}

	// The switch closes the room's tabs and reopens one at the carried
	// URL through the same sequence.
	nb.reset()
	res, err := app.Profile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	if res.Page.URL != "https://b.test/" || res.Text != "profile: work" {
		t.Fatalf("switch = %+v", res)
	}
	got := namesOf(nb.calls)
	openAt := -1
	for i, n := range got {
		if n == "Open" {
			openAt = i
			break
		}
	}
	if openAt < 0 {
		t.Fatalf("switch never opened: %v", got)
	}
	if tail := strings.Join(got[openAt:], ","); tail != want {
		t.Fatalf("switch open tail = %s, want %s (all: %v)", tail, want, got)
	}
	cf.assertQuiet(t)
}

// #366: an untrusted certificate on a tab's first load fails the
// navigate with the same 409 an existing tab gives, and the
// blank-opened tab stays the room's current tab.
func TestNativeOpenCertificateUntrusted(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	// Baseline: the same bridge error on an existing tab.
	nb.failCall("Navigate", dservice.ErrCertificateUntrusted)
	_, err := app.Navigate(ctx, "c1", "https://bad.test/")
	aeExisting := appErr(t, err)
	if aeExisting.StatusCode() != http.StatusConflict {
		t.Fatalf("existing-tab status = %d, want 409", aeExisting.StatusCode())
	}

	// A new tab whose first load meets the certificate.
	_, err = app.NewTab(ctx, "c1", "https://bad.test/")
	aeNew := appErr(t, err)
	if aeNew.StatusCode() != aeExisting.StatusCode() || aeNew.Error() != aeExisting.Error() {
		t.Fatalf("new-tab error = %d %q, want the existing tab's %d %q",
			aeNew.StatusCode(), aeNew.Error(), aeExisting.StatusCode(), aeExisting.Error())
	}
	nb.healCall("Navigate")

	// The failed tab stayed current: the next Navigate reuses it
	// instead of opening a third tab.
	if _, err := app.Navigate(ctx, "c1", "https://ok.test/"); err != nil {
		t.Fatal(err)
	}
	if opens := nb.count("Open"); opens != 2 {
		t.Fatalf("Open calls = %d, want 2 — the failed tab must stay current", opens)
	}
	cf.assertQuiet(t)
}

// #359: the native path's reloads carry the flags — ReloadPage waits
// with {hard,true} and returns the page, its screenshot, and the
// sign-in prompt line; Reload passes hard without waiting; the
// route-driven reloads and a room with no tab answer as before.
func TestNativeReloadFlags(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	// ReloadPage waits for the load and reports the page, its screenshot,
	// and the open sign-in prompt.
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://a.test", Realm: "staff"}
	r, err := app.ReloadPage(ctx, "c1", true)
	if err != nil {
		t.Fatal(err)
	}
	want := `the page waits on an HTTP sign-in for https://a.test (realm "staff"): call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel`
	if r.Text != want {
		t.Fatalf("text = %q, want %q", r.Text, want)
	}
	if r.Page.URL != "https://a.test/" || string(r.Image) != "JPEG-BYTES" || r.ImageType != "image/jpeg" {
		t.Fatalf("result = %+v", r)
	}

	// Reload passes hard through without waiting.
	if err := app.Reload(ctx, "c1", true); err != nil {
		t.Fatal(err)
	}
	if err := app.Reload(ctx, "c1", false); err != nil {
		t.Fatal(err)
	}

	// Route-driven reloads stay plain.
	reload := true
	if _, err := app.RouteWS(ctx, "c1", dservice.BrowserWSRouteRule{
		Pattern: "wss://a.example.com/**", Target: "wss://b.example.com/ws",
	}, &reload); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ClearWSRoutes(ctx, "c1", &reload); err != nil {
		t.Fatal(err)
	}

	wantArgs := []dservice.BrowserReload{
		{Hard: true, Wait: true}, // ReloadPage
		{Hard: true},             // Reload hard
		{},                       // Reload plain
		{},                       // RouteWS reload
		{},                       // ClearWSRoutes reload
	}
	var got []dservice.BrowserReload
	for _, c := range nb.callsOf("Reload") {
		got = append(got, c.args.(dservice.BrowserReload))
	}
	if len(got) != len(wantArgs) {
		t.Fatalf("reload args = %+v, want %+v", got, wantArgs)
	}
	for i := range wantArgs {
		if got[i] != wantArgs[i] {
			t.Fatalf("reload args = %+v, want %+v", got, wantArgs)
		}
	}

	// A room with no tab gets the no-tab error on both entry points.
	if _, err := app.ReloadPage(ctx, "c_empty", false); appErr(t, err).StatusCode() != http.StatusNotFound {
		t.Fatalf("ReloadPage no tab = %v, want 404", err)
	}
	if err := app.Reload(ctx, "c_empty", false); appErr(t, err).StatusCode() != http.StatusNotFound {
		t.Fatalf("Reload no tab = %v, want 404", err)
	}
	cf.assertQuiet(t)
}

// evalJSON marshals a canned Evaluate answer.
func evalJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// composedEval is the fixture Evaluate: it answers each shared program
// by the marker only that program carries, records every expression,
// and asserts the await flag Session.Eval always sets.
func composedEval(evals *[]string, awaited *[]bool, waitCalls *int, waitAfter int) func(string, bool, bool) (json.RawMessage, error) {
	return func(expr string, await, live bool) (json.RawMessage, error) {
		*evals = append(*evals, expr)
		*awaited = append(*awaited, await)
		switch {
		case strings.Contains(expr, "__nusaRefs = refs"):
			return json.RawMessage(`"the snapshot tree"`), nil
		case strings.Contains(expr, "status: 'covered'"):
			return evalJSON(map[string]any{"status": "ok", "x": 100.4, "y": 50.6}), nil
		case strings.Contains(expr, "deepActive"):
			return evalJSON(map[string]any{"status": "ok", "focused": true}), nil
		case strings.Contains(expr, "document.body ? document.body.innerText"):
			*waitCalls++
			return evalJSON(*waitCalls > waitAfter), nil
		case strings.Contains(expr, "matched"):
			return evalJSON(map[string]any{"status": "ok", "detail": "selected 1 of 1"}), nil
		case strings.Contains(expr, ": filled"):
			return evalJSON(map[string]any{"ok": true, "detail": "e1: filled; e2: filled"}), nil
		}
		return json.RawMessage("null"), nil
	}
}

// namesOf flattens a call log to method names for sequence asserts.
func namesOf(calls []nativeCall) []string {
	out := make([]string, len(calls))
	for i, c := range calls {
		out[i] = c.name
	}
	return out
}

// The P1b2 gates compose the chromedp sequences over the bridge's
// evaluate and input tools; each op's port-call order is asserted
// against what Session issues.
func TestNativeRoomComposedOps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	var evals []string
	var awaited []bool
	waitCalls, waitAfter := 0, 2
	nb.evalFunc = composedEval(&evals, &awaited, &waitCalls, waitAfter)

	// Snapshot: List, Evaluate(snapshotJS), State — the tree text is
	// the session formatter's decode of the same program.
	nb.reset()
	r, err := app.Snapshot(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "the snapshot tree" || r.Page.URL != "https://a.test/" {
		t.Fatalf("snapshot = %+v", r)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,State" {
		t.Fatalf("snapshot calls = %v", got)
	}
	if expr, _ := nb.argsOf("Evaluate"); !strings.Contains(expr.(string), "__nusaRefs") {
		t.Fatalf("snapshot expression = %v", expr)
	}

	// Click by ref: List, Evaluate(actionPointExpr), Mouse move+press+release.
	nb.reset()
	if _, err := app.Click(ctx, "c1", ClickInput{Point: Point{Ref: "e1"}}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Mouse,Mouse,Mouse" {
		t.Fatalf("ref click calls = %v", got)
	}
	if expr, _ := nb.argsOf("Evaluate"); !strings.Contains(expr.(string), "covered") {
		t.Fatalf("click expression = %v", expr)
	}
	want := []dservice.NativeMouseEvent{
		{Type: "move", X: 100, Y: 51, Button: "left", ClickCount: 1},
		{Type: "press", X: 100, Y: 51, Button: "left", ClickCount: 1},
		{Type: "release", X: 100, Y: 51, Button: "left", ClickCount: 1},
	}
	for i, c := range nb.callsOf("Mouse") {
		if ev := c.args.(dservice.NativeMouseEvent); ev != want[i] {
			t.Fatalf("click mouse[%d] = %+v, want %+v", i, ev, want[i])
		}
	}

	// Hover by ref: List, Evaluate, one Mouse move at the same point.
	nb.reset()
	if _, err := app.Hover(ctx, "c1", Point{Ref: "e1"}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Mouse" {
		t.Fatalf("ref hover calls = %v", got)
	}
	if ev, _ := nb.argsOf("Mouse"); ev.(dservice.NativeMouseEvent).Type != "move" {
		t.Fatalf("hover event = %+v", ev)
	}

	// Type with focus landing: List, Evaluate(focusExpr), InsertText,
	// then the encoder's Enter sequence as KeyEvents — Session.Type's
	// order, no click when focus succeeds.
	nb.reset()
	if _, err := app.Type(ctx, "c1", TypeInput{Ref: "e1", Text: "hi", Submit: true}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,InsertText,KeyEvent,KeyEvent,KeyEvent" {
		t.Fatalf("type calls = %v", got)
	}
	if text, _ := nb.argsOf("InsertText"); text != "hi" {
		t.Fatalf("insert text = %v", text)
	}
	for _, c := range nb.callsOf("KeyEvent") {
		if ev := c.args.(dservice.NativeKeyEvent); ev.Key != "Enter" {
			t.Fatalf("key event = %+v", ev)
		}
	}

	// Type when focus does not land clicks first — focusExpr reports
	// focused:false, then the actionPoint + click sequence runs.
	nb.evalFunc = func(expr string, await, live bool) (json.RawMessage, error) {
		if strings.Contains(expr, "deepActive") {
			return evalJSON(map[string]any{"status": "ok", "focused": false}), nil
		}
		return composedEval(&evals, &awaited, &waitCalls, waitAfter)(expr, await, live)
	}
	nb.reset()
	if _, err := app.Type(ctx, "c1", TypeInput{Ref: "e1", Text: "yo"}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Evaluate,Mouse,Mouse,Mouse,InsertText" {
		t.Fatalf("unclicked-focus type calls = %v", got)
	}
	nb.evalFunc = composedEval(&evals, &awaited, &waitCalls, waitAfter)

	// Key is the encoder's sequence alone.
	nb.reset()
	if _, err := app.Key(ctx, "c1", "Enter"); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,KeyEvent,KeyEvent,KeyEvent" {
		t.Fatalf("key calls = %v", got)
	}

	// Scroll defaults to the viewport center and keeps zero deltas:
	// Wheel(640,400,0,240) on the 1280x800 page.
	nb.reset()
	if _, err := app.Scroll(ctx, "c1", ScrollInput{DeltaY: 240}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Wheel" {
		t.Fatalf("scroll calls = %v", got)
	}
	if args, _ := nb.argsOf("Wheel"); fmt.Sprint(args) != "[640 400 0 240]" {
		t.Fatalf("wheel args = %v", args)
	}

	// Select evaluates selectExpr and answers the detail as text.
	nb.reset()
	r, err = app.Select(ctx, "c1", "e1", []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "selected 1 of 1" {
		t.Fatalf("select text = %q", r.Text)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,State" {
		t.Fatalf("select calls = %v", got)
	}

	// Fill evaluates fillExpr once for every field, in order.
	nb.reset()
	r, err = app.Fill(ctx, "c1", []dservice.BrowserField{
		{Ref: "e1", Value: "v1"},
		{Ref: "e2", Value: "v2", Type: "text"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "e1: filled; e2: filled" {
		t.Fatalf("fill text = %q", r.Text)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,State" {
		t.Fatalf("fill calls = %v", got)
	}
	expr, _ := nb.argsOf("Evaluate")
	if !strings.Contains(expr.(string), `"e1"`) || !strings.Contains(expr.(string), `"e2"`) {
		t.Fatalf("fill expression = %v", expr)
	}

	// WaitFor time is a local bounded pause: List then State, no eval.
	nb.reset()
	if _, err := app.WaitFor(ctx, "c1", WaitInput{Time: 0.01}); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,State" {
		t.Fatalf("wait-time calls = %v", got)
	}

	// WaitFor text polls the page-text expression until it answers —
	// two falses then a true here.
	nb.reset()
	evals, awaited = evals[:0], awaited[:0]
	waitCalls = 0
	r, err = app.WaitFor(ctx, "c1", WaitInput{Text: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Page.URL != "https://a.test/" {
		t.Fatalf("wait page = %+v", r.Page)
	}
	if got := namesOf(nb.calls); strings.Join(got, ",") != "List,Evaluate,Evaluate,Evaluate,State" {
		t.Fatalf("wait-text calls = %v", got)
	}
	textEvals := 0
	for _, e := range evals {
		if strings.Contains(e, "innerText") {
			textEvals++
		}
	}
	if textEvals != 3 {
		t.Fatalf("text evals = %d, want 3 polls", textEvals)
	}
	for _, a := range awaited {
		if !a {
			t.Fatal("every composed evaluate must await, as Session.Eval does")
		}
	}
	cf.assertQuiet(t)
}

// A page script that throws maps to the same 422 the chromedp eval
// path reports — with the bridge's detail, bounded to one line.
func TestNativeRoomJSError(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.failCall("Evaluate", &dservice.JSException{Detail: "TypeError: boom"})
	_, err := app.Snapshot(ctx, "c1")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusUnprocessableEntity || ae.Error() != "javascript error: TypeError: boom" {
		t.Fatalf("js error = %d %q", ae.StatusCode(), ae.Error())
	}
	cf.assertQuiet(t)
}

// The vault-backed paths stay refused on the native bridge: a secret
// reference in type or fill is 501 before a single bridge call, and a
// secret aimed at a non-text field keeps the chromedp 400.
// The secret rules that hold before any page work: a secret into a
// non-text field keeps the chromedp rule's 400, and a thread with no
// secrets seam refuses references the same way — both decided before
// the bridge sees a call.
func TestNativeRoomSecretRules(t *testing.T) {
	conn, cf, clock := &connectorFake{}, &chromedpFake{}, newTestClock()
	app := New(cf, func(context.Context, string) (map[string]string, error) {
		return map[string]string{"TOKEN": "s3cret"}, nil
	}, nil, nil)
	app.now = clock.Now
	app.UseNativeConnector(conn.connect)
	app.UseKeyEvents(testKeyEvents)
	app.UsePageScripts(testPageScripts())
	app.loginTick = time.Hour
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}

	nb.reset()
	_, err := app.Fill(ctx, "c1", []dservice.BrowserField{{Ref: "e1", Value: "[[env:TOKEN]]", Type: "checkbox"}})
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest || ae.Error() != "secret references go only into text fields" {
		t.Fatalf("secret checkbox = %d %q", ae.StatusCode(), ae.Error())
	}
	if nb.len() != 0 {
		t.Fatalf("rejected fill touched the bridge: %v", nb.calls)
	}

	// No secrets seam: the reference refuses before the bridge too.
	app2, conn2, _, _ := nativeFixture(t)
	nb2 := conn2.live(t)
	if _, err := app2.Navigate(ctx, "c2", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nb2.reset()
	_, err = app2.Type(ctx, "c2", TypeInput{Text: "[[env:TOKEN]]"})
	ae = appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest || ae.Error() != "secret references need an agent with saved environment variables" {
		t.Fatalf("secret without seam = %d %q", ae.StatusCode(), ae.Error())
	}
	if nb2.len() != 0 {
		t.Fatalf("unwired secret touched the bridge: %v", nb2.calls)
	}
	cf.assertQuiet(t)
}

// Each bridge failure code maps to the room's fixed problem; the tab's
// own not-found clears it from memory.
func TestNativeRoomErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"tab not found", dservice.ErrTabNotFound, http.StatusNotFound, "the desktop browser tab is not open"},
		{"tab busy", dservice.ErrTabBusy, http.StatusConflict, "the desktop browser tab is busy; wait and try again"},
		{"tab hidden", dservice.ErrTabHidden, http.StatusConflict, "the desktop browser tab is not shown in the Browser panel"},
		{"tab limit", dservice.ErrTabLimit, http.StatusConflict, "the desktop browser has too many tabs open; close one and try again"},
		{"page timeout", dservice.ErrPageTimeout, http.StatusGatewayTimeout, "the desktop browser operation timed out"},
		{"navigation failed", dservice.ErrNavigationFailed, http.StatusBadGateway, "the desktop browser could not load the page"},
		{"certificate untrusted", dservice.ErrCertificateUntrusted, http.StatusConflict, "The desktop browser certificate is not trusted. Trust it in the Browser panel, then try again."},
		{"unavailable", dservice.ErrUnavailable, http.StatusServiceUnavailable, "the desktop browser preview is unavailable"},
		{"invalid response", dservice.ErrInvalidResponse, http.StatusBadGateway, "the desktop browser preview could not complete the operation"},
		{"operation", dservice.ErrOperation, http.StatusBadGateway, "the desktop browser preview could not complete the operation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, conn, cf, _ := nativeFixture(t)
			ctx := context.Background()
			nb := conn.live(t)
			if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
				t.Fatal(err)
			}
			nb.failCall("History", tc.err)
			_, err := app.History(ctx, "c1", -1)
			ae := appErr(t, err)
			if ae.StatusCode() != tc.status || ae.Error() != tc.msg {
				t.Fatalf("History error = %d %q, want %d %q", ae.StatusCode(), ae.Error(), tc.status, tc.msg)
			}
			// The mapped error never carries bridge detail.
			if strings.Contains(ae.Error(), tc.err.Error()) && tc.err != dservice.ErrOperation {
				t.Fatalf("problem leaks bridge text: %q", ae.Error())
			}
			cf.assertQuiet(t)
		})
	}
}

// A room with no open tab answers the fixed 404s — never a chromedp
// session.
func TestNativeRoomNoTab(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()

	// Every tab-scoped call on an empty room is the fixed 404 — Snapshot
	// included, now that it composes through evaluate.
	if _, err := app.Snapshot(ctx, "c1"); appErr(t, err).StatusCode() != http.StatusNotFound {
		t.Fatalf("Snapshot: %v", err)
	}
	_, err := app.Screenshot(ctx, "c1")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser preview has no open tab" {
		t.Fatalf("Screenshot: %v", ae)
	}
	nb := conn.live(t)
	if err := app.Start(ctx, "c1", ""); err != nil {
		t.Fatalf("empty Start on empty room: %v", err)
	}
	if nb.count("Open") != 1 || nb.count("Navigate") != 0 {
		t.Fatalf("empty Start calls: Open=%d Navigate=%d, want 1 and 0", nb.count("Open"), nb.count("Navigate"))
	}
	// An unknown tab id is the other fixed 404.
	_, err = app.SelectTab(ctx, "c1", "ghost")
	ae = appErr(t, err)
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
	st, ok, err := app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || st.Page.URL != "https://a.test/" {
		t.Fatalf("status before loss = %+v %v", st, ok)
	}

	nb.failCall("Navigate", dservice.ErrTabNotFound)
	_, err = app.Navigate(ctx, "c1", "https://b.test/")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "the desktop browser tab is not open" {
		t.Fatalf("lost tab: %v", ae)
	}
	if _, ok, err := app.Status(ctx, "c1"); err != nil || ok {
		t.Fatalf("lost tab must report closed: %v %v", ok, err)
	}

	nb.healCall("Navigate")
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

	cases := []struct {
		name string
		call func() error
	}{
		{"Watch", func() error { _, _, err := app.Watch(ctx, "c1"); return err }},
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
			_, err = app.History(ctx, "c1", -1)
			if !errors.Is(err, tc.err) {
				t.Fatalf("History = %v, want %v passthrough", err, tc.err)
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

	// ForgetNative drops only the room's memory: the next Status
	// re-lists the still-live bridge and finds the tab again.
	app.ForgetNative("c1")
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok {
		t.Fatalf("post-Forget status = %v %v", ok, err)
	}
	if len(st.Tabs) != 1 {
		t.Fatalf("post-Forget tabs = %+v", st.Tabs)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) == 0 {
		t.Fatalf("post-Forget tabs = %v, %v — the lease must still be live", tabs, err)
	}
	cf.assertQuiet(t)
}

// Status reads live: the page comes from a bounded State call, the tabs
// from List, and the device and lock from Core's per-room memory. A
// room with no tabs reports closed; a State failure is the fixed 502.
func TestNativeRoomStatusLive(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	live := dservice.BrowserPage{URL: "https://live.test/", Title: "Live", Width: 999, Height: 999, Loading: true}
	nb.statePage = &live
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	st, ok, err := app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("room with tabs must report open")
	}
	if st.Page != live {
		t.Fatalf("page = %+v, want the live State read %+v", st.Page, live)
	}
	if !st.Native || st.Device != nativeDefaultDevice || st.Lease.AgentLock {
		t.Fatalf("state = %+v", st)
	}
	if len(st.Tabs) != 2 || !st.Tabs[1].Active || st.Tabs[0].Active {
		t.Fatalf("tabs = %+v", st.Tabs)
	}
	for _, want := range []string{"List", "State"} {
		if !nb.called(want) {
			t.Fatalf("Status did not %s; calls = %v", want, nb.calls)
		}
	}

	// The lock is Core's room state: it shows in this room's status and
	// nowhere else.
	if _, err := app.Lock(ctx, "c1", true); err != nil {
		t.Fatal(err)
	}
	st, ok, err = app.Status(ctx, "c1")
	if err != nil || !ok || !st.Lease.AgentLock {
		t.Fatalf("locked status = %+v %v %v", st, ok, err)
	}
	if _, err := app.Navigate(ctx, "c2", "https://c.test/"); err != nil {
		t.Fatal(err)
	}
	st, ok, err = app.Status(ctx, "c2")
	if err != nil || !ok || st.Lease.AgentLock {
		t.Fatalf("c2 lock leaked from c1: %+v %v %v", st, ok, err)
	}

	// Emulate stores the room's device; Status reports it.
	if _, err := app.Emulate(ctx, "c1", DevicePatch{Preset: "mobile"}); err != nil {
		t.Fatal(err)
	}
	st, _, err = app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Device.Preset != "mobile" || st.Device.Width != 390 || !st.Device.Mobile || !st.Device.Touch {
		t.Fatalf("device = %+v", st.Device)
	}
	if d, _ := nb.argsOf("Device"); d == nil {
		t.Fatal("Emulate did not reach the bridge Device call")
	}

	// A room with no tabs reports closed — the List still ran.
	if _, ok, err := app.Status(ctx, "c9"); err != nil || ok {
		t.Fatalf("empty room = %v %v", ok, err)
	}

	// A State failure is the fixed 502 — never remembered data.
	nb.failCall("State", dservice.ErrOperation)
	_, _, err = app.Status(ctx, "c1")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusBadGateway {
		t.Fatalf("State failure = %v", ae)
	}
	nb.healCall("State")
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
// one-tab Tabs entry marked active, read live through List and State.
func TestNativeRoomStatusSingleTab(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	st, ok, err := app.Status(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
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
	if !nb.called("State") {
		t.Fatalf("Status must read the page live; calls = %v", nb.calls)
	}
	cf.assertQuiet(t)
}

// A chromedp session's status never sets Native.
func TestChromedpStatusNativeFalse(t *testing.T) {
	app := &App{browser: &statusBrowser{session: &statusSession{
		state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://c.test/"}},
	}}}
	st, ok, err := app.Status(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("chromedp room must report open")
	}
	if st.Native {
		t.Fatal("chromedp status must not set Native")
	}
}

// The native address rule is normalizeURL's minus about:blank and
// credentialed addresses — everything else bad is refused before the
// bridge sees it.
func TestNativeRoomBadURL(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	for _, raw := range []string{
		"about:blank", "ftp://x.test/", "https://user:pw@x.test/",
		"user:pw@x.test", "javascript:alert(1)", "//x.test/path", "",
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

// A bare host reaches the bridge with its guessed scheme — a public
// name https, a local one http — and an uppercase scheme normalizes
// the same way, on Navigate, Start, and NewTab alike.
func TestNativeRoomNormalizesAddress(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	// Navigate on an empty room opens the tab; Open commits blank and
	// the bare host arrives at Navigate as https.
	if _, err := app.Navigate(ctx, "c1", "example.com"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "https://example.com" {
		t.Fatalf("Navigate load = %+v (found %v), want https://example.com", load, ok)
	}

	// The next Navigate reuses the tab; localhost arrives as http.
	nb.reset()
	if _, err := app.Navigate(ctx, "c1", "localhost:3000/a"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "http://localhost:3000/a" {
		t.Fatalf("Navigate load = %+v (found %v), want http://localhost:3000/a", load, ok)
	}

	// Start navigates the current tab the same way; the scheme's case
	// folds to lower.
	nb.reset()
	if err := app.Start(ctx, "c1", "HTTPS://example.com/x"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "https://example.com/x" {
		t.Fatalf("Start navigate load = %+v (found %v), want https://example.com/x", load, ok)
	}

	// NewTab opens another tab on the normalized target.
	nb.reset()
	if _, err := app.NewTab(ctx, "c1", "example.com"); err != nil {
		t.Fatal(err)
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || load.URL != "https://example.com" {
		t.Fatalf("NewTab Navigate load = %+v (found %v), want https://example.com", load, ok)
	}
	cf.assertQuiet(t)
}

// Without a lease every room is chromedp — a wired connector alone
// routes nothing.
func TestNoLeaseRoomUsesChromedp(t *testing.T) {
	conn, cf := &connectorFake{}, &chromedpFake{}
	app := New(cf, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	ctx := context.Background()

	tabs, err := app.Tabs(ctx, "c9")
	if err != nil || tabs != nil {
		t.Fatalf("Tabs = %v, %v", tabs, err)
	}
	if _, ok, _ := app.Status(ctx, "c9"); ok {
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
	if _, ok, _ := app.Status(ctx, "c1"); !ok {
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
	if _, ok, _ := app.Status(ctx, "c1"); ok {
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
	if _, ok, _ := app.Status(ctx, "c1"); !ok {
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
	if _, ok, _ := app.Status(ctx, "c1"); ok {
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
			app := New(cf, nil, nil, nil)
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
	app := New(&chromedpFake{}, nil, nil, nil)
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
	app := New(cf, nil, nil, nil)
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

// P2a: scripting on native tabs — evaluate, console, init scripts.

// App.Evaluate on native mirrors Session.Eval: the JSON value comes back
// as "result: <json>", a function argument is invoked through the same
// wrapping, and a page exception is the same 422 javascript error the
// chromedp path answers.
func TestNativeEvaluateParity(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	var awaited []bool
	nb.evalFunc = func(_ string, awaitPromise, _ bool) (json.RawMessage, error) {
		awaited = append(awaited, awaitPromise)
		return json.RawMessage("42"), nil
	}
	nb.reset()

	res, err := app.Evaluate(ctx, "c1", "21 * 2", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "result: 42" {
		t.Fatalf("evaluate text = %q", res.Text)
	}
	res, err = app.Evaluate(ctx, "c1", "", "function () { return 6 * 7; }")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "result: 42" {
		t.Fatalf("function evaluate text = %q", res.Text)
	}
	evals := nb.callsOf("Evaluate")
	if len(evals) != 2 || evals[1].args != "(function () { return 6 * 7; })()" {
		t.Fatalf("evaluate calls = %+v", evals)
	}
	for _, ap := range awaited {
		if !ap {
			t.Fatal("native evaluate did not await promises")
		}
	}

	// A page exception is the chromedp path's 422, text and status.
	nb.failCall("Evaluate", &dservice.JSException{Detail: "boom"})
	_, err = app.Evaluate(ctx, "c1", "throw 1", "")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusUnprocessableEntity || !strings.Contains(ae.Error(), "javascript error: boom") {
		t.Fatalf("js_exception = %d %q", ae.StatusCode(), ae.Error())
	}
	nb.healCall("Evaluate")

	// Empty input is the same 400 on both paths, before any bridge call.
	nb.reset()
	if _, err := app.Evaluate(ctx, "c1", "  ", " "); appErr(t, err).StatusCode() != http.StatusBadRequest {
		t.Fatalf("empty evaluate = %v", err)
	}
	if nb.len() != 0 {
		t.Fatalf("bridge calls for invalid evaluate: %v", nb.calls)
	}

	// RunScript shares the eval path and answers the raw JSON value.
	raw, err := app.RunScript(ctx, "c1", "6 * 7")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "42" {
		t.Fatalf("run script = %s", raw)
	}
	if _, err := app.RunScript(ctx, "c2", "1"); appErr(t, err).StatusCode() != http.StatusNotFound {
		t.Fatalf("run script without a tab = %v", err)
	}
	cf.assertQuiet(t)
}

// The console tap installs on every native tab at open, and the console
// reads evaluate the same buffer expression the chromedp session reads.
func TestNativeConsoleRead(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	// One AddInitScript carried the console tap with runImmediately —
	// the buffer exists in the document open already loaded.
	var taps int
	for _, c := range nb.callsOf("AddInitScript") {
		args := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if args.Source == servicebrowser.ConsoleTapJS {
			taps++
			if !args.RunImmediately {
				t.Fatal("console tap installed without runImmediately")
			}
		}
	}
	if taps != 1 {
		t.Fatalf("console tap installs = %d, want 1", taps)
	}

	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		if expr == servicebrowser.ConsoleRead {
			return json.RawMessage(`[{"level":"log","text":"hello","ts":7},{"level":"error","text":"bad","ts":8}]`), nil
		}
		return json.RawMessage("[]"), nil
	}
	entries, err := app.PageConsole(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Level != "log" || entries[0].Text != "hello" || entries[0].At != 7 ||
		entries[1].Level != "error" || entries[1].Text != "bad" {
		t.Fatalf("page console = %+v", entries)
	}
	res, err := app.Console(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "[log] hello\n[error] bad" {
		t.Fatalf("console text = %q", res.Text)
	}
	// The read went through evaluate with the shared expression.
	evals := nb.callsOf("Evaluate")
	if len(evals) == 0 || evals[len(evals)-1].args != servicebrowser.ConsoleRead {
		t.Fatalf("console read expression = %+v", evals)
	}
	cf.assertQuiet(t)
}

// The room owns the init script list: Add installs on every live tab and
// records the per-tab identifiers, a tab opened later replays the list,
// Remove sweeps every held identifier, an unknown id answers false, and
// a same-id add replaces in place.
func TestNativeInitScripts(t *testing.T) {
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

	res, err := app.AddInitScript(ctx, "c1", "window.stub = 1", "stub", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, `"id": "stub"`) || !strings.Contains(res.Text, `"bytes": 15`) {
		t.Fatalf("add init script text = %q", res.Text)
	}
	adds := nb.callsOf("AddInitScript")
	if len(adds) != 2 {
		t.Fatalf("add init script bridge calls = %d, want one per live tab", len(adds))
	}
	for _, c := range adds {
		args := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if args.Source != "window.stub = 1" || args.RunImmediately {
			t.Fatalf("add init script args = %+v", args)
		}
	}

	// A tab opened later replays the room list at document start.
	if _, err := app.NewTab(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatal(err)
	}
	var stubAdds int
	for _, c := range nb.callsOf("AddInitScript") {
		if c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		}).Source == "window.stub = 1" {
			stubAdds++
		}
	}
	if stubAdds != 3 {
		t.Fatalf("room-list replay installs = %d, want 3 (two tabs + new tab)", stubAdds)
	}
	// The new tab holds the console tap, the login tap, and the replayed script.
	tabs := nb.tabs["c1"]
	if len(tabs) != 3 {
		t.Fatalf("tabs = %d", len(tabs))
	}
	if held := len(nb.initHeld["c1/"+tabs[2].ID]); held != 3 {
		t.Fatalf("new tab held identifiers = %d, want console + login taps + script", held)
	}

	// Remove sweeps the identifier on every tab that held it.
	res, err = app.RemoveInitScript(ctx, "c1", "stub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, `"removed": true`) || !strings.Contains(res.Text, `"scripts": 0`) {
		t.Fatalf("remove init script text = %q", res.Text)
	}
	rems := nb.callsOf("RemoveInitScript")
	if len(rems) != 3 {
		t.Fatalf("remove init script bridge calls = %d, want one per tab", len(rems))
	}
	before := nb.count("RemoveInitScript")
	res, err = app.RemoveInitScript(ctx, "c1", "stub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, `"removed": false`) {
		t.Fatalf("second remove text = %q", res.Text)
	}
	if nb.count("RemoveInitScript") != before {
		t.Fatal("unknown id removal touched the bridge")
	}

	// A same-id add replaces in place: the old identifier leaves every
	// tab before the new source installs. runImmediately evaluates only
	// in the room's current tab — the chromedp session's single-eval
	// rule — so exactly one of the three installs carries the flag.
	if _, err := app.AddInitScript(ctx, "c1", "window.s2 = 1", "s2", false); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	if _, err := app.AddInitScript(ctx, "c1", "window.s2 = 2", "s2", true); err != nil {
		t.Fatal(err)
	}
	rems = nb.callsOf("RemoveInitScript")
	if len(rems) != 3 {
		t.Fatalf("replace removals = %d, want one per tab", len(rems))
	}
	adds = nb.callsOf("AddInitScript")
	if len(adds) != 3 {
		t.Fatalf("replace installs = %d, want one per tab", len(adds))
	}
	var immediate string
	for _, c := range adds {
		args := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if args.Source != "window.s2 = 2" {
			t.Fatalf("replace args = %+v", args)
		}
		if args.RunImmediately {
			immediate = args.TabID
		}
	}
	if immediate != tabs[2].ID {
		t.Fatalf("runImmediately install on tab %q, want current tab %q", immediate, tabs[2].ID)
	}

	// The chromedp session's validation bounds apply on native too.
	for _, tc := range []struct {
		source, id string
		want       int
	}{
		{"", "x", http.StatusBadRequest},
		{"x", "bad id!", http.StatusBadRequest},
		{strings.Repeat("x", nativeInitScriptCap+1), "big", http.StatusBadRequest},
	} {
		if _, err := app.AddInitScript(ctx, "c1", tc.source, tc.id, false); appErr(t, err).StatusCode() != tc.want {
			t.Fatalf("add %q/%q = %v", tc.source[:min(8, len(tc.source))], tc.id, err)
		}
	}
	// "s2" already holds one slot; fill to the cap, then one more fails.
	for i := 0; i < nativeInitScriptCountCap-1; i++ {
		if _, err := app.AddInitScript(ctx, "c1", fmt.Sprintf("window.f%d=1", i), fmt.Sprintf("f%d", i), false); err != nil {
			t.Fatalf("fill script %d: %v", i, err)
		}
	}
	if _, err := app.AddInitScript(ctx, "c1", "window.over=1", "over", false); appErr(t, err).StatusCode() != http.StatusBadRequest {
		t.Fatalf("count cap = %v", err)
	}
	cf.assertQuiet(t)
}

// TestNativeNetLogMapping pins the drained-event → log-entry mapping
// against the chromedp watchNetLog transitions (session.go): a request
// parks a pending entry, a response or non-canceled failure publishes
// it, a canceled failure and a finished event publish nothing, and an
// outcome with no pending request still publishes a fresh entry.
func TestNativeNetLogMapping(t *testing.T) {
	cases := []struct {
		name   string
		events []dservice.NativeNetEvent
		want   []dservice.BrowserNetEntry
	}{
		{
			name: "request then response",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/1", Method: "GET", ResourceType: "Document", Time: 1000},
				{Seq: 2, Kind: "response", RequestID: "r1", URL: "https://a/1", ResourceType: "Document", Status: 200, Time: 1100},
			},
			want: []dservice.BrowserNetEntry{
				{Seq: 1, TS: 1000, Method: "GET", URL: "https://a/1", Status: 200, Type: "Document"},
			},
		},
		{
			name: "request then failed",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/2", Method: "POST", ResourceType: "XHR", Time: 2000},
				{Seq: 2, Kind: "failed", RequestID: "r1", ErrorText: "net::ERR_FAILED", Time: 2100},
			},
			want: []dservice.BrowserNetEntry{
				{Seq: 1, TS: 2000, Method: "POST", URL: "https://a/2", Type: "XHR", Error: "net::ERR_FAILED"},
			},
		},
		{
			name: "canceled failure publishes nothing",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/3", Method: "GET", Time: 3000},
				{Seq: 2, Kind: "failed", RequestID: "r1", Canceled: true, Time: 3100},
			},
			want: nil,
		},
		{
			name: "finished publishes nothing",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/4", Method: "GET", Time: 4000},
				{Seq: 2, Kind: "finished", RequestID: "r1", Time: 4100},
				{Seq: 3, Kind: "response", RequestID: "r1", URL: "https://a/4", Status: 304, Time: 4150},
			},
			want: []dservice.BrowserNetEntry{
				{Seq: 1, TS: 4000, Method: "GET", URL: "https://a/4", Status: 304},
			},
		},
		{
			name: "outcome without request still publishes",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "response", RequestID: "r9", URL: "https://a/9", Status: 404, ResourceType: "Image", Time: 5000},
			},
			want: []dservice.BrowserNetEntry{
				{Seq: 1, TS: 5000, URL: "https://a/9", Status: 404, Type: "Image"},
			},
		},
		{
			name: "interleaved requests pair by id",
			events: []dservice.NativeNetEvent{
				{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/x", Method: "GET", Time: 6000},
				{Seq: 2, Kind: "request", RequestID: "r2", URL: "https://a/y", Method: "GET", Time: 6010},
				{Seq: 3, Kind: "response", RequestID: "r2", URL: "https://a/y", Status: 200, Time: 6020},
				{Seq: 4, Kind: "response", RequestID: "r1", URL: "https://a/x", Status: 500, Time: 6030},
			},
			want: []dservice.BrowserNetEntry{
				{Seq: 1, TS: 6010, Method: "GET", URL: "https://a/y", Status: 200},
				{Seq: 2, TS: 6000, Method: "GET", URL: "https://a/x", Status: 500},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &nativeRoom{}
			for _, ev := range tc.events {
				nativeFoldNet(r, ev)
			}
			if len(r.netLog) != len(tc.want) {
				t.Fatalf("entries = %+v, want %+v", r.netLog, tc.want)
			}
			for i := range tc.want {
				if r.netLog[i] != tc.want[i] {
					t.Fatalf("entry %d = %+v, want %+v", i, r.netLog[i], tc.want[i])
				}
			}
		})
	}
}

// TestNativeNetworkLog drains the bridge ring lazily and answers with
// the same {entries, next} shape the chromedp session's log does.
func TestNativeNetworkLog(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a/"); err != nil {
		t.Fatal(err)
	}
	_, cur, err := app.nativeTabs(ctx, "c1", nb)
	if err != nil {
		t.Fatal(err)
	}
	curID := cur.ID
	nb.netEvents = map[string][]dservice.NativeNetEvent{
		curID: {
			{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/api", Method: "GET", ResourceType: "Fetch", Time: 100},
			{Seq: 2, Kind: "response", RequestID: "r1", URL: "https://a/api", Status: 200, ResourceType: "Fetch", Time: 200},
			{Seq: 3, Kind: "request", RequestID: "r2", URL: "https://a/img.png", Method: "GET", ResourceType: "Image", Time: 300},
			{Seq: 4, Kind: "response", RequestID: "r2", URL: "https://a/img.png", Status: 404, ResourceType: "Image", Time: 400},
		},
	}

	res, err := app.NetworkLog(ctx, "c1", NetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Entries []dservice.BrowserNetEntry `json:"entries"`
		Next    int64                      `json:"next"`
	}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != 2 || out.Entries[0].URL != "https://a/api" || out.Entries[1].Status != 404 {
		t.Fatalf("entries = %+v", out.Entries)
	}
	if out.Next != 2 {
		t.Fatalf("next = %d, want 2", out.Next)
	}
	// The cursor advances: a second read drains nothing new.
	res, err = app.NetworkLog(ctx, "c1", NetFilter{After: out.Next})
	if err != nil {
		t.Fatal(err)
	}
	out = struct {
		Entries []dservice.BrowserNetEntry `json:"entries"`
		Next    int64                      `json:"next"`
	}{}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != 0 || out.Next != 2 {
		t.Fatalf("second read = %+v", out)
	}
	// The shared NetFilter applies: errors-only picks the 404.
	res, err = app.NetworkLog(ctx, "c1", NetFilter{After: 0, Errors: true})
	if err != nil {
		t.Fatal(err)
	}
	out = struct {
		Entries []dservice.BrowserNetEntry `json:"entries"`
		Next    int64                      `json:"next"`
	}{}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != 1 || out.Entries[0].URL != "https://a/img.png" {
		t.Fatalf("errors filter = %+v", out.Entries)
	}
}

// TestNativeWaitForResponse polls the lazy drain and answers the newest
// match, or the same 408 the chromedp wait reports.
func TestNativeWaitForResponse(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a/"); err != nil {
		t.Fatal(err)
	}
	_, cur, err := app.nativeTabs(ctx, "c1", nb)
	if err != nil {
		t.Fatal(err)
	}
	nb.netEvents = map[string][]dservice.NativeNetEvent{
		cur.ID: {
			{Seq: 1, Kind: "request", RequestID: "r1", URL: "https://a/one", Method: "GET", Time: 100},
			{Seq: 2, Kind: "response", RequestID: "r1", URL: "https://a/one", Status: 200, Time: 200},
			{Seq: 3, Kind: "request", RequestID: "r2", URL: "https://a/two", Method: "GET", Time: 300},
			{Seq: 4, Kind: "response", RequestID: "r2", URL: "https://a/two", Status: 200, Time: 400},
		},
	}
	res, err := app.WaitForResponse(ctx, "c1", NetFilter{Pattern: "**/two"})
	if err != nil {
		t.Fatal(err)
	}
	var entry dservice.BrowserNetEntry
	if err := json.Unmarshal([]byte(res.Text), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.URL != "https://a/two" || entry.Status != 200 {
		t.Fatalf("wait entry = %+v", entry)
	}
	// A pattern nothing matches times out with the chromedp 408 text.
	_, err = app.WaitForResponse(ctx, "c1", NetFilter{Pattern: "**/none", Timeout: 0.05})
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusRequestTimeout ||
		!strings.Contains(ae.Error(), "no response matched") ||
		!strings.Contains(ae.Error(), "2 responses seen") {
		t.Fatalf("timeout = %v", ae)
	}
}

// TestNativeWSRoutes adds the shim as a document-start init script on
// every live tab, retargets one rule per pattern, reloads when asked,
// and clears back to no shim.
func TestNativeWSRoutes(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a/"); err != nil {
		t.Fatal(err)
	}
	reload := true
	res, err := app.RouteWS(ctx, "c1", dservice.BrowserWSRouteRule{
		Pattern: "wss://api.example.com/**", Target: "wss://echo.example.com/ws",
	}, &reload)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Route struct {
			ID      string `json:"id"`
			Pattern string `json:"pattern"`
			Target  string `json:"target"`
		} `json:"route"`
		Reload         bool                           `json:"reload"`
		WebSocketRules []dservice.BrowserWSRouteState `json:"webSocketRules"`
	}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.Route.ID, "ws_") || out.Route.Pattern != "wss://api.example.com/**" ||
		out.Route.Target != "wss://echo.example.com/ws" || !out.Reload || len(out.WebSocketRules) != 1 {
		t.Fatalf("route result = %+v", out)
	}
	// One tab: one shim install at document start, then the reload.
	shimCalls := 0
	for _, c := range nb.callsOf("AddInitScript") {
		args := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if strings.Contains(args.Source, "__nusaRouteWS") {
			shimCalls++
			if args.RunImmediately {
				t.Fatalf("ws shim installed runImmediately: %+v", args)
			}
			if !strings.Contains(args.Source, "wss://echo.example.com/ws") {
				t.Fatalf("shim missing target: %s", args.Source[:120])
			}
		}
	}
	if shimCalls != 1 {
		t.Fatalf("shim installs = %d", shimCalls)
	}
	if nb.count("Reload") != 1 {
		t.Fatalf("reloads = %d", nb.count("Reload"))
	}
	// A second tab opened now gets the shim at arm time.
	nb.reset()
	if _, err := app.NewTab(ctx, "c1", "https://b/"); err != nil {
		t.Fatal(err)
	}
	shimOnNew := 0
	for _, c := range nb.callsOf("AddInitScript") {
		args := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if strings.Contains(args.Source, "__nusaRouteWS") {
			shimOnNew++
		}
	}
	if shimOnNew != 1 {
		t.Fatalf("shim installs on new tab = %d", shimOnNew)
	}
	// Re-adding the same pattern retargets: one rule, new shim source,
	// old shim identifier removed per tab.
	nb.reset()
	res, err = app.RouteWS(ctx, "c1", dservice.BrowserWSRouteRule{
		Pattern: "wss://api.example.com/**", Target: "wss://other.example.com/ws",
	}, &reload)
	if err != nil {
		t.Fatal(err)
	}
	out = struct {
		Route struct {
			ID      string `json:"id"`
			Pattern string `json:"pattern"`
			Target  string `json:"target"`
		} `json:"route"`
		Reload         bool                           `json:"reload"`
		WebSocketRules []dservice.BrowserWSRouteState `json:"webSocketRules"`
	}{}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.WebSocketRules) != 1 || out.Route.Target != "wss://other.example.com/ws" {
		t.Fatalf("retarget = %+v", out.WebSocketRules)
	}
	if nb.count("RemoveInitScript") != 2 { // one stale shim per live tab
		t.Fatalf("stale shim removals = %d", nb.count("RemoveInitScript"))
	}
	// Clear removes the shim from every tab and reloads once per tab.
	nb.reset()
	res, err = app.ClearWSRoutes(ctx, "c1", &reload)
	if err != nil {
		t.Fatal(err)
	}
	var cleared struct {
		Cleared int  `json:"cleared"`
		Reload  bool `json:"reload"`
	}
	if err := json.Unmarshal([]byte(res.Text), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Cleared != 1 || !cleared.Reload {
		t.Fatalf("clear = %+v", cleared)
	}
	if nb.count("RemoveInitScript") != 2 || nb.count("Reload") != 2 {
		t.Fatalf("clear calls: removes=%d reloads=%d", nb.count("RemoveInitScript"), nb.count("Reload"))
	}
	// Validation mirrors the chromedp route rules.
	for _, tc := range []struct {
		rule dservice.BrowserWSRouteRule
		want string
	}{
		{dservice.BrowserWSRouteRule{Pattern: "", Target: "wss://x/"}, "pattern is required"},
		{dservice.BrowserWSRouteRule{Pattern: "wss://a/**", Target: "https://x/"}, "target scheme must be ws or wss"},
		{dservice.BrowserWSRouteRule{Pattern: "wss://a/**", Target: "not a url"}, "absolute ws:// or wss://"},
	} {
		if _, err := app.RouteWS(ctx, "c1", tc.rule, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("route %q = %v, want %q", tc.rule.Target, err, tc.want)
		}
	}
	cf.assertQuiet(t)
}

func TestNotifyDesktop(t *testing.T) {
	ctx := context.Background()
	n := dservice.Notification{Title: "T", Body: "B", Category: "reply-ready", Key: "k"}

	// No lease → (false, nil), connection never called.
	app := New(&chromedpFake{}, nil, nil, nil)
	shown, err := app.NotifyDesktop(ctx, n)
	if shown || err != nil {
		t.Fatalf("no lease = %v, %v", shown, err)
	}

	// Live lease → (true, nil), fake conn got title and body.
	app, conn, _, _ := nativeFixture(t)
	shown, err = app.NotifyDesktop(ctx, n)
	if !shown || err != nil {
		t.Fatalf("live lease = %v, %v", shown, err)
	}
	live := conn.live(t)
	live.mu.Lock()
	calls := append([][2]string(nil), live.notifyCalls...)
	live.mu.Unlock()
	if len(calls) != 1 || calls[0] != [2]string{"T", "B"} {
		t.Fatalf("notifyCalls = %v", calls)
	}

	// Connection error → (false, err).
	live.mu.Lock()
	live.errs["Notify"] = errors.New("boom")
	live.mu.Unlock()
	shown, err = app.NotifyDesktop(ctx, n)
	if shown || err == nil {
		t.Fatalf("conn error = %v, %v", shown, err)
	}
}

func TestNativeRaceLateListCannotRestoreOldCurrent(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://old.test/"); err != nil {
		t.Fatal(err)
	}
	old := nb.lastTabID("c1")
	oldTab := dservice.NativeBrowserTab{ID: old, Page: dservice.BrowserPage{URL: "https://old.test/"}}
	started, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	nb.listFunc = func(_ context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
		blocked := false
		first.Do(func() { blocked = true; close(started) })
		if blocked {
			<-release
			return []dservice.NativeBrowserTab{oldTab}, nil
		}
		nb.mu.Lock()
		defer nb.mu.Unlock()
		return append([]dservice.NativeBrowserTab(nil), nb.tabs[roomID]...), nil
	}
	result := make(chan error, 1)
	go func() { _, err := app.Tabs(ctx, "c1"); result <- err }()
	waitNativeSignal(t, started, "the stale List to start")
	if _, err := app.NewTab(ctx, "c1", "https://new.test/"); err != nil {
		t.Fatal(err)
	}
	newID := nb.lastTabID("c1")
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got := nativeCurrentID(app, "c1"); got != newID {
		t.Fatalf("late List restored current tab %q; want new tab %q", got, newID)
	}
	if got := nb.count("List"); got != 2 {
		t.Fatalf("List called %d times, want stale answer plus retry", got)
	}
	cf.assertQuiet(t)
}

func TestNativeRaceSlowNavigateCannotReplaceOwnerSelection(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	a := nb.lastTabID("c1")
	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	b := nb.lastTabID("c1")
	if _, err := app.SelectTab(ctx, "c1", a); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	nb.navigateFunc = func(_ context.Context, roomID, tabID string, load dservice.BrowserLoad) (dservice.BrowserPage, error) {
		blocked := false
		first.Do(func() { blocked = true; close(started) })
		if blocked {
			<-release
		}
		nb.mu.Lock()
		defer nb.mu.Unlock()
		i, ok := nb.find(roomID, tabID)
		if !ok {
			return dservice.BrowserPage{}, dservice.ErrTabNotFound
		}
		nb.tabs[roomID][i].Page.URL = load.URL
		nb.tabs[roomID][i].Page.Title = "Native " + load.URL
		return nb.tabs[roomID][i].Page, nil
	}
	result := make(chan error, 1)
	go func() { _, err := app.Navigate(ctx, "c1", "https://slow.test/"); result <- err }()
	waitNativeSignal(t, started, "Navigate to park on tab A")
	if _, err := app.SelectTab(ctx, "c1", b); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got := nativeCurrentID(app, "c1"); got != b {
		t.Fatalf("slow Navigate changed current to %q; owner selected %q", got, b)
	}
	cf.assertQuiet(t)
}

func TestNativeRacePopupAdoptionSurvivesSlowOpenerAnswer(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://opener.test/"); err != nil {
		t.Fatal(err)
	}
	opener := nb.lastTabID("c1")
	started, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	nb.navigateFunc = func(_ context.Context, roomID, tabID string, load dservice.BrowserLoad) (dservice.BrowserPage, error) {
		blocked := false
		first.Do(func() { blocked = true; close(started) })
		if blocked {
			<-release
		}
		nb.mu.Lock()
		defer nb.mu.Unlock()
		i, ok := nb.find(roomID, tabID)
		if !ok {
			return dservice.BrowserPage{}, dservice.ErrTabNotFound
		}
		nb.tabs[roomID][i].Page.URL = load.URL
		return nb.tabs[roomID][i].Page, nil
	}
	result := make(chan error, 1)
	go func() { _, err := app.Navigate(ctx, "c1", "https://slow.test/"); result <- err }()
	waitNativeSignal(t, started, "Navigate on opener A")
	popup := dservice.NativeBrowserTab{ID: "popup-race", OpenerID: opener, Page: dservice.BrowserPage{URL: "https://popup.test/"}}
	nb.mu.Lock()
	nb.tabs["c1"] = append(nb.tabs["c1"], popup)
	nb.mu.Unlock()
	if _, err := app.Tabs(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := nativeCurrentID(app, "c1"); got != popup.ID {
		t.Fatalf("popup adoption current = %q, want %q", got, popup.ID)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got := nativeCurrentID(app, "c1"); got != popup.ID {
		t.Fatalf("slow opener answer replaced popup current with %q", got)
	}
	cf.assertQuiet(t)
}

func TestNativeRaceStaleListAfterPopupAdoptionRetries(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.NewTab(ctx, "c1", "https://opener.test/"); err != nil {
		t.Fatal(err)
	}
	opener := nb.lastTabID("c1")
	old := dservice.NativeBrowserTab{ID: opener, Page: dservice.BrowserPage{URL: "https://opener.test/"}}
	started, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	nb.listFunc = func(_ context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
		blocked := false
		first.Do(func() { blocked = true; close(started) })
		if blocked {
			<-release
			return []dservice.NativeBrowserTab{old}, nil
		}
		nb.mu.Lock()
		defer nb.mu.Unlock()
		return append([]dservice.NativeBrowserTab(nil), nb.tabs[roomID]...), nil
	}
	result := make(chan error, 1)
	go func() { _, err := app.Tabs(ctx, "c1"); result <- err }()
	waitNativeSignal(t, started, "stale opener-only List")
	popup := dservice.NativeBrowserTab{ID: "popup-stale", OpenerID: opener, Page: dservice.BrowserPage{URL: "https://popup.test/"}}
	nb.mu.Lock()
	nb.tabs["c1"] = append(nb.tabs["c1"], popup)
	nb.mu.Unlock()
	if _, err := app.Tabs(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got := nativeCurrentID(app, "c1"); got != popup.ID {
		t.Fatalf("stale opener-only List restored %q, want popup %q", got, popup.ID)
	}
	if got := nb.count("List"); got != 3 {
		t.Fatalf("List called %d times, want initial stale, adoption, and retry", got)
	}
	cf.assertQuiet(t)
}

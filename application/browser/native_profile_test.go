package appbrowser

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// profilesFake is the drepo.BrowserProfiles double: settings by name,
// everything else a no-op.
type profilesFake struct {
	mu       sync.Mutex
	settings map[string]valueobject.BrowserProfileSettings
}

func newProfilesFake() *profilesFake {
	return &profilesFake{settings: map[string]valueobject.BrowserProfileSettings{}}
}

func (f *profilesFake) Get(name string) (valueobject.BrowserProfileSettings, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.settings[name]
	return s, ok, nil
}

func (f *profilesFake) Put(name string, s valueobject.BrowserProfileSettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings[name] = s
	return nil
}

func (f *profilesFake) Names() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.settings))
	for name := range f.settings {
		out = append(out, name)
	}
	return out, nil
}

func (f *profilesFake) Exists(name string) (bool, error) {
	_, ok, err := f.Get(name)
	return ok, err
}

func (f *profilesFake) Clear(string) error  { return nil }
func (f *profilesFake) Delete(string) error { return nil }
func (f *profilesFake) Sources() []valueobject.BrowserImportSource {
	return nil
}
func (f *profilesFake) CheckSource(string, string, string) error { return nil }
func (f *profilesFake) SourceRunning(string, string) bool        { return false }
func (f *profilesFake) CloneChromium(context.Context, string, string, string) (int64, error) {
	return 0, nil
}
func (f *profilesFake) FirefoxCookies(context.Context, string) ([]valueobject.BrowserCookie, error) {
	return nil, nil
}

// nativeProfileFixture wires an App with the lease live, a profiles
// store, the login vault, and history — the nav and login drain loops
// stay parked so tests drive sweeps by hand.
func nativeProfileFixture(t *testing.T) (*App, *connectorFake, *chromedpFake, *nativeFake, *loginRepoFake, *memHistory, *profilesFake) {
	t.Helper()
	conn, cf := &connectorFake{}, &chromedpFake{}
	logins, hist, profs := newLoginRepoFake(), &memHistory{}, newProfilesFake()
	app := New(cf, nil, logins, profs)
	app.now = newTestClock().Now
	app.UseNativeConnector(conn.connect)
	app.UseKeyEvents(testKeyEvents)
	app.UsePageScripts(testPageScripts())
	app.loginTick = time.Hour
	app.navTick = time.Hour
	app.UseHistory(hist)
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, conn, cf, conn.live(t), logins, hist, profs
}

func callIndex(nb *nativeFake, name string, from int) int {
	for i := from; i < len(nb.calls); i++ {
		if nb.calls[i].name == name {
			return i
		}
	}
	return -1
}

// A native open carries the room's profile — "default" until a switch —
// and the profile's settings land as ProfileApply then Identity before
// the tab arms.
func TestNativeProfileOpenAppliesSettings(t *testing.T) {
	app, _, _, nb, _, _, profs := nativeProfileFixture(t)
	ctx := context.Background()
	profs.settings["work"] = valueobject.BrowserProfileSettings{
		Proxy:      "http://proxy:8080",
		UserAgent:  "WorkBot/1.0",
		Locale:     "id-ID",
		Timezone:   "Asia/Jakarta",
		Extensions: []string{"/ext/a", "/ext/b"},
	}

	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatalf("switch to work: %v", err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if len(nb.openProfiles) != 1 || nb.openProfiles[0] != "work" {
		t.Fatalf("open profiles = %v", nb.openProfiles)
	}
	open := callIndex(nb, "Open", 0)
	apply := callIndex(nb, "ProfileApply", open+1)
	identity := callIndex(nb, "Identity", apply+1)
	if open < 0 || apply < 0 || identity < 0 || !(open < apply && apply < identity) {
		t.Fatalf("call order open=%d apply=%d identity=%d in %v", open, apply, identity, nb.calls)
	}
	if len(nb.applyCalls) != 1 || nb.applyCalls[0].proxy != "http://proxy:8080" ||
		len(nb.applyCalls[0].extensions) != 2 {
		t.Fatalf("apply calls = %+v", nb.applyCalls)
	}
	if len(nb.identityCalls) != 1 || nb.identityCalls[0] != (dservice.NativeIdentity{
		UserAgent: "WorkBot/1.0", Locale: "id-ID", Timezone: "Asia/Jakarta",
	}) {
		t.Fatalf("identity calls = %+v", nb.identityCalls)
	}
}

// The device's user agent beats the profile's — the chromedp
// attach-then-patch order: a room whose device carries a UA opens its
// next tab with that UA even when the profile names another.
func TestNativeProfileDeviceUAWins(t *testing.T) {
	app, _, _, nb, _, _, profs := nativeProfileFixture(t)
	ctx := context.Background()
	profs.settings["work"] = valueobject.BrowserProfileSettings{UserAgent: "ProfileBot/1.0"}

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if _, err := app.Emulate(ctx, "c1", DevicePatch{UserAgent: strptr("DeviceBot/2.0")}); err != nil {
		t.Fatalf("emulate: %v", err)
	}
	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatalf("navigate after switch: %v", err)
	}
	last := nb.identityCalls[len(nb.identityCalls)-1]
	if last.UserAgent != "DeviceBot/2.0" {
		t.Fatalf("identity UA = %q, want the device's", last.UserAgent)
	}
	// A room without a device UA gets the profile's.
	if _, err := app.Profile(ctx, "c2", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c2", "https://c.test/"); err != nil {
		t.Fatal(err)
	}
	last = nb.identityCalls[len(nb.identityCalls)-1]
	if last.UserAgent != "ProfileBot/1.0" {
		t.Fatalf("c2 identity UA = %q, want the profile's", last.UserAgent)
	}
}

func strptr(s string) *string { return &s }

// Profile header rules arm Fetch on the tab and reach DecideRoute: a
// paused request continues with the rule's header applied.
// A room with a non-default device passes it to every fresh native tab
// — chromedp's new tabs inherit the session's device. The default
// device sends nothing: open already gives the tab responsive.
func TestNativeProfileDeviceOnOpen(t *testing.T) {
	app, _, _, nb, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if nb.count("Device") != 0 {
		t.Fatal("open without a device sent a Device call")
	}
	if _, err := app.Emulate(ctx, "c1", DevicePatch{Preset: "mobile"}); err != nil {
		t.Fatalf("emulate: %v", err)
	}
	if nb.count("Device") != 1 {
		t.Fatalf("emulate Device calls = %d", nb.count("Device"))
	}
	// A fresh open — the switch reopens the tab — inherits the device.
	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	devices := nb.callsOf("Device")
	if len(devices) != 2 {
		t.Fatalf("Device calls = %d, want emulate+open", len(devices))
	}
	if !reflect.DeepEqual(devices[0].args, devices[1].args) {
		t.Fatalf("open device = %v, want the room's %v", devices[1].args, devices[0].args)
	}
	// A room that never set a device still sends nothing.
	if _, err := app.Navigate(ctx, "c2", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if nb.count("Device") != 2 {
		t.Fatal("device-less room open sent a Device call")
	}
}

func TestNativeProfileHeaderRulesFeedFetch(t *testing.T) {
	app, _, _, nb, _, _, profs := nativeProfileFixture(t)
	ctx := context.Background()
	profs.settings["work"] = valueobject.BrowserProfileSettings{
		Headers: []valueobject.BrowserHeaderRule{{
			BrowserHeaderOp: valueobject.BrowserHeaderOp{Op: "set", Name: "X-Profile", Value: "work"},
			Pattern:         "https://a.test/*",
		}},
	}

	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if !nb.called("FetchEnable") {
		t.Fatal("profile header rules did not arm Fetch")
	}
	// The room's only tab is the fake's first.
	nb.pushFetch("tab-1", nativeRoutePause("hp-1", "https://a.test/data"))
	waitNative(t, "the profile header answer", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	got := nb.fetchAnswerLog()[0]
	if got.answer.Headers["X-Profile"] != "work" {
		t.Fatalf("answer headers = %v, want X-Profile=work", got.answer.Headers)
	}
	// A non-matching URL still continues — with no profile header.
	nb.pushFetch("tab-1", nativeRoutePause("hp-2", "https://b.test/data"))
	waitNative(t, "the plain continue", func() bool {
		return len(nb.fetchAnswerLog()) == 2
	})
	if v := nb.fetchAnswerLog()[1].answer.Headers["X-Profile"]; v != "" {
		t.Fatalf("non-matching URL got profile header %q", v)
	}
	// A long Cookie rides the answer whole — a cut one breaks sign-in.
	bigCookie := strings.Repeat("c", 5000)
	bigPause := nativeRoutePause("hp-3", "https://a.test/data")
	bigPause.Headers = map[string]string{"Cookie": bigCookie}
	nb.pushFetch("tab-1", bigPause)
	waitNative(t, "the big-cookie answer", func() bool {
		return len(nb.fetchAnswerLog()) == 3
	})
	got = nb.fetchAnswerLog()[2]
	if got.answer.Headers["Cookie"] != bigCookie {
		t.Fatalf("Cookie length = %d, want %d whole", len(got.answer.Headers["Cookie"]), len(bigCookie))
	}
	if got.answer.Headers["X-Profile"] != "work" {
		t.Fatalf("big-cookie answer headers = %v", got.answer.Headers)
	}
}

// notApplied: chromedp profiles report an empty list; under a lease the
// static process-level fields plus the extension paths the last
// profile_apply refused.
func TestNativeProfileNotApplied(t *testing.T) {
	// Chromedp side: no lease, the manager's list passes through empty.
	cf := &chromedpFake{profiles: []dservice.BrowserProfile{{Name: "default"}, {Name: "work"}}}
	app := New(cf, nil, nil, newProfilesFake())
	for _, p := range app.Profiles() {
		if p.NotApplied == nil || len(p.NotApplied) != 0 {
			t.Fatalf("chromedp profile %s notApplied = %v", p.Name, p.NotApplied)
		}
	}

	// Native side: lease live, one refused extension recorded.
	app2, _, cf2, nb, _, _, _ := nativeProfileFixture(t)
	cf2.profiles = []dservice.BrowserProfile{{Name: "default"}, {Name: "work"}}
	nb.profileApplyResult = dservice.NativeProfileApply{
		Applied:    []string{"proxy"},
		NotApplied: []string{"/ext/missing"},
	}
	if _, err := app2.Profile(context.Background(), "c1", "work"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if _, err := app2.Navigate(context.Background(), "c1", "https://a.test/"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	list := app2.Profiles()
	var work *dservice.BrowserProfile
	for i := range list {
		if list[i].Name == "work" {
			work = &list[i]
		}
	}
	if work == nil {
		t.Fatal("work profile not listed")
	}
	want := []string{"exec", "window", "args", "/ext/missing"}
	if len(work.NotApplied) != len(want) {
		t.Fatalf("work notApplied = %v", work.NotApplied)
	}
	for i := range want {
		if work.NotApplied[i] != want[i] {
			t.Fatalf("work notApplied = %v, want %v", work.NotApplied, want)
		}
	}
	// default never opened: static list only.
	for _, p := range list {
		if p.Name == "default" && len(p.NotApplied) != 3 {
			t.Fatalf("default notApplied = %v", p.NotApplied)
		}
	}
}

// Under a lease the list counts native tabs: running when a profile has
// an open tab, tabs the distinct rooms holding one.
func TestNativeProfileListRunningTabs(t *testing.T) {
	app, _, cf, _, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()
	cf.profiles = []dservice.BrowserProfile{{Name: "default"}, {Name: "work"}, {Name: "other"}}

	// c1 and c2 in work, c3 in other.
	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Profile(ctx, "c2", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c2", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Profile(ctx, "c3", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c3", "https://c.test/"); err != nil {
		t.Fatal(err)
	}

	got := map[string]dservice.BrowserProfile{}
	for _, p := range app.Profiles() {
		got[p.Name] = p
	}
	if !got["work"].Running || got["work"].Tabs != 2 {
		t.Fatalf("work = running %v tabs %d", got["work"].Running, got["work"].Tabs)
	}
	if !got["other"].Running || got["other"].Tabs != 1 {
		t.Fatalf("other = running %v tabs %d", got["other"].Running, got["other"].Tabs)
	}
	if got["default"].Running || got["default"].Tabs != 0 {
		t.Fatalf("default = running %v tabs %d", got["default"].Running, got["default"].Tabs)
	}
}

// Switch closes the room's tabs and reopens one at the carried URL in
// the target profile — chromedp's publishReplace.
func TestNativeProfileSwitch(t *testing.T) {
	app, _, _, nb, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()

	if _, err := app.Navigate(ctx, "c1", "https://a.test/page"); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	first := nb.openProfiles[0]
	if first != "default" {
		t.Fatalf("first open profile = %q", first)
	}
	res, err := app.Profile(ctx, "c1", "work")
	if err != nil {
		t.Fatalf("switch: %v", err)
	}
	if res.Text != "profile: work" {
		t.Fatalf("switch text = %q", res.Text)
	}
	// The old tab closed; a new one opened in work at the same URL.
	if !nb.called("Close") {
		t.Fatal("switch did not close the old tab")
	}
	if len(nb.openProfiles) != 2 || nb.openProfiles[1] != "work" {
		t.Fatalf("open profiles = %v", nb.openProfiles)
	}
	// The new tab's page reports the carried URL.
	if res.Page.URL != "https://a.test/page" {
		t.Fatalf("switched page URL = %q", res.Page.URL)
	}
	// Same-profile switch is a no-op: no second open.
	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatalf("same-profile switch: %v", err)
	}
	if len(nb.openProfiles) != 2 {
		t.Fatalf("same-profile switch opened again: %v", nb.openProfiles)
	}
	// A name outside the stored-profile rule is the invalid-profile
	// problem — the bridge's wider rule does not widen Core's.
	err = func() error { _, err := app.Profile(ctx, "c1", "a/b"); return err }()
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest {
		t.Fatalf("bad profile status = %d", ae.StatusCode())
	}
	err = func() error { _, err := app.Profile(ctx, "c1", "Work_1"); return err }()
	ae = appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest || ae.Error() != "a profile name is 1-32 lowercase letters, digits, - or _" {
		t.Fatalf("Work_1 switch = %v", err)
	}
}

// The status read reports the current tab's profile under a lease —
// the same name the switch set and the list counts.
func TestNativeProfileStatusReportsTabProfile(t *testing.T) {
	app, _, _, _, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()

	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok {
		t.Fatalf("status = %v %v", ok, err)
	}
	if st.Profile != "default" {
		t.Fatalf("default status profile = %q", st.Profile)
	}
	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatal(err)
	}
	st, ok, err = app.Status(ctx, "c1")
	if err != nil || !ok {
		t.Fatalf("status after switch = %v %v", ok, err)
	}
	if st.Profile != "work" {
		t.Fatalf("work status profile = %q", st.Profile)
	}
	// A room with no tab reports closed — there is no profile to name.
	if _, ok, err := app.Status(ctx, "c9"); err != nil || ok {
		t.Fatalf("empty room status = %v %v", ok, err)
	}
}

// Restart closes only the profile's tabs across rooms.
func TestNativeProfileRestart(t *testing.T) {
	app, _, _, nb, _, _, _ := nativeProfileFixture(t)
	ctx := context.Background()

	for _, convID := range []string{"c1", "c2"} {
		if _, err := app.Profile(ctx, convID, "work"); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Navigate(ctx, convID, "https://"+convID+".test/"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Profile(ctx, "c3", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c3", "https://c3.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()

	if err := app.RestartProfile("work"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	for _, convID := range []string{"c1", "c2"} {
		tabs, err := nb.List(ctx, convID)
		if err != nil {
			t.Fatal(err)
		}
		if len(tabs) != 0 {
			t.Fatalf("%s still has %d tabs after restart", convID, len(tabs))
		}
	}
	tabs, err := nb.List(ctx, "c3")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 1 {
		t.Fatalf("other profile lost its tab: %d", len(tabs))
	}
}

// Delete is profile-scoped: it closes the profile's tabs, clears the
// partition once by name — no tab needed — and still forgets logins,
// history, and the stored folder.
func TestNativeProfileDelete(t *testing.T) {
	app, _, cf, nb, logins, hist, profs := nativeProfileFixture(t)
	ctx := context.Background()
	profs.settings["work"] = valueobject.BrowserProfileSettings{}

	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	loginID := logins.add(t, "work", "https://a.test", "user", "pw")

	if err := app.DeleteProfile(ctx, "work"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if nb.clears != 1 {
		t.Fatalf("ProfileClear calls = %d, want 1", nb.clears)
	}
	if clears := nb.callsOf("ProfileClear"); len(clears) != 1 || clears[0].args != "work" {
		t.Fatalf("ProfileClear args = %v", clears)
	}
	if !nb.called("Close") {
		t.Fatal("delete did not close the profile's tab")
	}
	if !cf.called("DeleteProfile") {
		t.Fatal("chromedp folder removal did not run")
	}
	if _, err := logins.Get(ctx, loginID); err == nil {
		t.Fatal("login survived profile delete")
	}
	found := false
	for _, d := range hist.deleted {
		if d == "work" {
			found = true
		}
	}
	if !found {
		t.Fatalf("history delete = %v", hist.deleted)
	}
	// The default profile is refused before any native work.
	before := nb.clears
	nb.reset()
	err := app.DeleteProfile(ctx, "default")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest {
		t.Fatalf("default delete status = %d", ae.StatusCode())
	}
	if nb.clears != before || nb.called("ProfileClear") {
		t.Fatal("default delete touched the bridge")
	}
}

// With no live tab of the profile, delete still clears the partition —
// the clear is profile-scoped, so no throwaway tab opens.
func TestNativeProfileDeleteWithoutTabs(t *testing.T) {
	app, _, _, nb, _, _, profs := nativeProfileFixture(t)
	ctx := context.Background()
	profs.settings["work"] = valueobject.BrowserProfileSettings{}

	if err := app.DeleteProfile(ctx, "work"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if nb.clears != 1 {
		t.Fatalf("ProfileClear calls = %d, want 1", nb.clears)
	}
	if clears := nb.callsOf("ProfileClear"); len(clears) != 1 || clears[0].args != "work" {
		t.Fatalf("ProfileClear args = %v", clears)
	}
	if nb.called("Open") || len(nb.openProfiles) != 0 {
		t.Fatal("delete opened a tab it did not need")
	}
}

// A name that was never stored is not a profile: the store's 404
// answers before the native sweep, so no partition clears and no tab
// closes — the same text chromedp's Settings.Delete produces.
func TestNativeProfileDeleteUnstored(t *testing.T) {
	app, _, cf, nb, logins, hist, _ := nativeProfileFixture(t)
	ctx := context.Background()
	loginID := logins.add(t, "ghost", "https://a.test", "user", "pw")

	err := app.DeleteProfile(ctx, "ghost")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound || ae.Error() != "browser profile ghost not found" {
		t.Fatalf("unstored delete = %d %q", ae.StatusCode(), ae.Error())
	}
	if nb.clears != 0 || nb.called("ProfileClear") || nb.called("Close") {
		t.Fatal("unstored delete touched the bridge")
	}
	if cf.called("DeleteProfile") {
		t.Fatal("unstored delete removed a chromedp folder")
	}
	if _, err := logins.Get(ctx, loginID); err != nil {
		t.Fatal("unstored delete forgot logins")
	}
	for _, d := range hist.deleted {
		if d == "ghost" {
			t.Fatal("unstored delete forgot history")
		}
	}
}

// Import is not implemented while the desktop browser is attached.
func TestNativeProfileImportRefused(t *testing.T) {
	app, _, cf, _, _, _, _ := nativeProfileFixture(t)

	if _, err := app.ImportSources(); err == nil {
		t.Fatal("ImportSources under lease: no error")
	} else {
		ae := appErr(t, err)
		if ae.StatusCode() != http.StatusNotImplemented || ae.Code() != "not_implemented" ||
			ae.Error() != "importing a browser profile is not available while the desktop browser is attached" {
			t.Fatalf("ImportSources = %d %q %q", ae.StatusCode(), ae.Code(), ae.Error())
		}
	}
	_, err := app.Import(context.Background(), dservice.BrowserImportRequest{Name: "x", Kind: "chromium"})
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotImplemented {
		t.Fatalf("Import status = %d", ae.StatusCode())
	}
	// Lease released: the chromedp path serves again.
	app.ReleaseNative(nativeTestToken)
	if _, err := app.ImportSources(); err != nil {
		t.Fatalf("ImportSources after release: %v", err)
	}
	if !cf.called("ImportSources") {
		t.Fatal("chromedp ImportSources not reached after release")
	}
}

// A loaded nav event records the page into the tab's profile history —
// the chromedp OnLoad rule: http and https only.
func TestNativeProfileHistoryFromLoaded(t *testing.T) {
	app, _, _, nb, _, hist, _ := nativeProfileFixture(t)
	ctx := context.Background()

	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	tabID := "tab-1"
	if nb.navEvents == nil {
		nb.navEvents = map[string][]dservice.NativeNavEvent{}
	}
	nb.navEvents[tabID] = []dservice.NativeNavEvent{
		{Seq: 1, Kind: "navigate", URL: "https://a.test/", Time: 1},
		{Seq: 2, Kind: "loaded", URL: "https://a.test/", Title: "A Page", Time: 2},
		{Seq: 3, Kind: "loaded", URL: "data:text/html,x", Time: 3},
		{Seq: 4, Kind: "loaded", URL: "http://b.test/", Title: "B", Time: 4},
	}
	app.nativeNavSweep(ctx, "c1", nb)

	want := []string{"work https://a.test/ A Page", "work http://b.test/ B"}
	if len(hist.recorded) != len(want) {
		t.Fatalf("recorded = %q", hist.recorded)
	}
	for i := range want {
		if hist.recorded[i] != want[i] {
			t.Fatalf("recorded = %q, want %q", hist.recorded, want)
		}
	}
	// The cursor moved: a second sweep records nothing new.
	app.nativeNavSweep(ctx, "c1", nb)
	if len(hist.recorded) != len(want) {
		t.Fatalf("second sweep recorded = %q", hist.recorded)
	}
}

// Compile-time check: the fixture's repos satisfy the ports.
var (
	_ drepo.BrowserProfiles = (*profilesFake)(nil)
	_ drepo.BrowserLogin    = (*loginRepoFake)(nil)
)

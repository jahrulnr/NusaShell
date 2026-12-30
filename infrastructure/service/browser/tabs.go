package browser

// A thread's browser holds several tabs in its profile, and one of them is
// active. The browser tools and the live view act on the active tab. Tabs are
// opened by the owner or the agent (NewTab), and by the page itself: a popup
// (window.open, a target=_blank link) becomes a tab of the thread that opened
// it, and becomes active.
//
// Lock discipline: m.mu guards the tab sets; a Session's mu guards its own
// fields. Never take m.mu while holding a Session's mu, nor the reverse. The
// readers copy what they need under m.mu, release it, and only then read the
// sessions.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/chromedp/cdproto/target"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// maxTabsPerThread bounds the tabs a thread holds; a popup past it is closed.
const maxTabsPerThread = 10

// tabIdentity is what a tab presents: the profile's header rules, user agent,
// language, and time zone. A tab opened from another inherits its opener's.
type tabIdentity struct {
	headers  []dservice.RouteHeaderRule
	baseUA   string
	locale   string
	timezone string
}

// tabSet is one thread's tabs, all in one profile. Tab numbers come
// from the manager's tabSeq so they are never reused within a process.
type tabSet struct {
	tabs   []*Session // open order
	recent []*Session // activation order; the last live one is active
}

// publishMode says how a tab joins its thread.
type publishMode int

const (
	// publishOpen is the thread's first tab. A concurrent open that won is
	// kept, and the new tab is closed.
	publishOpen publishMode = iota
	// publishAdd is a tab added to a running thread (NewTab, a popup).
	publishAdd
	// publishReplace is a profile switch: the thread's tabs close, and the
	// tab ids keep counting.
	publishReplace
)

// defaultDevice is the device a new tab starts with.
func defaultDevice() dservice.BrowserDevice {
	return dservice.BrowserDevice{Preset: "responsive", Width: defaultWidth, Height: defaultHeight, DPR: 1}
}

// activeLocked is the set's active tab: the most recently activated live
// one, else the newest live tab in open order — a tab added without
// activation never enters recent, and a lone tab is still the active one.
// The caller holds m.mu.
func activeLocked(set *tabSet) *Session {
	if set == nil {
		return nil
	}
	for _, v := range slices.Backward(set.recent) {
		if !v.ended() {
			return v
		}
	}
	for i := len(set.tabs) - 1; i >= 0; i-- {
		if !set.tabs[i].ended() {
			return set.tabs[i]
		}
	}
	return nil
}

// liveLocked is the set's tabs still running, in open order. The caller holds m.mu.
func liveLocked(set *tabSet) []*Session {
	if set == nil {
		return nil
	}
	var out []*Session
	for _, s := range set.tabs {
		if !s.ended() {
			out = append(out, s)
		}
	}
	return out
}

// tabsOf copies a thread's live tabs and its active one. The caller holds m.mu.
func (m *Manager) tabsOf(conversationID string) ([]*Session, *Session) {
	set := m.sessions[conversationID]
	return liveLocked(set), activeLocked(set)
}

// tabList lists tabs for the viewers and the tools. It reads each tab's page,
// so the caller holds no lock.
func tabList(tabs []*Session, active *Session) []dservice.BrowserTab {
	if active == nil {
		return nil
	}
	out := make([]dservice.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		p := t.Page()
		icon, _ := t.Icon()
		out = append(out, dservice.BrowserTab{ID: t.tabID, URL: p.Address(), Title: p.Title, Active: t == active, Loading: p.Loading, Icon: icon.ID})
	}
	return out
}

// Session returns the thread's active tab.
func (m *Manager) Session(conversationID string) (dservice.BrowserSession, bool) {
	m.mu.Lock()
	s := activeLocked(m.sessions[conversationID])
	m.mu.Unlock()
	if s == nil {
		return nil, false
	}
	return s, true
}

// Tabs lists the thread's tabs in open order; nil when none runs.
func (m *Manager) Tabs(conversationID string) []dservice.BrowserTab {
	m.mu.Lock()
	tabs, active := m.tabsOf(conversationID)
	m.mu.Unlock()
	return tabList(tabs, active)
}

// Open returns the thread's active tab, opening the first one when none runs.
// A warm browser never touches the launch lock.
func (m *Manager) Open(ctx context.Context, conversationID string) (dservice.BrowserSession, error) {
	if s, ok := m.Session(conversationID); ok {
		return s, nil
	}
	profile, err := m.homeProfile(conversationID)
	if err != nil {
		return nil, err
	}
	s, err := m.startTab(ctx, conversationID, profile, nil, defaultDevice())
	if err != nil {
		return nil, err
	}
	active, err := m.publishTab(conversationID, s, publishOpen, true)
	if err != nil {
		return nil, err
	}
	return active, nil
}

// TabIcon returns the icon of the site a tab shows.
func (m *Manager) TabIcon(conversationID, id string) (dservice.BrowserIcon, bool) {
	m.mu.Lock()
	tabs, _ := m.tabsOf(conversationID)
	m.mu.Unlock()
	for _, t := range tabs {
		if t.tabID == id {
			return t.Icon()
		}
	}
	return dservice.BrowserIcon{}, false
}

// NewTab opens a tab in the active tab's profile, carrying its device, routes,
// init scripts and WebSocket routes, or in the default profile when no tab
// runs. It becomes active and loads load's address when set.
func (m *Manager) NewTab(ctx context.Context, conversationID string, load dservice.BrowserLoad) (dservice.BrowserSession, error) {
	return m.addTab(ctx, conversationID, load, true)
}

// AddTab opens a tab like NewTab; activate false leaves the thread's active
// tab alone — the new tab joins the strip and loads its address in the
// background.
func (m *Manager) AddTab(ctx context.Context, conversationID string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	return m.addTab(ctx, conversationID, load, activate)
}

// NavigateTab loads load's address in the named tab without changing which
// tab is active.
func (m *Manager) NavigateTab(ctx context.Context, conversationID, tabID string, load dservice.BrowserLoad) error {
	m.mu.Lock()
	tabs, _ := m.tabsOf(conversationID)
	var s *Session
	for _, t := range tabs {
		if t.tabID == tabID {
			s = t
		}
	}
	m.mu.Unlock()
	if s == nil {
		return apperror.NewNotFoundError("browser tab "+tabID, nil)
	}
	return s.Navigate(ctx, load)
}

// addTab is NewTab's body; activate decides whether the new tab enters the
// thread's activation order.
func (m *Manager) addTab(ctx context.Context, conversationID string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	m.mu.Lock()
	live, active := m.tabsOf(conversationID)
	m.mu.Unlock()
	if len(live) >= maxTabsPerThread {
		return nil, apperror.New(409, fmt.Sprintf("a thread can hold at most %d tabs", maxTabsPerThread), nil)
	}
	opener, device := (*Session)(nil), defaultDevice()
	var profile string
	mode := publishOpen
	if active != nil {
		profile, opener, device = active.Profile(), active, active.Device()
		mode = publishAdd
	} else {
		var err error
		if profile, err = m.homeProfile(conversationID); err != nil {
			return nil, err
		}
	}
	s, err := m.startTab(ctx, conversationID, profile, opener, device)
	if err != nil {
		return nil, err
	}
	tab, err := m.publishTab(conversationID, s, mode, activate)
	if err != nil {
		return nil, err
	}
	if load.URL != "" && tab == s {
		if err := s.Navigate(ctx, load); err != nil {
			return nil, err
		}
	}
	return tab, nil
}

// TabHolding returns the id of the thread's tab on address: the page is there,
// failed there, is loading it, or was redirected from it. The active tab
// wins; otherwise the last one in tab order. False when none holds it.
func (m *Manager) TabHolding(conversationID, address string) (string, bool) {
	m.mu.Lock()
	tabs, active := m.tabsOf(conversationID)
	m.mu.Unlock()
	held := ""
	for _, t := range tabs {
		if !t.Page().Holds(address) {
			continue
		}
		if t == active {
			return t.tabID, true
		}
		held = t.tabID
	}
	return held, held != ""
}

// SelectTab makes a tab of the thread active. Viewers of the previous tab are
// detached, and their watch streams follow the new one.
func (m *Manager) SelectTab(conversationID, id string) (dservice.BrowserSession, error) {
	m.mu.Lock()
	tabs, prev := m.tabsOf(conversationID)
	var s *Session
	for _, t := range tabs {
		if t.tabID == id {
			s = t
		}
	}
	if s == nil {
		m.mu.Unlock()
		return nil, apperror.NewNotFoundError("browser tab "+id, nil)
	}
	if s == prev {
		m.mu.Unlock()
		return s, nil
	}
	m.activateLocked(conversationID, s)
	m.mu.Unlock()
	if prev != nil {
		prev.detachViewers()
	}
	m.refreshTabs(conversationID)
	return s, nil
}

// activateLocked moves s to the end of the thread's activation order. The
// caller holds m.mu.
func (m *Manager) activateLocked(conversationID string, s *Session) {
	set := m.sessions[conversationID]
	set.recent = append(removeTab(set.recent, s), s)
}

// CloseTab closes one tab. The most recently active remaining tab becomes
// active; closing the last tab ends the thread's browser.
func (m *Manager) CloseTab(conversationID, id string) error {
	m.mu.Lock()
	tabs, _ := m.tabsOf(conversationID)
	var s *Session
	for _, t := range tabs {
		if t.tabID == id {
			s = t
		}
	}
	m.mu.Unlock()
	if s == nil {
		return apperror.NewNotFoundError("browser tab "+id, nil)
	}
	m.dropTab(conversationID, s)
	s.close()
	return nil
}

// publishTab adds s to the thread as its newest tab; activate puts it in
// the thread's activation order and makes it the active one. It owns s: on
// failure s is closed. publishOpen keeps a tab a concurrent open won, and
// returns that one instead.
func (m *Manager) publishTab(conversationID string, s *Session, mode publishMode, activate bool) (*Session, error) {
	m.mu.Lock()
	set := m.sessions[conversationID]
	live := liveLocked(set)
	switch {
	case mode == publishAdd && set == nil:
		m.mu.Unlock()
		s.close()
		return nil, apperror.New(410, "the browser session ended", nil)
	case mode == publishOpen && len(live) > 0:
		active := activeLocked(set)
		m.mu.Unlock()
		s.close()
		return active, nil
	case mode == publishAdd && len(live) >= maxTabsPerThread:
		m.mu.Unlock()
		s.close()
		return nil, apperror.New(409, fmt.Sprintf("a thread can hold at most %d tabs", maxTabsPerThread), nil)
	}
	if set == nil {
		set = &tabSet{}
		m.sessions[conversationID] = set
	}
	prev := activeLocked(set)
	var replaced []*Session
	if mode == publishReplace {
		replaced, set.tabs, set.recent = set.tabs, nil, nil
	}
	m.tabSeq[conversationID]++
	s.tabID = "t" + strconv.Itoa(m.tabSeq[conversationID])
	set.tabs = append(set.tabs, s)
	if activate {
		set.recent = append(set.recent, s)
	}
	m.mu.Unlock()

	for _, t := range replaced {
		t.close()
	}
	if activate && prev != nil && prev != s {
		prev.detachViewers()
	}
	go func() {
		<-s.Done()
		m.dropTab(conversationID, s)
	}()
	m.refreshTabs(conversationID)
	return s, nil
}

// dropTab removes an ended or closed tab from its thread. Removing the active
// one makes the most recently active remaining tab active; the last tab
// removed ends the thread's browser. A tab not in the thread is ignored.
func (m *Manager) dropTab(conversationID string, s *Session) {
	m.mu.Lock()
	set := m.sessions[conversationID]
	if set == nil {
		m.mu.Unlock()
		return
	}
	idx := -1
	for i, t := range set.tabs {
		if t == s {
			idx = i
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return
	}
	set.tabs = slices.Delete(set.tabs, idx, idx+1)
	set.recent = removeTab(set.recent, s)
	if len(set.tabs) == 0 {
		delete(m.sessions, conversationID)
	}
	m.mu.Unlock()
	m.refreshTabs(conversationID)
}

// removeTab returns list without s, in order.
func removeTab(list []*Session, s *Session) []*Session {
	out := list[:0:0]
	for _, t := range list {
		if t != s {
			out = append(out, t)
		}
	}
	return out
}

// refreshTabs gives the active tab the thread's tab list, and clears it on the
// others, so a viewer's state names the tabs only on the tab it watches.
func (m *Manager) refreshTabs(conversationID string) {
	m.mu.Lock()
	tabs, active := m.tabsOf(conversationID)
	m.mu.Unlock()
	if active == nil {
		return
	}
	list := tabList(tabs, active)
	for _, t := range tabs {
		if t == active {
			t.setTabs(list)
		} else {
			t.setTabs(nil)
		}
	}
}

// adoptPopup makes a page opened by one of the thread's tabs a tab of that
// thread. It runs on its own goroutine, off chromedp's event loop. A page
// whose opener is not one of ours is not adopted.
//
// Known limit: the popup is attached after the browser created it, so its
// first request may have gone out before the opener's header rules, routes,
// and init scripts reached it. Navigations from there on carry them.
func (m *Manager) adoptPopup(profile string, targetID, openerID target.ID) {
	m.mu.Lock()
	var opener *Session
	var conversationID string
	for conv, set := range m.sessions {
		for _, t := range set.tabs {
			if t.targetID == openerID && t.profile == profile && !t.ended() {
				opener, conversationID = t, conv
			}
		}
	}
	p := m.browsers[profile]
	m.mu.Unlock()
	if opener == nil || p == nil || p.ctx.Err() != nil {
		return
	}
	s, err := m.attachTab(context.Background(), p.ctx, targetID, conversationID, profile, opener.identity, opener.Device())
	if err != nil {
		m.log.Warn("a popup could not be adopted", "conversation", conversationID, "err", err)
		return
	}
	s.inherit(opener)
	if _, err := m.publishTab(conversationID, s, publishAdd, true); err != nil {
		m.log.Warn("a popup was closed", "conversation", conversationID, "err", err)
		return
	}
	m.log.Info("a popup became a tab", "conversation", conversationID, "tab", s.tabID)
}

// tabWatch names a live tab for the idle reaper, which checks it off the lock.
type tabWatch struct {
	conversationID string
	s              *Session
}

// reapIdle closes the tabs idle past d and nobody watches.
func (m *Manager) reapIdle(d time.Duration) {
	m.mu.Lock()
	var all []tabWatch
	for conv, set := range m.sessions {
		for _, t := range liveLocked(set) {
			all = append(all, tabWatch{conv, t})
		}
	}
	m.mu.Unlock()
	for _, w := range all {
		if w.s.idleFor(d) {
			m.log.Info("closing an idle browser tab", "conversation", w.conversationID, "tab", w.s.tabID)
			m.dropTab(w.conversationID, w.s)
			w.s.close()
		}
	}
}

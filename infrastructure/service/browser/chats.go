package browser

import (
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// tablessGrace is how long a chat browser with no tab stays up, so one
// that is just opening its first tab is not stopped.
const tablessGrace = time.Minute

// homeProfile is the profile a session opens in. The owner's browser has
// one — default. A chats browser's profile is the conversation id itself,
// the chat's profile name, and anything else is refused: a chat never
// opens the owner's profile.
func (m *Manager) homeProfile(conversationID string) (string, error) {
	if m.opts.Chats == nil {
		return DefaultProfile, nil
	}
	if conversationID == DefaultProfile || !valueobject.ValidBrowserProfileName(conversationID) {
		return "", apperror.New(400, "a chat browser needs a chat profile name", nil)
	}
	return conversationID, nil
}

// makeRoom makes process room for one more chat browser; the caller holds
// launchMu. Under MaxBrowsers it does nothing. At the bound it stops the
// longest-idle process that has no live tab and was last used more than
// tablessGrace ago — a just-closed chat's browser is the first to go — and
// refuses when every process holds a tab. A process whose context has
// ended does not count.
func (m *Manager) makeRoom() error {
	m.mu.Lock()
	running := 0
	for _, p := range m.browsers {
		if p.ctx.Err() == nil {
			running++
		}
	}
	if running < m.opts.Chats.MaxBrowsers {
		m.mu.Unlock()
		return nil
	}
	var victim *proc
	var victimProfile string
	for profile, p := range m.browsers {
		if p.ctx.Err() != nil || p.used.Add(tablessGrace).After(time.Now()) || m.profileBusyLocked(profile) {
			continue
		}
		if victim == nil || p.used.Before(victim.used) {
			victim, victimProfile = p, profile
		}
	}
	if victim == nil {
		m.mu.Unlock()
		return apperror.New(503, "every chat browser is in use; try again in a few minutes", nil)
	}
	delete(m.browsers, victimProfile)
	m.mu.Unlock()
	victim.stop()
	return nil
}

// stopTabless stops every chat browser that has had no live tab for longer
// than tablessGrace. A stopped process leaves m.browsers before its stop
// runs, and launchMu is held until every stop returns, so a relaunch
// cannot meet the old process's profile lock.
func (m *Manager) stopTabless() {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	m.mu.Lock()
	var victims []*proc
	for profile, p := range m.browsers {
		if p.ctx.Err() != nil || p.used.Add(tablessGrace).After(time.Now()) || m.profileBusyLocked(profile) {
			continue
		}
		delete(m.browsers, profile)
		victims = append(victims, p)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range victims {
		wg.Add(1)
		go func(p *proc) {
			defer wg.Done()
			p.stop()
		}(p)
	}
	wg.Wait()
}

// profileBusyLocked reports whether any live tab runs in profile. The
// caller holds m.mu.
func (m *Manager) profileBusyLocked(profile string) bool {
	for _, set := range m.sessions {
		for _, t := range liveLocked(set) {
			if t.profile == profile {
				return true
			}
		}
	}
	return false
}

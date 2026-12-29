package job

import "sync"

// HookRooms is what the hooks of agent rooms need beyond one call: the live
// turn's snapshot, for calls that reach NusaShell outside the turn's goroutine,
// and the context hooks added that still waits for the room's next prompt
// (ADR-0023 §8). It lives in memory only.
//
// Every method works on a nil receiver: a composition without a registry runs
// the hooks of agent turns without the calls that need it, and holds nothing.
type HookRooms struct {
	mu sync.Mutex
	// live is each room's running agent turn, by conversation id.
	live map[string]*hookTurn
	// held is what a turn did not get to send, waiting for the room's next
	// prompt.
	held map[string][]heldHookReminder
	// relays is the NusaShell-relayed MCP server names of the room's last
	// prompt: a request for one of their tools is judged by the relay, not at
	// the permission request.
	relays map[string][]string
}

// NewHookRooms returns an empty registry.
func NewHookRooms() *HookRooms {
	return &HookRooms{live: map[string]*hookTurn{}, held: map[string][]heldHookReminder{}, relays: map[string][]string{}}
}

// Forget drops everything a deleted room holds.
func (r *HookRooms) Forget(convID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.live, convID)
	delete(r.held, convID)
	delete(r.relays, convID)
	r.mu.Unlock()
}

// setLive registers a room's running agent turn.
func (r *HookRooms) setLive(convID string, ht *hookTurn) {
	if r == nil || ht == nil {
		return
	}
	r.mu.Lock()
	if r.live == nil {
		r.live = map[string]*hookTurn{}
	}
	r.live[convID] = ht
	r.mu.Unlock()
}

// clearLive unregisters the room's live turn, only while it is still the one
// that asked: a later turn that already registered its own keeps it.
func (r *HookRooms) clearLive(convID string, ht *hookTurn) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.live[convID] == ht {
		delete(r.live, convID)
	}
	r.mu.Unlock()
}

// liveTurn answers the snapshot of the room's running agent turn, nil when
// none runs.
func (r *HookRooms) liveTurn(convID string) *hookTurn {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[convID]
}

// hold keeps reminders for the room's next prompt, after anything already
// waiting.
func (r *HookRooms) hold(convID string, items []heldHookReminder) {
	if r == nil || len(items) == 0 {
		return
	}
	r.mu.Lock()
	if r.held == nil {
		r.held = map[string][]heldHookReminder{}
	}
	r.held[convID] = append(r.held[convID], items...)
	r.mu.Unlock()
}

// takeHeld answers what waited for the room's next prompt and clears it, so
// the context is sent once.
func (r *HookRooms) takeHeld(convID string) []heldHookReminder {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	out := r.held[convID]
	delete(r.held, convID)
	r.mu.Unlock()
	return out
}

// setRelays records the relayed MCP server names the room's prompt handed the
// agent, so a follow run knows which requests the relay judges itself.
func (r *HookRooms) setRelays(convID string, names []string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.relays == nil {
		r.relays = map[string][]string{}
	}
	if len(names) == 0 {
		delete(r.relays, convID)
	} else {
		r.relays[convID] = append([]string(nil), names...)
	}
	r.mu.Unlock()
}

// relayNames answers the relayed MCP server names of the room's last prompt.
func (r *HookRooms) relayNames(convID string) []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.relays[convID]...)
}

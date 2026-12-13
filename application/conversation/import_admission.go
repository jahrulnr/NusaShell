package appconversation

import (
	"sync"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// importBusy is the coded refusal every import-admission disagreement
// shares: the room is spoken for — reserved, or already doing work an
// import must not overlap. The caller retries from a fresh state.
func importBusy(id string) error {
	return apperror.NewCoded(409, "conversation_import_busy",
		"conversation "+id+" is reserved for an import or still busy", nil)
}

// reserveImportRooms marks each id as reserved for an import publication,
// atomically: either every distinct id is free and all are marked, or none
// are. A room is free only when nothing is in flight for it — no live
// turn, queued wake, drain, or continuation claim, no ordinary admission
// permit, no reservation already held, and no live worker with work. The
// check never interrupts, spawns, or waits: it reads state under app.mu
// and answers.
//
// The returned release is single-use: it unmarks exactly the ids this
// call marked and balances the worker waitgroup Shutdown counts, so a
// reservation survives shutdown accounting until it is let go.
func (app *ConversationApp) reserveImportRooms(ids ...string) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.shuttingDown {
		return nil, apperror.New(503, "conversation application is shutting down", nil)
	}
	if app.importing == nil {
		app.importing = map[string]bool{}
	}
	distinct := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			distinct = append(distinct, id)
		}
	}
	for _, id := range distinct {
		if app.importRoomBusyLocked(id) {
			return nil, importBusy(id)
		}
	}
	for _, id := range distinct {
		app.importing[id] = true
	}
	app.workerWG.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			app.mu.Lock()
			for _, id := range distinct {
				delete(app.importing, id)
			}
			app.mu.Unlock()
			app.workerWG.Done()
		})
	}, nil
}

// importAdmissionBusy is the read-only twin of the reservation check: it
// reports whether any id looks in-flight without marking anything. The
// preview's advisory Busy flag reads it; the reservation stays the
// authority.
func (app *ConversationApp) importAdmissionBusy(ids ...string) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, id := range ids {
		if app.importRoomBusyLocked(id) {
			return true
		}
	}
	return false
}

// importRoomBusyLocked is the per-room half of both the reservation
// check and the advisory read. Callers hold app.mu.
func (app *ConversationApp) importRoomBusyLocked(id string) bool {
	if app.importing[id] || app.roomAdmissions[id] > 0 || app.turning[id] > 0 ||
		app.drainActive[id] || app.continueActive[id] || app.wakeQueued[id] {
		return true
	}
	if w := app.workers[id]; w != nil && !w.Dead() && !w.Idle() {
		return true
	}
	return false
}

// beginRoomAdmission records that an ordinary pre-submit path — an
// owner-input acceptance, a report delete — is inside the room. It is
// nonexclusive amongst itself and refuses with the coded busy error while
// an import holds the room, without mutating anything. The returned
// release is single-use.
func (app *ConversationApp) beginRoomAdmission(id string) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.importing[id] {
		return nil, importBusy(id)
	}
	if app.roomAdmissions == nil {
		app.roomAdmissions = map[string]int{}
	}
	app.roomAdmissions[id]++
	var once sync.Once
	return func() {
		once.Do(func() {
			app.mu.Lock()
			if n := app.roomAdmissions[id] - 1; n > 0 {
				app.roomAdmissions[id] = n
			} else {
				delete(app.roomAdmissions, id)
			}
			app.mu.Unlock()
		})
	}, nil
}

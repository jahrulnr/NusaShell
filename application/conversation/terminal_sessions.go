package appconversation

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Owner terminals are detachable server-side shells: a session outlives
// the socket that opened it, keeps a bounded scrollback for reattach, and
// fans its output out to every attached viewer. The registry is
// application state — in memory only, nothing persisted.

// ErrViewerDropped marks a viewer the server detached for falling behind;
// its socket closes and a reattach replays the scrollback.
var ErrViewerDropped = errors.New("terminal viewer detached")

// TerminalInfo is one session row of the pane's tab list.
type TerminalInfo struct {
	ID      string `json:"id"`
	Cwd     string `json:"cwd"`
	State   string `json:"state"`   // "live" or "exited"
	Viewers int    `json:"viewers"` // attached viewers; 0 means none
}

// TerminalView is one socket's attachment to a session: the scrollback
// to replay first, then the live stream, with the controls the socket
// drives.
type TerminalView struct {
	ID     string
	Cwd    string
	State  string
	Replay [][]byte
	Live   <-chan []byte
	Exit   <-chan error

	reg  *ownerTermRegistry
	sess *ownerTermSession
	view *ownerTermViewer
}

// Input writes what the owner typed to the shell.
func (v *TerminalView) Input(b []byte) error {
	return v.reg.input(v.sess, b)
}

// Resize applies the viewer's size; the most recently resized viewer's
// size is the shell's.
func (v *TerminalView) Resize(cols, rows int) {
	v.reg.resize(v.sess, v.view, cols, rows)
}

// Detach releases the viewer; the session and its shell carry on.
func (v *TerminalView) Detach() {
	v.reg.detach(v.sess, v.view)
}

type ownerTermViewer struct {
	live chan []byte
	exit chan error
}

type ownerTermSession struct {
	id      string
	seq     int
	place   string
	cwd     string
	shell   dservice.Shell
	ring    *dservice.TerminalScrollback
	viewers map[*ownerTermViewer]struct{}
	focus   []*ownerTermViewer // most-recently-resized last
	done    chan struct{}      // closed when the pump finishes
	exitErr error              // the shell's Wait result; set before done closes
	writeMu sync.Mutex
}

func (s *ownerTermSession) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

type ownerTermRegistry struct {
	mu       sync.Mutex
	sessions map[string]*ownerTermSession
	byPlace  map[string]map[string]struct{}
	seq      int
}

func newOwnerTermRegistry() *ownerTermRegistry {
	return &ownerTermRegistry{
		sessions: map[string]*ownerTermSession{},
		byPlace:  map[string]map[string]struct{}{},
	}
}

// ownerTermPlaceKey scopes caps and lookup to one place: a thread, a
// draft's project, or a draft's workspace — the same precedence Roots
// resolves.
func ownerTermPlaceKey(p Place) string {
	switch {
	case p.ConversationID != "":
		return "c:" + p.ConversationID
	case p.Environment == enum.EnvironmentDocker:
		return "d:" + p.TargetID
	case p.ProjectID != "":
		return "p:" + p.ProjectID
	default:
		return "w:" + filepath.Clean(p.Workspace)
	}
}

// terms returns the app's registry, creating it on first use so apps
// built before this field existed still work.
func (app *ConversationApp) terms() *ownerTermRegistry {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.ownerTerms == nil {
		app.ownerTerms = newOwnerTermRegistry()
	}
	return app.ownerTerms
}

// open registers a new session for a shell the caller already opened,
// and starts the pump that feeds its ring and viewers. The cap check
// and the insert share one lock so concurrent opens cannot both pass.
func (r *ownerTermRegistry) open(place, cwd string, sh dservice.Shell) (*ownerTermSession, error) {
	id, err := valueobject.NewID("term", "")
	if err != nil {
		return nil, err
	}
	s := &ownerTermSession{
		id:      id.String(),
		place:   place,
		cwd:     cwd,
		shell:   sh,
		ring:    dservice.NewTerminalScrollback(),
		viewers: map[*ownerTermViewer]struct{}{},
		done:    make(chan struct{}),
	}
	r.mu.Lock()
	r.seq++
	s.seq = r.seq
	perPlace := 0
	total := len(r.sessions)
	for _, other := range r.sessions {
		if other.place == place {
			perPlace++
		}
	}
	if err := dservice.CheckOwnerTerminalCaps(perPlace, total); err != nil {
		r.mu.Unlock()
		_ = sh.Close()
		return nil, err
	}
	r.sessions[s.id] = s
	if r.byPlace[s.place] == nil {
		r.byPlace[s.place] = map[string]struct{}{}
	}
	r.byPlace[s.place][s.id] = struct{}{}
	r.mu.Unlock()
	go r.pump(s)
	return s, nil
}

// pump drains the shell into the ring and every viewer until it exits,
// then reports the wait result to current and future viewers.
func (r *ownerTermRegistry) pump(s *ownerTermSession) {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.shell.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			r.mu.Lock()
			s.ring.Write(chunk)
			for v := range s.viewers {
				select {
				case v.live <- chunk:
				default:
					r.dropViewer(s, v)
				}
			}
			r.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	werr := s.shell.Wait()
	r.mu.Lock()
	s.exitErr = werr
	close(s.done)
	for v := range s.viewers {
		v.exit <- werr
		close(v.live)
	}
	s.viewers = map[*ownerTermViewer]struct{}{}
	s.focus = nil
	r.mu.Unlock()
}

// dropViewer removes a viewer that fell behind or left; its live channel
// closes and a sentinel lands on its exit channel so the socket ends.
// Callers hold r.mu.
func (r *ownerTermRegistry) dropViewer(s *ownerTermSession, v *ownerTermViewer) {
	delete(s.viewers, v)
	for i, f := range s.focus {
		if f == v {
			s.focus = append(s.focus[:i], s.focus[i+1:]...)
			break
		}
	}
	select {
	case v.exit <- ErrViewerDropped:
	default:
	}
	close(v.live)
}

// attach adds a viewer: it gets the ring for replay, then live output.
// The viewer's size becomes the shell's — the most recently attached or
// resized viewer wins.
func (r *ownerTermRegistry) attach(s *ownerTermSession, cols, rows int) *TerminalView {
	v := &ownerTermViewer{
		live: make(chan []byte, 64),
		exit: make(chan error, 1),
	}
	r.mu.Lock()
	exited := s.exited()
	var state string
	var exitErr error
	if exited {
		state = "exited"
		exitErr = s.exitErr
		v.exit <- exitErr
		close(v.live)
	} else {
		state = "live"
		s.viewers[v] = struct{}{}
		s.focus = append(s.focus, v)
	}
	replay := s.ring.Chunks()
	r.mu.Unlock()
	if !exited {
		_ = s.shell.Resize(cols, rows)
	}
	return &TerminalView{
		ID: s.id, Cwd: s.cwd, State: state, Replay: replay,
		Live: v.live, Exit: v.exit, reg: r, sess: s, view: v,
	}
}

// find returns the session for id when it belongs to place.
func (r *ownerTermRegistry) find(place, id string) (*ownerTermSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	if !ok || s.place != place {
		return nil, apperror.New(404, "that terminal is gone", nil)
	}
	return s, nil
}

// input writes to the shell; viewers share the pty, so writes serialize.
func (r *ownerTermRegistry) input(s *ownerTermSession, b []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.shell.Write(b)
	return err
}

// resize marks the viewer most-recent and gives the shell its size.
func (r *ownerTermRegistry) resize(s *ownerTermSession, v *ownerTermViewer, cols, rows int) {
	r.mu.Lock()
	if s.exited() {
		r.mu.Unlock()
		return
	}
	if _, ok := s.viewers[v]; ok {
		for i, f := range s.focus {
			if f == v {
				s.focus = append(s.focus[:i], s.focus[i+1:]...)
				break
			}
		}
		s.focus = append(s.focus, v)
	}
	r.mu.Unlock()
	_ = s.shell.Resize(cols, rows)
}

func (r *ownerTermRegistry) detach(s *ownerTermSession, v *ownerTermViewer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := s.viewers[v]; !ok {
		return
	}
	r.dropViewer(s, v)
}

// kill ends one session: the shell closes, its viewers see the exit, and
// the entry leaves the registry.
func (r *ownerTermRegistry) kill(place, id string) error {
	r.mu.Lock()
	s, ok := r.sessions[id]
	if !ok || s.place != place {
		r.mu.Unlock()
		return apperror.New(404, "that terminal is gone", nil)
	}
	delete(r.sessions, id)
	delete(r.byPlace[s.place], id)
	r.mu.Unlock()
	_ = s.shell.Close()
	return nil
}

// killPlace ends every session of one place — a deleted thread's
// terminals do not outlive it.
func (r *ownerTermRegistry) killPlace(place string) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.byPlace[place]))
	for id := range r.byPlace[place] {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		_ = r.kill(place, id)
	}
}

// list returns the place's sessions for the tab strip, live first then
// exited, in open order.
func (r *ownerTermRegistry) list(place string) []TerminalInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]*ownerTermSession, 0, len(r.byPlace[place]))
	for id := range r.byPlace[place] {
		ids = append(ids, r.sessions[id])
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].seq < ids[j].seq })
	out := make([]TerminalInfo, 0, len(ids))
	for _, s := range ids {
		state := "live"
		if s.exited() {
			state = "exited"
		}
		out = append(out, TerminalInfo{
			ID:      s.id,
			Cwd:     s.cwd,
			State:   state,
			Viewers: len(s.viewers),
		})
	}
	return out
}

// closeAll ends every session — server shutdown. Each shell's Close
// wakes its pump, which reports the exit to attached viewers.
func (r *ownerTermRegistry) closeAll() {
	r.mu.Lock()
	sessions := make([]*ownerTermSession, 0, len(r.sessions))
	for _, s := range r.sessions {
		sessions = append(sessions, s)
	}
	r.mu.Unlock()
	for _, s := range sessions {
		_ = s.shell.Close()
	}
}

// TerminalRoster is the pane's session list plus the caps that gate the
// "+" button: the place's count against its max and the install's.
type TerminalRoster struct {
	Sessions  []TerminalInfo `json:"sessions"`
	PlaceUsed int            `json:"placeUsed"`
	PlaceMax  int            `json:"placeMax"`
	TotalUsed int            `json:"totalUsed"`
	TotalMax  int            `json:"totalMax"`
	// Blocked is the host's workload diagnosis when local commands are
	// refused — nil when they run. A browser cannot read the body of a
	// refused WebSocket, so the list carries the block for the pane's
	// setup state; reading the list asks the host again.
	Blocked *dservice.WorkloadBlock `json:"blocked,omitempty"`
}

// TerminalSessions lists the place's owner terminals and the caps for
// the pane.
func (app *ConversationApp) TerminalSessions(ctx context.Context, p Place) (*TerminalRoster, error) {
	b, err := placeBinding(ctx, app.depsSnapshot(), p)
	if err != nil {
		return nil, err
	}
	// What keeps this computer from running a shell says nothing about a
	// container.
	var blocked *dservice.WorkloadBlock
	if b.environment == enum.EnvironmentLocal {
		blocked = app.workloadBlocked()
	}
	reg := app.terms()
	place := ownerTermPlaceKey(p)
	reg.mu.Lock()
	perPlace, total := 0, len(reg.sessions)
	for _, s := range reg.sessions {
		if s.place == place {
			perPlace++
		}
	}
	reg.mu.Unlock()
	return &TerminalRoster{
		Sessions:  reg.list(place),
		PlaceUsed: perPlace,
		PlaceMax:  dservice.OwnerTerminalMaxPerPlace,
		TotalUsed: total,
		TotalMax:  dservice.OwnerTerminalMaxTotal,
		Blocked:   blocked,
	}, nil
}

// KillTerminal ends one of the place's owner terminals.
func (app *ConversationApp) KillTerminal(ctx context.Context, p Place, id string) error {
	if p.ConversationID != "" {
		if _, err := app.depsSnapshot().Convs.Load(ctx, p.ConversationID); err != nil {
			return err
		}
	}
	return app.terms().kill(ownerTermPlaceKey(p), id)
}

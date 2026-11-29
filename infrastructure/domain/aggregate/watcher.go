package aggregate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Watcher limits. A watcher is a cheap check the harness runs without a
// model; the resident assistant is woken only when its condition holds.
const (
	// MinWatchEvery bounds how often a check runs.
	MinWatchEvery = time.Minute
	// MaxWatchTarget bounds a command line or URL.
	MaxWatchTarget = 2000
	// MaxWatchNote bounds the note the assistant reads when it fires.
	MaxWatchNote = 2000
	// MaxWatchDetail bounds the output kept from the last run.
	MaxWatchDetail = 2000
)

var watchName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Watcher is one standing check: what it runs, how often, and what makes
// it fire — plus where it stood after its last run.
type Watcher struct {
	id      string
	name    string
	check   enum.WatchCheck
	target  string
	every   time.Duration
	fireOn  enum.WatchFire
	pattern string
	wake    enum.WatchWake
	note    string
	enabled bool

	status      enum.WatchStatus
	detail      string
	digest      string
	lastRunAt   time.Time
	firingSince time.Time

	createdAt time.Time
	updatedAt time.Time
}

// WatchChange is what one run changed, for the caller to report.
type WatchChange struct {
	// Fire: the condition holds on this run (every run while it holds).
	Fire bool
	// Clear: it held on the previous run and no longer does.
	Clear bool
	// Broke: the check could not run, and it could on the previous run.
	Broke bool
	// Mended: the check ran again after being broken.
	Mended bool
}

// NewWatcher builds an enabled watcher. An empty id mints one.
func NewWatcher(id, name string, check enum.WatchCheck, target string, now time.Time) (*Watcher, error) {
	vo, err := valueobject.NewID("wa", id)
	if err != nil {
		return nil, err
	}
	w := &Watcher{id: vo.String(), every: 5 * time.Minute, fireOn: enum.WatchOnFail, wake: enum.WakeAtHeartbeat,
		enabled: true, createdAt: now, updatedAt: now}
	if err := w.Rename(name); err != nil {
		return nil, err
	}
	if err := w.SetCheck(check, target); err != nil {
		return nil, err
	}
	return w, nil
}

// Rename sets the name: lowercase letters, digits and dashes, which is also
// how the owner and the assistant address it and its incident key.
func (w *Watcher) Rename(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if !watchName.MatchString(name) {
		return errors.New("a watcher name is 1-40 lowercase letters, digits or dashes, starting with a letter or digit")
	}
	w.name = name
	return nil
}

// SetCheck sets what runs. A changed check starts over: its past output says
// nothing about the new one.
func (w *Watcher) SetCheck(check enum.WatchCheck, target string) error {
	target = strings.TrimSpace(target)
	switch {
	case target == "":
		return errors.New("a watcher needs a command or a URL")
	case len(target) > MaxWatchTarget:
		return errors.New("the command or URL is too long")
	}
	switch check {
	case enum.WatchCommand:
	case enum.WatchURL:
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("a URL check needs an http or https URL")
		}
	default:
		return errors.New("a watcher checks a command or a URL")
	}
	if check != w.check || target != w.target {
		w.reset()
	}
	w.check, w.target = check, target
	return nil
}

// SetEvery sets how often the check runs.
func (w *Watcher) SetEvery(d time.Duration) error {
	if d < MinWatchEvery {
		return fmt.Errorf("a watcher runs at most every %s", MinWatchEvery)
	}
	w.every = d
	return nil
}

// SetFire sets what makes it fire. Match needs a pattern, which must
// compile; the other conditions take none. A changed condition starts over.
func (w *Watcher) SetFire(fire enum.WatchFire, pattern string) error {
	switch fire {
	case enum.WatchOnMatch:
		if pattern == "" {
			return errors.New("a match watcher needs a pattern")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("the pattern does not compile: %w", err)
		}
	case enum.WatchOnFail, enum.WatchOnChange:
		if pattern != "" {
			return errors.New("only a match watcher takes a pattern")
		}
	default:
		return errors.New("a watcher fires on fail, match or change")
	}
	if fire != w.fireOn || pattern != w.pattern {
		w.reset()
	}
	w.fireOn, w.pattern = fire, pattern
	return nil
}

// SetWake sets how soon a firing reaches the resident assistant.
func (w *Watcher) SetWake(wake enum.WatchWake) error {
	if _, ok := enum.ParseWatchWake(string(wake)); !ok {
		return errors.New("a watcher wakes NusaBoss now or at the heartbeat")
	}
	w.wake = wake
	return nil
}

// SetNote sets what the assistant reads when it fires: what the condition
// means and what it may do about it.
func (w *Watcher) SetNote(note string) error {
	note = strings.TrimSpace(note)
	if len(note) > MaxWatchNote {
		return errors.New("the note is too long")
	}
	w.note = note
	return nil
}

// SetEnabled switches it on or off. Off forgets where it stood, so turning it
// back on starts from a fresh run rather than a stale verdict.
func (w *Watcher) SetEnabled(on bool) {
	if !on {
		w.reset()
	}
	w.enabled = on
}

// Touch records an edit.
func (w *Watcher) Touch(now time.Time) { w.updatedAt = now }

func (w *Watcher) reset() {
	w.status, w.detail, w.digest = enum.WatchNew, "", ""
	w.lastRunAt, w.firingSince = time.Time{}, time.Time{}
}

// Due reports whether the check should run now: enabled, and never run or
// one interval past its last run.
func (w Watcher) Due(now time.Time) bool {
	return w.enabled && (w.lastRunAt.IsZero() || !now.Before(w.lastRunAt.Add(w.every)))
}

// NextRunAt is when it runs next; zero when it is off.
func (w Watcher) NextRunAt() time.Time {
	if !w.enabled {
		return time.Time{}
	}
	if w.lastRunAt.IsZero() {
		return w.createdAt
	}
	return w.lastRunAt.Add(w.every)
}

// Observe records one run and decides what it means. A run whose check
// could not execute is broken, never a firing: a watcher that cannot look
// has seen nothing. Fail fires while the check fails; match while the
// output matches; change when the output differs from the previous run's —
// the first run is the baseline, and the next unchanged run clears it.
func (w *Watcher) Observe(r valueobject.WatchResult, now time.Time) WatchChange {
	var c WatchChange
	prev := w.status
	w.lastRunAt = now
	if r.Err != "" {
		w.status, w.detail = enum.WatchBroken, clipDetail(r.Err)
		c.Broke = prev != enum.WatchBroken
		return c
	}
	c.Mended = prev == enum.WatchBroken
	holds := false
	switch w.fireOn {
	case enum.WatchOnFail:
		holds = !r.Passed
	case enum.WatchOnMatch:
		re, err := regexp.Compile(w.pattern)
		holds = err == nil && re.MatchString(r.Output)
	case enum.WatchOnChange:
		sum := sha256.Sum256([]byte(r.Output))
		digest := hex.EncodeToString(sum[:])
		holds = w.digest != "" && digest != w.digest
		w.digest = digest
	}
	w.detail = clipDetail(r.Output)
	if holds {
		if prev != enum.WatchFiring {
			w.firingSince = now
		}
		w.status = enum.WatchFiring
		c.Fire = true
		return c
	}
	c.Clear = prev == enum.WatchFiring
	w.status, w.firingSince = enum.WatchOK, time.Time{}
	return c
}

func clipDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= MaxWatchDetail {
		return s
	}
	cut := MaxWatchDetail
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// IncidentKey is the key its firing is reported under; BrokenKey is the one
// for a check that cannot run.
func (w Watcher) IncidentKey() string { return "watch." + w.name }
func (w Watcher) BrokenKey() string   { return "watch." + w.name + ".broken" }

func (w Watcher) ID() string               { return w.id }
func (w Watcher) Name() string             { return w.name }
func (w Watcher) Check() enum.WatchCheck   { return w.check }
func (w Watcher) Target() string           { return w.target }
func (w Watcher) Every() time.Duration     { return w.every }
func (w Watcher) FireOn() enum.WatchFire   { return w.fireOn }
func (w Watcher) Pattern() string          { return w.pattern }
func (w Watcher) Wake() enum.WatchWake     { return w.wake }
func (w Watcher) Note() string             { return w.note }
func (w Watcher) Enabled() bool            { return w.enabled }
func (w Watcher) Status() enum.WatchStatus { return w.status }
func (w Watcher) Detail() string           { return w.detail }
func (w Watcher) Digest() string           { return w.digest }
func (w Watcher) LastRunAt() time.Time     { return w.lastRunAt }
func (w Watcher) FiringSince() time.Time   { return w.firingSince }
func (w Watcher) CreatedAt() time.Time     { return w.createdAt }
func (w Watcher) UpdatedAt() time.Time     { return w.updatedAt }

// RestoreWatcherState puts back what the store kept of its last run and its
// enabled flag, after the definition was rebuilt through the setters.
func (w *Watcher) RestoreWatcherState(enabled bool, status enum.WatchStatus, detail, digest string,
	lastRunAt, firingSince, createdAt, updatedAt time.Time) {
	w.enabled, w.status, w.detail, w.digest = enabled, status, detail, digest
	w.lastRunAt, w.firingSince, w.createdAt, w.updatedAt = lastRunAt, firingSince, createdAt, updatedAt
}

package aggregate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Watcher limits. A watcher is a cheap check the harness runs without a
// model; the resident assistant is woken only when its condition holds.
const (
	// MinWatchEvery bounds how often a check runs.
	MinWatchEvery = time.Minute
	// MaxWatchTarget bounds a host:port, URL, or retained legacy target.
	MaxWatchTarget = 2000
	// MaxWatchNote bounds the note the assistant reads when it fires.
	MaxWatchNote = 2000
	// MaxWatchDetail bounds the output kept from the last run.
	MaxWatchDetail = 2000
)

var watchName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// UnsupportedWatchDetail explains why a retained command record cannot run.
const UnsupportedWatchDetail = "Command watchers are disabled. Recreate this check from the TCP or URL catalog."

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

// NewWatcher builds a watcher. An empty id mints one. A command kind is only
// a hydration path for a stored legacy record: it starts disabled and
// unsupported. Registrable callers use ParseWatchCheck before this constructor.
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
	if check == enum.WatchCommand {
		if strings.TrimSpace(target) == "" {
			return nil, errors.New("a check needs a target")
		}
		if len(target) > MaxWatchTarget {
			return nil, errors.New("the target is too long")
		}
		w.check, w.target = check, target
		w.enabled, w.status, w.detail = false, enum.WatchUnsupported, UnsupportedWatchDetail
		return w, nil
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
// nothing about the new one. Legacy command records cannot be edited into a
// registrable check; the owner deletes and recreates them.
func (w *Watcher) SetCheck(check enum.WatchCheck, target string) error {
	if w.Unsupported() {
		return errors.New("this watcher is unsupported")
	}
	target, err := watchTarget(check, target)
	if err != nil {
		return err
	}
	if check != w.check || target != w.target {
		w.reset()
	}
	w.check, w.target = check, target
	return nil
}

// watchTarget trims and validates a check's target: present, bounded, and
// shaped for its kind. Watchers and automation pre-run checks share it.
func watchTarget(check enum.WatchCheck, target string) (string, error) {
	target = strings.TrimSpace(target)
	switch {
	case target == "":
		return "", errors.New("a check needs a target")
	case len(target) > MaxWatchTarget:
		return "", errors.New("the target is too long")
	}
	switch check {
	case enum.WatchTCP:
		if !validWatchTCPTarget(target) {
			return "", errors.New("a TCP check needs host:port with a numeric port from 1 to 65535")
		}
	case enum.WatchURL:
		u, err := url.Parse(target)
		if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", errors.New("a URL check needs an http or https URL")
		}
	default:
		return "", errors.New("check is tcp or url")
	}
	return target, nil
}

func validWatchTCPTarget(target string) bool {
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || port == "" {
		return false
	}
	if strings.IndexFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.ContainsAny(host, `/\\?#@`) {
		return false
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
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
	if err := watchFireRule(fire, pattern); err != nil {
		return err
	}
	if fire != w.fireOn || pattern != w.pattern {
		w.reset()
	}
	w.fireOn, w.pattern = fire, pattern
	return nil
}

// watchFireRule validates a fire condition and its pattern: match needs a
// compiling pattern, the other conditions take none. Watchers and automation
// pre-run checks share it.
func watchFireRule(fire enum.WatchFire, pattern string) error {
	switch fire {
	case enum.WatchOnMatch:
		if pattern == "" {
			return errors.New("a match condition needs a pattern")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("the pattern does not compile: %w", err)
		}
	case enum.WatchOnFail, enum.WatchOnChange:
		if pattern != "" {
			return errors.New("only a match condition takes a pattern")
		}
	default:
		return errors.New("a check fires on fail, match or change")
	}
	return nil
}

// watchHolds reports whether one probe result meets the fire condition and,
// for change, the digest the result carries forward as the next baseline —
// empty for fail and match, which keep none. Change with an empty baseline
// does not hold: the first look only records what to compare against.
// Watchers and automation pre-run checks share it.
func watchHolds(fire enum.WatchFire, pattern string, r valueobject.WatchResult, baseline string) (holds bool, digest string) {
	switch fire {
	case enum.WatchOnFail:
		return !r.Passed, ""
	case enum.WatchOnMatch:
		re, err := regexp.Compile(pattern)
		return err == nil && re.MatchString(r.Output), ""
	case enum.WatchOnChange:
		sum := sha256.Sum256([]byte(r.Output))
		digest = hex.EncodeToString(sum[:])
		return baseline != "" && digest != baseline, digest
	}
	return false, ""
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
	if w.Unsupported() {
		w.enabled = false
		return
	}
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
	if w.check == enum.WatchCommand {
		w.enabled, w.status, w.detail = false, enum.WatchUnsupported, UnsupportedWatchDetail
	}
}

// Unsupported reports whether this is a retained record with no executable
// check. Unsupported state wins over every stored runtime field.
func (w Watcher) Unsupported() bool {
	return w.check == enum.WatchCommand || w.status == enum.WatchUnsupported
}

// Due reports whether the check should run now: enabled, supported, and never
// run or one interval past its last run.
func (w Watcher) Due(now time.Time) bool {
	return !w.Unsupported() && w.enabled && (w.lastRunAt.IsZero() || !now.Before(w.lastRunAt.Add(w.every)))
}

// NextRunAt is when it runs next; zero when it is off or unsupported.
func (w Watcher) NextRunAt() time.Time {
	if !w.enabled || w.Unsupported() {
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
	if w.Unsupported() {
		return c
	}
	prev := w.status
	w.lastRunAt = now
	if r.Err != "" {
		w.status, w.detail = enum.WatchBroken, clipDetail(r.Err)
		c.Broke = prev != enum.WatchBroken
		return c
	}
	c.Mended = prev == enum.WatchBroken
	holds, digest := watchHolds(w.fireOn, w.pattern, r, w.digest)
	w.digest = digest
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
// enabled flag, after the definition was rebuilt through the setters. A
// legacy command record always hydrates as disabled and unsupported, with no
// runtime state, regardless of what its old file says.
func (w *Watcher) RestoreWatcherState(enabled bool, status enum.WatchStatus, detail, digest string,
	lastRunAt, firingSince, createdAt, updatedAt time.Time) {
	w.enabled, w.status, w.detail, w.digest = enabled, status, detail, digest
	w.lastRunAt, w.firingSince, w.createdAt, w.updatedAt = lastRunAt, firingSince, createdAt, updatedAt
	if w.Unsupported() {
		w.enabled, w.status, w.detail, w.digest = false, enum.WatchUnsupported, UnsupportedWatchDetail, ""
		w.lastRunAt, w.firingSince = time.Time{}, time.Time{}
	}
}

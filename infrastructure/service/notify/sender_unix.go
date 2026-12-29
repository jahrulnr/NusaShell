//go:build !windows && !darwin

package notify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// unixSender delivers with notify-send when present, otherwise with gdbus
// calling org.freedesktop.Notifications.Notify directly — minimal desktops
// often ship gdbus but not libnotify.
type unixSender struct {
	bin, probe, kind, app, icon string
	// printID says the backend reports the notification ID, so a later send
	// can replace it. gdbus always does; notify-send only from libnotify 0.8,
	// which added --print-id and --replace-id together.
	printID bool
	state   *unixState
	run     commandRunner
}

type routineIdentity struct {
	id    uint32
	owner string
}

// unixState is a delivery breaker plus process-local routine identity. A
// failed send marks the backend down for a cooldown so later events do not
// keep spawning doomed processes. It heals by itself after the cooldown.
type unixState struct {
	lastFail atomic.Int64
	lastErr  atomic.Value // string

	mu       sync.Mutex
	routines map[string]routineIdentity
	locks    map[string]*sync.Mutex
}

const unixFailCooldown = 60 * time.Second

var gdbusNotifyID = regexp.MustCompile(`^\(\s*uint32\s+([0-9]+)\s*,\s*\)$`)

func newUnixSender(bin, probe, kind, app, icon string, printID bool, runner ...commandRunner) unixSender {
	s := unixSender{
		bin: bin, probe: probe, kind: kind, app: app, icon: icon, printID: printID,
		state: &unixState{routines: make(map[string]routineIdentity), locks: make(map[string]*sync.Mutex)},
		run:   runSessionCommand,
	}
	if len(runner) > 0 {
		s.run = runner[0]
	}
	return s
}

// platformSender picks the backend. notify-send is preferred when the
// installed libnotify advertises --print-id/--replace-id; an older one
// rejects those flags and would fail every send, so gdbus takes over when it
// exists, and a host with only the old binary keeps basic sends working
// without identity.
func platformSender(app, icon string) dservice.Notifier {
	notifySend, notifyErr := lookPath("notify-send")
	gdbus, gdbusErr := lookPath("gdbus")
	if notifyErr == nil && notifySendPrintsID(notifySend) {
		probe := ""
		if gdbusErr == nil {
			probe = gdbus
		}
		return newUnixSender(notifySend, probe, "notify-send", app, icon, true)
	}
	if gdbusErr == nil {
		return newUnixSender(gdbus, gdbus, "gdbus", app, icon, true)
	}
	if notifyErr == nil {
		return newUnixSender(notifySend, "", "notify-send", app, icon, false)
	}
	return none{reason: "no notifier found (install libnotify-bin or glib's gdbus)"}
}

// notifySendPrintsID reports whether the installed notify-send accepts
// --print-id and --replace-id. libnotify 0.8 added both together; 0.7.x
// (Ubuntu 22.04, Debian 12) rejects them, and passing one fails every send.
// The binary is asked rather than a version parsed, because a distribution
// may backport either. An answer that cannot be read counts as unsupported:
// the caller then prefers gdbus, or keeps basic sends working without the
// flags.
func notifySendPrintsID(bin string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, "--help").CombinedOutput()
	help := string(out)
	return strings.Contains(help, "--print-id") && strings.Contains(help, "--replace-id")
}

func (s unixSender) Name() string { return s.kind }

// Available needs a session bus — both backends talk to the notification
// daemon over it — and no tripped breaker. A headless host (server, SBC)
// may have the binaries while every call would fail.
func (s unixSender) Available() bool {
	if !sessionBusReachable() {
		return false
	}
	f := s.state.lastFail.Load()
	return f == 0 || time.Since(time.Unix(0, f)) >= unixFailCooldown
}

func (s unixSender) Reason() string {
	if !sessionBusReachable() {
		return "no desktop session on this machine"
	}
	if e, _ := s.state.lastErr.Load().(string); e != "" && !s.Available() {
		return e
	}
	return ""
}

func (s unixSender) Notify(ctx context.Context, n dservice.Notification) (dservice.NotificationReceipt, error) {
	if err := n.Validate(); err != nil {
		return dservice.NotificationReceipt{}, err
	}
	title := n.Title
	if strings.TrimSpace(title) == "" {
		title = s.app
	}
	icon := s.icon
	if n.Icon != "" {
		icon = n.Icon
	}
	if !n.Category.Replaceable() {
		id, err := s.send(ctx, n, title, icon, 0)
		if err != nil {
			return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnknown}, err
		}
		if s.printID && (s.kind == "gdbus" || s.probe != "") {
			return dservice.NotificationReceipt{OSID: id, Replacement: dservice.ReplacementFresh}, nil
		}
		return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnsupported}, nil
	}

	// Direct callers receive the same per-key serialization as application
	// callers. Different rooms and standalone categories do not share it.
	lock := s.routineLock(n.Key)
	lock.Lock()
	defer lock.Unlock()

	owner, ownerKnown := s.daemonOwner(ctx)
	cached, hadCached := s.cachedRoutine(n.Key)
	replacesID := uint32(0)
	if hadCached && ownerKnown && cached.id > 0 && cached.owner == owner {
		replacesID = cached.id
	} else if hadCached {
		s.clearRoutine(n.Key)
	}

	id, err := s.send(ctx, n, title, icon, replacesID)
	if err != nil {
		s.clearRoutine(n.Key)
		return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnknown}, err
	}
	outcome := dservice.ReplacementFresh
	if replacesID > 0 && id == replacesID {
		outcome = dservice.ReplacementReplaced
	}
	if s.kind == "notify-send" && (s.probe == "" || !ownerKnown) {
		return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnsupported}, nil
	}
	if ownerKnown {
		s.storeRoutine(n.Key, routineIdentity{id: id, owner: owner})
	}
	return dservice.NotificationReceipt{OSID: id, Replacement: outcome}, nil
}

func (s unixSender) routineLock(key string) *sync.Mutex {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	lock := s.state.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		s.state.locks[key] = lock
	}
	return lock
}

func (s unixSender) cachedRoutine(key string) (routineIdentity, bool) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	identity, ok := s.state.routines[key]
	return identity, ok
}

func (s unixSender) storeRoutine(key string, identity routineIdentity) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	s.state.routines[key] = identity
}

func (s unixSender) clearRoutine(key string) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	delete(s.state.routines, key)
}

func (s unixSender) daemonOwner(ctx context.Context) (string, bool) {
	// Without an ID there is nothing to verify, so the probe is not worth a
	// process.
	if s.probe == "" || !s.printID {
		return "", false
	}
	out, err := s.run(ctx, s.probe,
		"call", "--session",
		"--dest", "org.freedesktop.DBus",
		"--object-path", "/org/freedesktop/DBus",
		"--method", "org.freedesktop.DBus.GetNameOwner",
		"org.freedesktop.Notifications")
	if err != nil {
		return "", false
	}
	owner, err := parseDBusOwner(out)
	return owner, err == nil
}

func (s unixSender) send(ctx context.Context, n dservice.Notification, title, icon string, replacesID uint32) (uint32, error) {
	var args []string
	if s.kind == "gdbus" {
		args = s.gdbusArgs(n, title, icon, replacesID)
	} else {
		args = s.notifySendArgs(n, title, icon, replacesID)
	}
	out, err := s.run(ctx, s.bin, args...)
	if err != nil {
		return 0, s.failure(fmt.Errorf("%s: %w (%s)", s.kind, err, strings.TrimSpace(string(out))))
	}
	var id uint32
	switch {
	case s.kind == "gdbus":
		id, err = parseGdbusNotifyID(out)
	case s.printID:
		id, err = parseNotifySendID(out)
	}
	if err != nil {
		return 0, s.failure(fmt.Errorf("%s: %w (%s)", s.kind, err, strings.TrimSpace(string(out))))
	}
	s.state.lastFail.Store(0)
	return id, nil
}

func (s unixSender) failure(err error) error {
	msg := err.Error()
	if len(msg) > 160 {
		msg = msg[:160]
	}
	s.state.lastFail.Store(time.Now().UnixNano())
	s.state.lastErr.Store(msg)
	return err
}

func (s unixSender) notifySendArgs(n dservice.Notification, title, icon string, replacesID uint32) []string {
	u := string(n.Urgency)
	if u == "" {
		u = string(dservice.UrgencyNormal)
	}
	args := []string{"--app-name=" + s.app, "--urgency=" + u}
	if icon != "" {
		args = append(args, "--icon="+icon)
	}
	if s.printID {
		if replacesID > 0 {
			args = append(args, "--replace-id="+strconv.FormatUint(uint64(replacesID), 10))
		}
		args = append(args, "--print-id")
	}
	if n.Category.Protected() || n.Urgency == dservice.UrgencyCritical {
		args = append(args, "--expire-time=0") // protected items stay until dismissed
	}
	return append(args, "--", title, n.Body)
}

// gdbusArgs builds Notify(app_name, replaces_id, icon, summary, body,
// actions, hints, expire). The urgency hint is a byte: 0 low, 1 normal,
// 2 critical.
func (s unixSender) gdbusArgs(n dservice.Notification, title, icon string, replacesID uint32) []string {
	u, expire := "1", "5000"
	switch n.Urgency {
	case dservice.UrgencyLow:
		u = "0"
	case dservice.UrgencyCritical:
		u, expire = "2", "0"
	}
	if n.Category.Protected() {
		expire = "0"
	}
	return []string{
		"call", "--session",
		"--dest", "org.freedesktop.Notifications",
		"--object-path", "/org/freedesktop/Notifications",
		"--method", "org.freedesktop.Notifications.Notify",
		// A title or body starting with "-" must not be read as a flag.
		"--",
		s.app, strconv.FormatUint(uint64(replacesID), 10), icon, title, n.Body, "[]",
		"{'urgency': <byte " + u + ">}", expire,
	}
}

func parseDBusOwner(out []byte) (string, error) {
	value := strings.TrimSpace(string(out))
	if strings.HasPrefix(value, "(") && strings.HasSuffix(value, ")") {
		value = strings.TrimSpace(value[1 : len(value)-1])
		value = strings.TrimSpace(strings.TrimSuffix(value, ","))
	}
	if len(value) < 2 || value[0] != '\'' || value[len(value)-1] != '\'' {
		return "", fmt.Errorf("malformed D-Bus owner %q", value)
	}
	owner := value[1 : len(value)-1]
	if strings.TrimSpace(owner) == "" || strings.ContainsAny(owner, "'\r\n") {
		return "", fmt.Errorf("malformed D-Bus owner %q", value)
	}
	return owner, nil
}

func parseGdbusNotifyID(out []byte) (uint32, error) {
	match := gdbusNotifyID.FindStringSubmatch(strings.TrimSpace(string(out)))
	if match == nil {
		return 0, fmt.Errorf("malformed Notify result %q", strings.TrimSpace(string(out)))
	}
	return parsePositiveID(match[1])
}

func parseNotifySendID(out []byte) (uint32, error) {
	return parsePositiveID(strings.TrimSpace(string(out)))
}

func parsePositiveID(value string) (uint32, error) {
	id, err := strconv.ParseUint(value, 10, 32)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("invalid notification ID %q", value)
	}
	return uint32(id), nil
}

func runSessionCommand(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = sessionBusEnv()
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return out, fmt.Errorf("%w (%s)", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return out, err
}

// sessionBusReachable reports whether a session bus is advertised or its
// standard per-user socket exists.
func sessionBusReachable() bool {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	_, err := os.Stat("/run/user/" + strconv.Itoa(os.Getuid()) + "/bus")
	return err == nil
}

// sessionBusEnv falls back to the per-user bus socket when a service
// environment lacks the address, so a systemd user service still reaches
// the desktop session.
func sessionBusEnv() []string {
	env := loginEnviron(os.Environ())
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		sock := "/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"
		if _, err := os.Stat(sock); err == nil {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+sock)
		}
	}
	return env
}

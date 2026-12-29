package appboss

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Crash sources. A crash is an occurrence, not a level: each record is a
// sample of the incident its key names, so repeats coalesce and a crash loop
// escalates.
const (
	SourceCrash     = "crash"
	SourceNusaShell = "nusashell"
)

// reportUnclean tells NusaBoss that the previous process never shut down. On
// the same host boot NusaShell itself died — killed, out of memory, or a
// crash; across a reboot the host went down under it. Either way turns that
// were running were cut. A reboot the host's own records call planned is a
// routine record for the heartbeat; anything else is urgent.
func (a *App) reportUnclean(ctx context.Context, prev drepo.BossRun) {
	a.mu.Lock()
	boot := a.run.BootAt
	started := a.run.StartedAt
	a.mu.Unlock()
	when := prev.AliveAt
	if when.IsZero() {
		when = prev.StartedAt
	}
	down := started.Sub(when).Round(time.Second)
	hostDown := !boot.IsZero() && !prev.BootAt.IsZero() && absDuration(boot.Sub(prev.BootAt)) > sameBoot
	planned := hostDown && a.hostShutdownPlanned(ctx, prev.BootAt)
	var ev valueobject.SystemEvent
	var b strings.Builder
	switch {
	case planned:
		ev = valueobject.NewSystemEvent("host.planned_restart", SourceNusaShell, enum.EventRoutine,
			"The host restarted as planned while NusaShell was running")
		fmt.Fprintf(&b, "The host's own records show the shutdown was initiated — a user restart, an OS update, or a planned stop — not a crash or power loss. This platform gives NusaShell no graceful-stop path, so it was cut off anyway (booted %s).\n", boot.Format(time.RFC3339))
	case hostDown:
		ev = valueobject.NewSystemEvent("host.unexpected_shutdown", SourceNusaShell, enum.EventUrgent,
			"The host went down while NusaShell was running")
		fmt.Fprintf(&b, "The host rebooted (booted %s) while NusaShell was running, without shutting NusaShell down first: a power loss, a hard reset, a kernel panic, or a reboot that skipped the service stop.\n", boot.Format(time.RFC3339))
	default:
		ev = valueobject.NewSystemEvent("nusashell.unclean_exit", SourceNusaShell, enum.EventUrgent,
			"NusaShell stopped without shutting down")
		b.WriteString("The previous NusaShell process ended without its shutdown: it crashed, ran out of memory, or was killed (SIGKILL, a container stop past its grace period, a closed terminal).\n")
	}
	if prev.PID > 0 {
		fmt.Fprintf(&b, "\nPrevious process: PID %d, started %s.\n", prev.PID, prev.StartedAt.Format(time.RFC3339))
	}
	if !when.IsZero() {
		fmt.Fprintf(&b, "Last sign of life: %s (about %s before this start).\n", when.Format(time.RFC3339), down)
	}
	if planned {
		b.WriteString("\nTurns that were running then were interrupted. Check whether any need resuming — this is a record, not an alarm.\n")
		// Routine like a quiet crash record: the incident stays open for the
		// next heartbeat instead of costing a turn now.
		a.note(ev)
		a.save(ctx)
		return
	}
	b.WriteString("\nTurns that were running then were cut off. Find the cause from evidence — the host crash log, the NusaShell log, the threads that were busy — and say whether anything the owner started needs to be resumed.\n")
	if _, err := a.Emit(ctx, ev, b.String()); err != nil {
		a.log.Warn("the unclean exit was not delivered to NusaBoss", "error", err)
	}
}

// hostShutdownPlanned reports whether the host's own records say the shutdown
// that ended the previous boot was initiated — a user, a process, or the OS —
// rather than a crash or power loss. No evidence keeps the unsafe answer.
func (a *App) hostShutdownPlanned(ctx context.Context, since time.Time) bool {
	if a.shutdowns == nil {
		return false
	}
	ending, err := a.shutdowns.Ending(ctx, since, a.now())
	if err != nil {
		a.log.Debug("the host shutdown log could not be read", "error", err)
		return false
	}
	return ending == dservice.ShutdownPlanned
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// crashGroup is the records of one incident in one read.
type crashGroup struct {
	key      string
	severity enum.EventSeverity
	title    string
	records  []dservice.HostCrash
}

// readCrashes reads the host crash log since the last read and records each
// crash as a sample of its incident. What it means is decided here, from the
// facts: a memory kill or a crash loop is urgent and reaches NusaBoss now;
// any other crash is routine and waits for the next heartbeat as an open
// incident, so a desktop app that crashes now and then costs no turn.
func (a *App) readCrashes(ctx context.Context) {
	if a.crashes == nil {
		return
	}
	a.mu.Lock()
	since := a.crashCursor
	a.mu.Unlock()
	started := a.now()
	records, limit, err := a.crashes.Since(ctx, since)
	src := Source{Name: a.crashes.Name(), Kind: SourceCrash, State: SourceWatching}
	switch {
	case err != nil:
		src.State, src.Detail = SourceUnavailable, err.Error()
	case limit != "":
		src.State, src.Detail = SourceLimited, limit
	}
	a.mu.Lock()
	a.crashSource = src
	if err != nil {
		a.mu.Unlock()
		return
	}
	// The cursor trails the read by a minute: a record the log flushed late
	// is still read, and crashSeen keeps it from being read twice.
	cursor := started.Add(-time.Minute)
	if cursor.Before(since) {
		cursor = since
	}
	var fresh []dservice.HostCrash
	for _, r := range records {
		if _, dup := a.crashSeen[r.ID]; dup && r.ID != "" {
			continue
		}
		if r.ID != "" {
			a.crashSeen[r.ID] = r.At
		}
		fresh = append(fresh, r)
	}
	for id, at := range a.crashSeen {
		if at.Before(cursor) {
			delete(a.crashSeen, id)
		}
	}
	a.crashCursor = cursor
	groups := map[string]*crashGroup{}
	var order []string
	now := a.now()
	for _, r := range fresh {
		key, title := crashKey(r)
		g := groups[key]
		if g == nil {
			g = &crashGroup{key: key, severity: enum.EventRoutine, title: title}
			groups[key] = g
			order = append(order, key)
		}
		g.records = append(g.records, r)
		times := append(a.crashTimes[key], r.At)
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) <= crashLoopWindow {
				kept = append(kept, t)
			}
		}
		a.crashTimes[key] = kept
		switch {
		case r.Kind == dservice.CrashOOM:
			g.severity = enum.EventUrgent
		case r.Kind == dservice.CrashApp && len(kept) >= crashLoopCount:
			g.severity = enum.EventUrgent
			g.title = fmt.Sprintf("%s crashed %d times in %s", processName(r), len(kept), crashLoopWindow)
		}
	}
	for key, times := range a.crashTimes {
		if len(times) == 0 || now.Sub(times[len(times)-1]) > crashLoopWindow {
			delete(a.crashTimes, key)
		}
	}
	a.mu.Unlock()
	if len(order) == 0 {
		return
	}
	var urgent []*crashGroup
	for _, key := range order {
		g := groups[key]
		ev := valueobject.NewSystemEvent(g.key, SourceCrash, g.severity, g.title)
		if a.note(ev) && g.severity == enum.EventUrgent {
			urgent = append(urgent, g)
		}
	}
	a.save(ctx)
	if len(urgent) == 0 {
		return
	}
	// One event carries every urgent incident of this read.
	ev := valueobject.NewSystemEvent(urgent[0].key, SourceCrash, enum.EventUrgent, urgent[0].title)
	if len(urgent) > 1 {
		ev = valueobject.NewSystemEvent("crash", SourceCrash, enum.EventUrgent, fmt.Sprintf("%d crash incidents on the host", len(urgent)))
	}
	var b strings.Builder
	b.WriteString("The host crash log (")
	b.WriteString(src.Name)
	b.WriteString(") recorded:\n")
	for _, g := range urgent {
		fmt.Fprintf(&b, "\nIncident %s — %s\n", g.key, g.title)
		sort.Slice(g.records, func(i, j int) bool { return g.records[i].At.Before(g.records[j].At) })
		for _, r := range g.records {
			line := "- " + r.At.Format(time.RFC3339) + " " + processName(r)
			if r.PID > 0 {
				line += fmt.Sprintf(" (PID %d)", r.PID)
			}
			if r.Detail != "" {
				line += ": " + r.Detail
			}
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	if limit != "" {
		b.WriteString("\nNote: ")
		b.WriteString(limit)
		b.WriteString("\n")
	}
	b.WriteString("\nFind out what was affected — a NusaShell thread, an agent, a service the owner runs — and whether it is still happening.\n")
	if _, err := a.Deliver(ctx, ev, b.String()); err != nil {
		a.log.Warn("a crash event was not delivered to NusaBoss", "error", err)
	}
}

// crashKey names the incident a record belongs to, and its title.
func crashKey(r dservice.HostCrash) (string, string) {
	name := processName(r)
	switch r.Kind {
	case dservice.CrashOOM:
		if r.Process == "" {
			return "crash.oom", "The host ran out of memory"
		}
		return "crash.oom." + slug(r.Process), name + " was killed for lack of memory"
	case dservice.CrashKernel:
		return "host.kernel_panic", "The host recovered from a kernel crash"
	case dservice.CrashShutdown:
		return "host.unexpected_shutdown", "The host shut down unexpectedly"
	default:
		return "crash.app." + slug(r.Process), name + " crashed"
	}
}

func processName(r dservice.HostCrash) string {
	if r.Process == "" {
		return "a process"
	}
	return r.Process
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

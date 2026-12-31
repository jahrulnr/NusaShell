package main

import (
	"context"
	"log/slog"
	"time"
)

// stallTick is the stall watchdog's beat, and stallAfter the gap that counts
// as a stall: the process ran no goroutine for that long. A handler waiting
// on a lock never trips it — a blocked handler still ticks — so this names
// the other case, where even the liveness endpoint answered late.
const (
	stallTick  = time.Second
	stallAfter = 3 * time.Second
)

// stallGap reports the stop one tick observed: the time since the previous
// tick when that gap reaches stallAfter, zero otherwise.
func stallGap(prev, now time.Time) time.Duration {
	if gap := now.Sub(prev); gap >= stallAfter {
		return gap
	}
	return 0
}

// watchStalls logs one WARN for every stop of the process longer than
// stallAfter, until ctx ends.
func watchStalls(ctx context.Context) {
	t := time.NewTicker(stallTick)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if gap := stallGap(last, now); gap != 0 {
				slog.Warn("server stalled", "gap", gap.Round(time.Millisecond))
			}
			last = now
		}
	}
}

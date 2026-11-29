package enum

// WatchCheck is what a watcher runs to look at its subject.
type WatchCheck string

const (
	// WatchCommand is retained only to read a stored pre-catalog record.
	// It is never accepted as input and never reaches a probe.
	WatchCommand WatchCheck = "command"
	// WatchTCP connects directly to a host and port.
	WatchTCP WatchCheck = "tcp"
	// WatchURL fetches a URL; a 2xx or 3xx answer is a passing check.
	WatchURL WatchCheck = "url"
)

// ParseWatchCheck reads a registrable check kind; legacy command records are
// deliberately not accepted.
func ParseWatchCheck(v string) (WatchCheck, bool) {
	switch c := WatchCheck(v); c {
	case WatchTCP, WatchURL:
		return c, true
	}
	return "", false
}

// WatchFire is the condition that makes a watcher fire.
type WatchFire string

const (
	// WatchOnFail fires while the check fails and clears when it passes.
	WatchOnFail WatchFire = "fail"
	// WatchOnMatch fires while the output matches the pattern and clears when
	// it no longer does.
	WatchOnMatch WatchFire = "match"
	// WatchOnChange fires once each time the output differs from the previous
	// run; the first run only records the baseline.
	WatchOnChange WatchFire = "change"
)

// ParseWatchFire reads a fire condition; false for anything else.
func ParseWatchFire(v string) (WatchFire, bool) {
	switch f := WatchFire(v); f {
	case WatchOnFail, WatchOnMatch, WatchOnChange:
		return f, true
	}
	return "", false
}

// WatchWake is how soon a firing watcher reaches the resident assistant.
type WatchWake string

const (
	// WakeAtHeartbeat records the condition; the next heartbeat reads it.
	WakeAtHeartbeat WatchWake = "heartbeat"
	// WakeNow delivers the condition as an urgent event at once.
	WakeNow WatchWake = "now"
)

// ParseWatchWake reads a wake mode; false for anything else.
func ParseWatchWake(v string) (WatchWake, bool) {
	switch w := WatchWake(v); w {
	case WakeAtHeartbeat, WakeNow:
		return w, true
	}
	return "", false
}

// WatchStatus is where a watcher stands after its last run.
type WatchStatus string

const (
	// WatchNew has not run yet.
	WatchNew WatchStatus = ""
	// WatchOK ran and its condition does not hold.
	WatchOK WatchStatus = "ok"
	// WatchFiring ran and its condition holds (or, on change, just changed).
	WatchFiring WatchStatus = "firing"
	// WatchBroken could not determine its check's result: it watches nothing.
	WatchBroken WatchStatus = "broken"
	// WatchUnsupported is a retained legacy record that cannot run.
	WatchUnsupported WatchStatus = "unsupported"
)

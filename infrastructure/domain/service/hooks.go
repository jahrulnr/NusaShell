package service

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// HookRunRequest is one hook command an event's turn asks this host to run
// (ADR-0023 §4): the command, its timeout, the event as JSON on stdin, and
// the working directory it starts in.
type HookRunRequest struct {
	Event   enum.HookEvent
	Matcher string
	Command valueobject.HookCommand
	Payload []byte
	Dir     string
}

// HookRunResult is one hook run as the turn sees it: the verdict ADR-0023 §5
// reads out of it and how long the process took.
type HookRunResult struct {
	Verdict    valueobject.HookVerdict
	DurationMs int64
}

// HookRunKey names one hook across turns: its event, the matcher of the group
// it came from, its command, and who owns it. Source "" is the owner's file;
// a plugin id keeps a plugin's hook apart from an identical owner command
// (ADR-0023 §9).
type HookRunKey struct {
	Event   enum.HookEvent
	Matcher string
	Command string
	Source  string
}

// HookRunRecord is the last run of one hook as Settings shows it: when, how
// long, what it came to, and the detail line.
type HookRunRecord struct {
	At         time.Time
	DurationMs int64
	Outcome    valueobject.HookOutcome
	Detail     string
}

// HookRunner runs the owner's hook commands on the host NusaShell runs on and
// remembers the last run of each. Nil in a composition means no hook runs.
type HookRunner interface {
	// Run executes one command and answers its verdict. It does not fail
	// the turn: a launch error, a timeout, and a nonzero exit are verdicts.
	Run(ctx context.Context, req HookRunRequest) HookRunResult
	// LastRuns answers the last run recorded for each hook so far.
	LastRuns() map[HookRunKey]HookRunRecord
}

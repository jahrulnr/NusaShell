package valueobject

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// HookOutcome is what one hook's last run came to, as Settings shows it:
// the hook answered (ok), blocked what it judged (blocked), or failed in a
// way that never blocks (failed).
type HookOutcome string

const (
	HookOutcomeOK      HookOutcome = "ok"
	HookOutcomeBlocked HookOutcome = "blocked"
	HookOutcomeFailed  HookOutcome = "failed"
)

// HookRunResult is what running one hook command produced, before ADR-0023 §5
// reads a verdict out of it. The zero value reads as a clean exit with no
// output.
type HookRunResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// TimedOut marks a run the hook's own timeout ended; Timeout is the
	// limit that expired.
	TimedOut bool
	Timeout  time.Duration
	// Signal names the signal that ended the process, when one did.
	Signal string
	// LaunchError is non-empty when the command could not start at all.
	LaunchError string
}

// HookVerdict is one hook run read the way ADR-0023 §5 says. One run can
// carry more than one effect: a block with a reason and added context, say.
type HookVerdict struct {
	Outcome  HookOutcome
	Block    bool
	Reason   string
	End      bool
	Contexts []string
	// Detail is what the last-run record keeps: a failure's cause, or the
	// block's reason.
	Detail string
}

// hookJSONOutput is the answer a hook prints on stdout (ADR-0023 §5). Unknown
// fields are ignored: the format is shared with other tools.
type hookJSONOutput struct {
	Decision           string `json:"decision"`
	Reason             string `json:"reason"`
	Continue           *bool  `json:"continue"`
	StopReason         string `json:"stopReason"`
	HookSpecificOutput *struct {
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
		AdditionalContext        string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// InterpretHookRun reads one hook run as ADR-0023 §5 says:
//
//	exit 0, no JSON   → continue; stdout ignored, except for UserPromptSubmit,
//	                    where plain text is added context
//	exit 0 with JSON  → decision "block" with a reason; continue:false with a
//	                    stopReason, a block too except on Stop; a PreToolUse
//	                    permissionDecision (only "allow" is no objection); and
//	                    additionalContext
//	exit 2            → block; stderr is the reason
//	anything else     → the hook failed; the turn continues
func InterpretHookRun(event enum.HookEvent, r HookRunResult) HookVerdict {
	if r.LaunchError != "" {
		return hookFailed("could not start: " + oneLine(r.LaunchError))
	}
	if r.TimedOut {
		return hookFailed("timed out after " + hookDurationText(r.Timeout))
	}
	if r.Signal != "" {
		return hookFailed(hookExitDetail(r.Signal, r.Stderr))
	}
	switch r.ExitCode {
	case 0:
	case 2:
		reason := strings.TrimSpace(r.Stderr)
		return HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: reason, Detail: cutHookText(reason, HookDetailRunes)}
	default:
		return hookFailed(hookExitDetail(fmt.Sprintf("exit %d", r.ExitCode), r.Stderr))
	}
	trimmed := strings.TrimSpace(r.Stdout)
	if trimmed == "" {
		return HookVerdict{Outcome: HookOutcomeOK}
	}
	if !strings.HasPrefix(trimmed, "{") {
		// Plain stdout: the one event that reads it as added context is
		// UserPromptSubmit. Everywhere else it is ignored.
		if event == enum.HookEventUserPromptSubmit {
			if text := cutHookText(strings.TrimSpace(r.Stdout), HookContextRunes); text != "" {
				return HookVerdict{Outcome: HookOutcomeOK, Contexts: []string{text}}
			}
		}
		return HookVerdict{Outcome: HookOutcomeOK}
	}
	var out hookJSONOutput
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return hookFailed("invalid JSON output: " + oneLine(err.Error()))
	}
	v := HookVerdict{Outcome: HookOutcomeOK}
	var reasons []string
	if out.Decision == "block" {
		v.Block = true
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if out.Continue != nil && !*out.Continue {
		if event == enum.HookEventStop {
			// On Stop continue:false ends the turn whatever another hook says.
			v.End = true
			v.Block = false
			if reason := strings.TrimSpace(out.StopReason); reason != "" {
				v.Detail = cutHookText(reason, HookDetailRunes)
			}
			reasons = nil
		} else {
			v.Block = true
			if reason := strings.TrimSpace(out.StopReason); reason != "" {
				reasons = append(reasons, reason)
			}
		}
	}
	if h := out.HookSpecificOutput; h != nil {
		if event == enum.HookEventPreToolUse && h.PermissionDecision != "" && h.PermissionDecision != "allow" {
			// Only "allow" means the hook has no objection: it never skips
			// the policy, the guard, or an approval. "ask" blocks, because
			// an API turn has no one to ask at that point.
			v.Block = true
			if reason := strings.TrimSpace(h.PermissionDecisionReason); reason != "" {
				reasons = append(reasons, reason)
			}
		}
		if ctx := strings.TrimSpace(h.AdditionalContext); ctx != "" {
			v.Contexts = append(v.Contexts, cutHookText(ctx, HookContextRunes))
		}
	}
	if v.Block {
		v.Reason = strings.Join(reasons, "\n")
		v.Outcome = HookOutcomeBlocked
		v.Detail = cutHookText(v.Reason, HookDetailRunes)
	} else if v.End {
		v.Outcome = HookOutcomeOK
	}
	return v
}

// hookFailed is a run that changed nothing: the turn continues and the
// last-run record says why.
func hookFailed(detail string) HookVerdict {
	return HookVerdict{Outcome: HookOutcomeFailed, Detail: cutHookText(detail, HookDetailRunes)}
}

// hookExitDetail names a nonzero exit and the first line the hook wrote on
// stderr — the one word the owner needs, not a copy of the output.
func hookExitDetail(where, stderr string) string {
	if head := firstLine(stderr); head != "" {
		return where + ": " + head
	}
	return where
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func oneLine(s string) string { return firstLine(s) }

// hookDurationText writes a timeout the way the owner set it: "60s", not
// "1m0s".
func hookDurationText(d time.Duration) string {
	if d <= 0 {
		return DefaultHookTimeout.String()
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}

// HookDecision is several hooks' verdicts of one event merged in file order
// (ADR-0023 §5): one block is enough to block, reasons and contexts join in
// file order, and a Stop hook's continue:false ends the turn whatever another
// hook says.
type HookDecision struct {
	Block    bool
	Reasons  []string
	End      bool
	Contexts []string
}

// Reason is the merged block reason: every hook's reason, in file order, one
// per line. Empty when a hook blocked with nothing to say.
func (d HookDecision) Reason() string { return strings.Join(d.Reasons, "\n") }

// MergeHookVerdicts merges one event's verdicts, in file order.
func MergeHookVerdicts(verdicts []HookVerdict) HookDecision {
	var d HookDecision
	for _, v := range verdicts {
		if v.End {
			d.End = true
		}
		if v.Block {
			d.Block = true
			if v.Reason != "" {
				d.Reasons = append(d.Reasons, v.Reason)
			}
		}
		d.Contexts = append(d.Contexts, v.Contexts...)
	}
	if d.End {
		// continue:false ends the turn whatever another hook says.
		d.Block = false
		d.Reasons = nil
	}
	return d
}

// HookDetail is a verdict's last-run detail cut to the record's bound.
func HookDetail(detail string) string { return cutHookText(detail, HookDetailRunes) }

// cutHookText bounds s to at most n runes, ellipsizing what it cut.
func cutHookText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:n-1]), "\n") + "…"
}

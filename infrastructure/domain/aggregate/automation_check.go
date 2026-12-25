package aggregate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// AutomationCheck is the check a repeating automation runs before the model:
// what it looks at and the condition that starts a run. The zero value is no
// check.
type AutomationCheck struct {
	Kind    enum.WatchCheck
	Target  string
	When    enum.WatchFire
	Pattern string
}

// IsZero reports whether there is no check.
func (c AutomationCheck) IsZero() bool {
	return c.Kind == "" && c.Target == "" && c.When == "" && c.Pattern == ""
}

// Key names this exact definition; state stored under another key is not its
// state.
func (c AutomationCheck) Key() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{string(c.Kind), c.Target, string(c.When), c.Pattern}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// AutomationCheckState is where an automation's check stood after its last
// look.
type AutomationCheckState struct {
	Status    enum.AutomationCheckStatus
	Detail    string // why the check could not look; empty otherwise
	Baseline  string
	CheckedAt time.Time
}

// AutomationVerdict is what one look means for the due firing.
type AutomationVerdict struct {
	Status enum.AutomationCheckStatus // started, idle, or broken
	Detail string
	Digest string // the baseline to keep once the started run completes; empty when there is none
}

// SetCheck sets the check that runs before each firing's model call; the
// zero value clears it. Only a repeating automation takes one.
func (a *Automation) SetCheck(c AutomationCheck) error {
	if c.IsZero() {
		a.check = AutomationCheck{}
		return nil
	}
	if a.schedule.Kind() != valueobject.ScheduleCron {
		return errors.New("only a repeating automation takes a check before its runs")
	}
	target, err := watchTarget(c.Kind, c.Target)
	if err != nil {
		return err
	}
	if err := watchFireRule(c.When, c.Pattern); err != nil {
		return err
	}
	a.check = AutomationCheck{Kind: c.Kind, Target: target, When: c.When, Pattern: c.Pattern}
	return nil
}

// Check returns the check that runs before each firing's model call.
func (a Automation) Check() AutomationCheck { return a.check }

// JudgeCheck reads one probe result against the stored baseline and says
// what the due firing does: a check that could not look starts nothing,
// change with no baseline starts a run — there is nothing handled to
// compare against — and the fire condition decides the rest.
func (a Automation) JudgeCheck(r valueobject.WatchResult, baseline string) AutomationVerdict {
	if r.Err != "" {
		return AutomationVerdict{Status: enum.AutomationCheckBroken, Detail: clipDetail(r.Err)}
	}
	holds, digest := watchHolds(a.check.When, a.check.Pattern, r, baseline)
	if a.check.When == enum.WatchOnChange && baseline == "" {
		holds = true
	}
	if !holds {
		return AutomationVerdict{Status: enum.AutomationCheckIdle}
	}
	return AutomationVerdict{Status: enum.AutomationCheckStarted, Digest: digest}
}

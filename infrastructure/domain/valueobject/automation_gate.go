package valueobject

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// AutomationGateWhen says when a run's effect — its chat notification and
// its chain to the next automation — may be suppressed after the run
// completes. The run itself always happens: the gate is evaluated on the
// finished reply, never before the model call.
type AutomationGateWhen string

const (
	// GateAlways never suppresses: every completed run notifies and chains.
	GateAlways AutomationGateWhen = "always"
	// GateChanged suppresses the effect when the run's final text matches
	// the previous completed run's — the automation only speaks when its
	// answer actually moved.
	GateChanged AutomationGateWhen = "changed"
)

// AutomationGate is an automation's post-run suppression rule. The zero
// value is GateAlways — no gate.
type AutomationGate struct {
	when AutomationGateWhen
}

// NewAutomationGate validates a gate's when word; "" reads as always.
func NewAutomationGate(when string) (AutomationGate, error) {
	switch w := AutomationGateWhen(strings.TrimSpace(when)); w {
	case "", GateAlways:
		return AutomationGate{when: GateAlways}, nil
	case GateChanged:
		return AutomationGate{when: GateChanged}, nil
	}
	return AutomationGate{}, errors.New("gate when must be always or changed")
}

// When is the gate's rule; an unhydrated gate reads as always.
func (g AutomationGate) When() AutomationGateWhen {
	if g.when == "" {
		return GateAlways
	}
	return g.when
}

// AutomationOutcomeHash fingerprints a run's final text for the changed
// gate: all whitespace runs collapse to one space and the result is hashed,
// so a reply that only re-wrapped its lines still counts as unchanged. Every
// completed run stores it, so switching a gate to changed has a baseline
// already.
func AutomationOutcomeHash(finalText string) string {
	normalized := strings.Join(strings.Fields(finalText), " ")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

package target

import (
	"fmt"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// replayedState is the authoritative in-memory migration state rebuilt from
// the ledger. The on-disk ID map is only a snapshot; the ledger is the
// append-only record of truth, so resume reconstructs bindings, lookup
// index, per-kind committed counters, and per-source last state by replaying
// it with the same state machine ValidateBundle enforces.
type replayedState struct {
	bindings             []domain.IDBinding
	index                map[string]int
	lastState            map[string]string
	committedKinds       map[string]int64
	committedTargets     map[string]bool
	committedByFirstPart map[string]string
}

// validateResumeHeaders validates what a resume may rely on without
// depending on snapshot completeness: both control files are individually
// well-formed, their migration id and plan digest agree with each other and
// the ledger, and the ledger sequence is continuous. Cross-checks that would
// require the snapshot to be complete (binding presence, receipt counts) are
// deliberately absent — a crash window leaves the ledger legitimately ahead
// of the last flushed snapshot, and replay rebuilds the missing state.
func validateResumeHeaders(receipt domain.Receipt, idMap domain.IDMap, ledger []domain.LedgerEntry) error {
	if err := receipt.Validate(); err != nil {
		return err
	}
	if err := receipt.ValidateStatus(); err != nil {
		return err
	}
	if err := idMap.Validate(); err != nil {
		return err
	}
	if receipt.MigrationID != idMap.MigrationID || receipt.PlanDigest != idMap.PlanDigest {
		return fmt.Errorf("%w: receipt and ID map headers", domain.ErrStateConflict)
	}
	selected := make(map[domain.SurfaceID]bool, len(receipt.Selection.Effective))
	for _, surface := range receipt.Selection.Effective {
		selected[surface] = true
	}
	for i, entry := range ledger {
		if err := entry.Validate(); err != nil {
			return err
		}
		if entry.Seq != int64(i+1) || entry.MigrationID != receipt.MigrationID || entry.PlanDigest != receipt.PlanDigest {
			return fmt.Errorf("%w: ledger sequence or headers", domain.ErrStateConflict)
		}
		surface := domain.SurfaceID(entry.Surface)
		// A stored receipt names what its release imported, which may be excluded today.
		if !selected[surface] {
			return fmt.Errorf("%w: ledger surface outside selection", domain.ErrStateConflict)
		}
	}
	return nil
}

// replayLedger rebuilds the authoritative state from ledger entries using
// the same transition rules as ValidateBundle: a reserve must follow an
// empty or failed state, a commit needs a reservation and a stable digest,
// a failure needs a reservation, a skip needs any prior state. Bindings are
// emitted in first-reservation order so snapshots stay deterministic.
func replayLedger(ledger []domain.LedgerEntry) (replayedState, error) {
	out := replayedState{
		bindings:             []domain.IDBinding{},
		index:                map[string]int{},
		lastState:            map[string]string{},
		committedKinds:       map[string]int64{},
		committedTargets:     map[string]bool{},
		committedByFirstPart: map[string]string{},
	}
	digests := map[string]string{}
	for _, entry := range ledger {
		key, _ := entry.Source.Key()
		state := out.lastState[key]
		switch entry.Operation {
		case domain.OperationReserve:
			if state != "" && state != domain.LedgerFailed {
				return out, fmt.Errorf("%w: duplicate reservation", domain.ErrStateConflict)
			}
			if _, ok := out.index[key]; !ok {
				out.index[key] = len(out.bindings)
				out.bindings = append(out.bindings, domain.IDBinding{Source: entry.Source, Target: entry.Target, Status: domain.BindingReserved})
			} else {
				binding := &out.bindings[out.index[key]]
				binding.Status = domain.BindingReserved
				binding.ObjectDigest = ""
			}
			state = domain.LedgerReserved
			digests[key] = entry.ObjectDigest
		case domain.OperationCommit:
			if state != domain.LedgerReserved || entry.ObjectDigest == "" {
				return out, fmt.Errorf("%w: commit without reservation and digest", domain.ErrStateConflict)
			}
			if digests[key] != "" && digests[key] != entry.ObjectDigest {
				return out, fmt.Errorf("%w: changed object digest", domain.ErrStateConflict)
			}
			state = domain.LedgerCommitted
			digests[key] = entry.ObjectDigest
			binding := &out.bindings[out.index[key]]
			binding.Status = domain.BindingCommitted
			binding.ObjectDigest = entry.ObjectDigest
			out.committedKinds[entry.Target.Kind]++
			out.committedTargets[entry.Target.Kind+"/"+entry.Target.ID] = true
			if len(entry.Source.IDParts) > 0 {
				out.committedByFirstPart[entry.Source.Kind+"|"+entry.Source.IDParts[0]] = entry.Target.ID
			}
		case domain.OperationSkip:
			if state == "" {
				return out, fmt.Errorf("%w: skip without reservation", domain.ErrStateConflict)
			}
		case domain.OperationFail:
			if state != domain.LedgerReserved {
				return out, fmt.Errorf("%w: failure without reservation", domain.ErrStateConflict)
			}
			state = domain.LedgerFailed
			binding := &out.bindings[out.index[key]]
			binding.Status = domain.BindingReserved
			binding.ObjectDigest = ""
		}
		out.lastState[key] = state
	}
	return out, nil
}

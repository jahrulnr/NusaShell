package migration

import "fmt"

// ValidateBundle reconciles the materialized ID map, append-only ledger, and
// receipt imported counts. It never repairs or resumes.
func ValidateBundle(receipt Receipt, idMap IDMap, ledger []LedgerEntry) error {
	if err := receipt.Validate(); err != nil {
		return err
	}
	if err := receipt.ValidateStatus(); err != nil {
		return err
	}
	if err := idMap.Validate(); err != nil {
		return err
	}
	for _, entry := range ledger {
		if err := entry.Validate(); err != nil {
			return err
		}
	}
	if receipt.MigrationID != idMap.MigrationID || receipt.PlanDigest != idMap.PlanDigest {
		return fmt.Errorf("%w: receipt and ID map headers", ErrStateConflict)
	}
	bindings := make(map[string]IDBinding, len(idMap.Bindings))
	for _, binding := range idMap.Bindings {
		key, _ := binding.Source.Key()
		bindings[key] = binding
	}
	selected := make(map[SurfaceID]bool, len(receipt.Selection.Effective))
	for _, surface := range receipt.Selection.Effective {
		selected[surface] = true
	}
	committed := make(map[SurfaceID]int64, len(receipt.Selection.Effective))
	type replayState struct {
		status string
		digest string
		target TargetRef
	}
	states := make(map[string]replayState, len(bindings))
	for i, entry := range ledger {
		if entry.Seq != int64(i+1) || entry.MigrationID != receipt.MigrationID || entry.PlanDigest != receipt.PlanDigest {
			return fmt.Errorf("%w: ledger sequence or headers", ErrStateConflict)
		}
		key, _ := entry.Source.Key()
		surface := SurfaceID(entry.Surface)
		// A stored receipt names what its release imported, which may be excluded today.
		if !selected[surface] {
			return fmt.Errorf("%w: ledger surface outside selection", ErrStateConflict)
		}
		binding, ok := bindings[key]
		if !ok || binding.Target != entry.Target {
			return fmt.Errorf("%w: ledger binding", ErrStateConflict)
		}
		state := states[key]
		switch entry.Operation {
		case OperationReserve:
			if state.status != "" && state.status != LedgerFailed {
				return fmt.Errorf("%w: duplicate reservation", ErrStateConflict)
			}
			state = replayState{status: LedgerReserved, digest: entry.ObjectDigest, target: entry.Target}
		case OperationCommit:
			if state.status != LedgerReserved || entry.ObjectDigest == "" {
				return fmt.Errorf("%w: commit without reservation and digest", ErrStateConflict)
			}
			if state.digest != "" && state.digest != entry.ObjectDigest {
				return fmt.Errorf("%w: changed object digest", ErrStateConflict)
			}
			state.status = LedgerCommitted
			state.digest = entry.ObjectDigest
			committed[surface]++
		case OperationSkip:
			if state.status == "" {
				return fmt.Errorf("%w: skip without reservation", ErrStateConflict)
			}
		case OperationFail:
			if state.status != LedgerReserved {
				return fmt.Errorf("%w: failure without reservation", ErrStateConflict)
			}
			state.status = LedgerFailed
		}
		states[key] = state
	}
	if len(states) != len(bindings) {
		return fmt.Errorf("%w: ID map without ledger reservation", ErrStateConflict)
	}
	for key, binding := range bindings {
		state := states[key]
		want := BindingReserved
		if state.status == LedgerCommitted {
			want = BindingCommitted
		}
		if binding.Status != want || state.target != binding.Target {
			return fmt.Errorf("%w: ID map replay status", ErrStateConflict)
		}
		if binding.Status == BindingCommitted && (binding.ObjectDigest == "" || binding.ObjectDigest != state.digest) {
			return fmt.Errorf("%w: committed binding digest", ErrStateConflict)
		}
	}
	for _, surface := range AllSurfaces() {
		// Derived surfaces have no ledger lines of their own: secrets live
		// inside owner objects, messages inside room files, labels inside
		// room metadata.
		if surface == SurfaceSecrets || surface == SurfaceMessages || surface == SurfaceLabels {
			continue
		}
		if committed[surface] != receipt.Surfaces[surface].Counts.Imported {
			return fmt.Errorf("%w: receipt imported count for %s", ErrStateConflict, surface)
		}
	}
	if receipt.Status == ReceiptComplete || receipt.Status == ReceiptPartial {
		for _, state := range states {
			if state.status != LedgerCommitted && state.status != LedgerFailed && state.status != LedgerSkipped {
				return fmt.Errorf("%w: terminal receipt retains pending state", ErrStateConflict)
			}
		}
	}
	return nil
}

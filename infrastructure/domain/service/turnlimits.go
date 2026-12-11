package service

// TurnLimits are the per-turn resource overrides a room's resolver binds
// for its turns — the review room's step and compaction budgets. Zero
// fields keep the shared conversation config's value.
type TurnLimits struct {
	// MaxSteps caps the turn loop's steps — the review pass's
	// max_iterations budget.
	MaxSteps int
	// CompactBudgetPct lowers the compaction threshold for this turn's
	// room, as a percent of the model's window.
	CompactBudgetPct int
}

package service

// TurnLimits are the per-turn resource overrides a room's resolver binds
// for its turns. Zero fields keep the shared conversation config's value.
type TurnLimits struct {
	// MaxSteps caps the turn loop's steps; zero keeps
	// conversation.max_turn_steps.
	MaxSteps int
	// CompactBudgetPct lowers the compaction threshold for this turn's
	// room, as a percent of the model's window.
	CompactBudgetPct int
}

package valueobject

// HeartbeatRef marks an assistant message in the resident room as the copy
// of a heartbeat run's report: Room is the watch room the run happened in,
// Run is the report's own message id there. The web links the line to its
// run; the model replaying the resident room reads only the report text.
// Routine marks the quiet acknowledgement: the copy folds in the
// transcript and stays out of replay and the next heartbeat's snapshot.
type HeartbeatRef struct {
	Room    string
	Run     string
	Routine bool
}

// Set reports whether the reference names a run.
func (h HeartbeatRef) Set() bool { return h.Room != "" && h.Run != "" }

// IsRoutine reports whether the reference marks a routine heartbeat
// acknowledgement — a copy that folds and never replays.
func (h HeartbeatRef) IsRoutine() bool { return h.Set() && h.Routine }

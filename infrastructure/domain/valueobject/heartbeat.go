package valueobject

// HeartbeatRef marks an assistant message in the resident room as the copy
// of a heartbeat run's report: Room is the watch room the run happened in,
// Run is the report's own message id there. The web links the line to its
// run; the model replaying the resident room reads only the report text.
type HeartbeatRef struct {
	Room string
	Run  string
}

// Set reports whether the reference names a run.
func (h HeartbeatRef) Set() bool { return h.Room != "" && h.Run != "" }

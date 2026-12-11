package enum

// WorkerEnvelope is the capability boundary an ephemeral worker room
// runs under. The zero value means unrestricted — an ordinary room or a
// lifecycle=thread room sees every tool the room binding offers.
type WorkerEnvelope string

const (
	// WorkerEnvelopeRead leaves only tools that cannot mutate: file and
	// media reads, search, workspace and skill reads, and the
	// conversation/board/memory read operations. Every write, spawn,
	// execute, and browser action is gone from the wire.
	WorkerEnvelopeRead WorkerEnvelope = "read"
)

func (w WorkerEnvelope) String() string {
	return string(w)
}

func ParseWorkerEnvelope(v string) (WorkerEnvelope, bool) {
	switch w := WorkerEnvelope(v); w {
	case WorkerEnvelopeRead:
		return w, true
	}
	return "", false
}

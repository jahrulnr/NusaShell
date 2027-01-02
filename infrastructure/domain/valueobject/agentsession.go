package valueobject

// AgentSession is an agent's own session for a thread it is not serving at
// the moment, kept so the agent can go on from it (ADR-0028).
type AgentSession struct {
	// ID is the agent's handle.
	ID string `json:"id"`
	// ReadThrough is the last message of the thread the agent has seen.
	ReadThrough string `json:"readThrough,omitempty"`
}

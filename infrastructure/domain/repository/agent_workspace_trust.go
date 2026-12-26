package repository

import "context"

// AgentWorkspaceTrust records host-side markers some agent CLIs require
// before opening a session in a working directory.
type AgentWorkspaceTrust interface {
	// Ensure records trust for workspaceDir when the agent command needs it.
	// agentCommand is the configured command; agentResolved is its PATH
	// resolution when known, else "".
	Ensure(ctx context.Context, agentCommand, agentResolved, workspaceDir string) error
}

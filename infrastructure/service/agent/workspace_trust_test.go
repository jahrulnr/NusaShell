package agent

import (
	"context"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

type trustSpy struct {
	mu    sync.Mutex
	calls []trustCall
}

type trustCall struct {
	command, resolved, cwd string
}

func (s *trustSpy) Ensure(ctx context.Context, agentCommand, agentResolved, workspaceDir string) error {
	s.mu.Lock()
	s.calls = append(s.calls, trustCall{agentCommand, agentResolved, workspaceDir})
	s.mu.Unlock()
	return ctx.Err()
}

var _ drepo.AgentWorkspaceTrust = (*trustSpy)(nil)

func TestEnsureWorkspaceTrustInvokesPort(t *testing.T) {
	spy := &trustSpy{}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", WorkspaceTrust: spy})
	a, err := aggregate.NewAgent("a", "A", "cursor-agent", []string{"acp"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	rt.ensureWorkspaceTrust(context.Background(), &a, "/tmp/nusashell-trust-unit")
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.calls) != 1 || spy.calls[0].cwd != "/tmp/nusashell-trust-unit" {
		t.Fatalf("calls = %+v, want one cwd", spy.calls)
	}
}

func TestEnsureWorkspaceTrustSkipsWhenNil(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	a, err := aggregate.NewAgent("a", "A", "cursor-agent", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	rt.ensureWorkspaceTrust(context.Background(), &a, "/tmp")
}

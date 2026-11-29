package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestMissingStoredAgentIsCodedAgentUnavailable(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	if err := d.Agents.Delete(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}
	err := send(t, d, nil, SendOptions{Agent: "claude"})
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "agent_unavailable" {
		t.Fatalf("missing stored agent = status %d code %q err %v; want 400/agent_unavailable", ae.StatusCode(), ae.Code(), err)
	}
}

func TestOtherBadAgentInputStaysInvalidArgument(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	err := send(t, d, nil, SendOptions{Agent: "claude", Environment: enum.Environment("cloud")})
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "" {
		t.Fatalf("bad agent input = status %d code %q err %v; want 400 without a stable code, so transport derives invalid_argument", ae.StatusCode(), ae.Code(), err)
	}
}

func TestMissingStoredAgentDoesNotPersistTheUserLine(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	if err := d.Agents.Delete(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}
	receipt := NewPersistenceReceipt()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: receipt, ProviderID: "gw1", ModelID: "m1", Message: "hi", Opts: SendOptions{Agent: "claude"}}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	err := <-j.Result
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Code() != "agent_unavailable" {
		t.Fatalf("missing agent = %v", err)
	}
	if receipt.UserMessagePersisted() {
		t.Fatal("the refused send persisted its user line")
	}
	conv, loadErr := d.Convs.Load(t.Context(), "room")
	if loadErr == nil && len(conv.Messages()) != 0 {
		t.Fatalf("messages = %d, want none", len(conv.Messages()))
	}
}

func TestAvailableStoredAgentStillPersistsTheUserLine(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	receipt := NewPersistenceReceipt()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: receipt, ProviderID: "gw1", ModelID: "m1", Message: "hi", Opts: SendOptions{Agent: "claude"}}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-j.Result; err != nil {
		t.Fatal(err)
	}
	if !receipt.UserMessagePersisted() {
		t.Fatal("a normal agent send did not persist its user line")
	}
}

func TestNeverExistentAgentIsAlsoAgentUnavailable(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	err := send(t, d, nil, SendOptions{Agent: "bad agent!"})
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "agent_unavailable" {
		t.Fatalf("never-existent agent = status %d code %q err %v; want 400/agent_unavailable", ae.StatusCode(), ae.Code(), err)
	}
}

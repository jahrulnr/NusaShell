package toolexec

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func mustCall(t *testing.T, id, input string, budget int) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, "exec", input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatalf("NewToolCall: %v", err)
	}
	if budget > 0 {
		call.SetOutputBudget(budget)
	}
	return call
}

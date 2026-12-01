package repoagent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

func TestImportRoundTripDigestAndConflict(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := New(dir, secrets)

	agent, err := aggregate.NewAgent("a_test123", "Alpha", "cmd", []string{"--flag"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.SetEnv(map[string]string{"TOKEN": "secret:agent/a_test123/env/TOKEN"}); err != nil {
		t.Fatal(err)
	}
	agent.SetAutoStart(true)
	if err := repo.Import(ctx, &agent); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if err := secrets.Set(ctx, "agent/a_test123/env/TOKEN", "plaintext-value"); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(ctx, "a_test123")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Env()["TOKEN"] != "plaintext-value" {
		t.Fatalf("resolved env = %q", loaded.Env()["TOKEN"])
	}
	inspected, err := repo.Inspect(ctx, "a_test123")
	if err != nil {
		t.Fatal(err)
	}
	if inspected.Env()["TOKEN"] != "secret:agent/a_test123/env/TOKEN" {
		t.Fatalf("unresolved env = %q", inspected.Env()["TOKEN"])
	}
	digest1, err := repo.ImportDigest(ctx, "a_test123")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, &agent); err != nil {
		t.Fatalf("identical re-import must be a no-op: %v", err)
	}
	digest2, _ := repo.ImportDigest(ctx, "a_test123")
	if digest1 != digest2 {
		t.Fatal("digest not stable")
	}
	other, err := aggregate.NewAgent("a_test123", "Changed", "cmd", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, &other); !errors.Is(err, ErrAgentImportConflict) {
		t.Fatalf("err = %v, want conflict", err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %d err %v", len(list), err)
	}
	_ = time.Now
}

// TestImportDefaultsRunsAfterTheAgent proves the settings surface can write an
// imported agent's session defaults without invalidating the agent object: the
// agent's own digest ignores defaults, a later re-import of the same agent is a
// no-op, and a changed agent field is still a conflict.
func TestImportDefaultsRunsAfterTheAgent(t *testing.T) {
	ctx := context.Background()
	repo := New(t.TempDir(), nil)
	agent, err := aggregate.NewAgent("a_defaults", "Defaults", "cmd", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, &agent); err != nil {
		t.Fatal(err)
	}
	before, err := repo.ImportDigest(ctx, "a_defaults")
	if err != nil {
		t.Fatal(err)
	}
	defaults := valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}
	if err := repo.ImportDefaults(ctx, "a_defaults", defaults); err != nil {
		t.Fatal(err)
	}
	after, err := repo.ImportDigest(ctx, "a_defaults")
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("defaults changed the agent digest")
	}
	loaded, err := repo.Load(ctx, "a_defaults")
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Defaults(); len(got) != 1 || got[0].ID != "mode" || got[0].Value != "plan" {
		t.Fatalf("defaults = %+v", got)
	}
	if err := repo.Import(ctx, &agent); err != nil {
		t.Fatalf("re-import after defaults must be a no-op: %v", err)
	}
	changed, err := aggregate.NewAgent("a_defaults", "Renamed", "cmd", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, &changed); !errors.Is(err, ErrAgentImportConflict) {
		t.Fatalf("err = %v, want conflict", err)
	}
	if err := repo.ImportDefaults(ctx, "a_missing", defaults); !errors.Is(err, ErrAgentImportConflict) {
		t.Fatalf("defaults for a missing agent = %v", err)
	}
}

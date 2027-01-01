package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// The tool catalog reads the web search settings while compose is still
// wiring, before the local-models gate exists. Settings that name a provider
// must not ask that missing gate.
func TestComposeWithAProviderWebSearch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	prov, err := aggregate.NewProvider("router", "Router", "http://127.0.0.1:1/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	if err := repoprovider.NewProviderRepository(filepath.Join(cfg.Storage.Dir, "providers"), secrets).Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"websearch":{"backend":"provider","provider":"router"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := composeTest(t, cfg, secrets, configPath, t.TempDir(), testCredentials{})
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		eng.logger.Close()
	})
}

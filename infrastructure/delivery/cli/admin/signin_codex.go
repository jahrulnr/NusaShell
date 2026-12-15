package admin

import (
	"os/exec"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/service/codexcli"
)

// deviceAuthorizerFor returns the device sign-in seam for the provider
// app: the official Codex CLI login, run under a NusaShell-owned home,
// answers for the ChatGPT-plan Codex backend — matched by endpoint host,
// like every provider quirk. Every other provider reports sign-in
// unsupported. The seam is an injected dependency, so the match lives in
// this named, separately testable function rather than inline at the
// composition site.
func deviceAuthorizerFor(dataDir string) func(*aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
	return func(p *aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
		if !enum.ChatGPT.MatchesEndpoint(p.Endpoint()) {
			return nil, false
		}
		return codexcli.NewDeviceAuthorizer(dataDir, exec.LookPath), true
	}
}

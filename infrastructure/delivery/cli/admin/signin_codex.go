package admin

import (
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
func deviceAuthorizerFor(dataDir string, lookPath func(string) (string, error)) func(*aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
	// One authorizer for the life of the Boot: its in-flight login runs are
	// the state Start and Poll share, so a per-call instance would leave
	// every Poll looking at an empty run map.
	codex := codexcli.NewDeviceAuthorizer(dataDir, lookPath)
	return func(p *aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
		if !enum.ChatGPT.MatchesEndpoint(p.Endpoint()) {
			return nil, false
		}
		return codex, true
	}
}

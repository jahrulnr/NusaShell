package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	svcnative "github.com/jahrulnr/nusashell/infrastructure/service/browser/native"
)

// The desktop shell spawns Core with the private browser bridge's
// coordinates: the loopback MCP endpoint and the per-spawn bearer that is
// both the bridge credential and the WebSocket desktop-admission proof.
const (
	envNativeBrowserEndpoint = "NUSASHELL_NATIVE_BROWSER_ENDPOINT"
	envNativeBrowserToken    = "NUSASHELL_NATIVE_BROWSER_TOKEN"
)

var nativeBrowserTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// connectNativeBrowser reads the desktop bridge env pair and, when both
// are set, runs the MCP handshake before serving. Both unset leaves the
// chromedp browser alone and returns (nil, "", nil). Exactly one set, a
// malformed value, or a failed connect fails startup — the error names
// the variable, never a token value.
func connectNativeBrowser(ctx context.Context) (*svcnative.Client, string, error) {
	endpoint, hasEndpoint := os.LookupEnv(envNativeBrowserEndpoint)
	token, hasToken := os.LookupEnv(envNativeBrowserToken)
	if !hasEndpoint && !hasToken {
		return nil, "", nil
	}
	if hasEndpoint != hasToken {
		return nil, "", fmt.Errorf("%s and %s must be set together", envNativeBrowserEndpoint, envNativeBrowserToken)
	}
	if !nativeBrowserTokenPattern.MatchString(token) {
		return nil, "", fmt.Errorf("%s must be a 64-character lowercase hex token", envNativeBrowserToken)
	}
	client, err := svcnative.Connect(ctx, endpoint, token)
	if err != nil {
		if errors.Is(err, dservice.ErrInvalidConfig) {
			return nil, "", fmt.Errorf("%s must be http://127.0.0.1:<port>/mcp", envNativeBrowserEndpoint)
		}
		return nil, "", fmt.Errorf("could not connect to the desktop browser bridge: %w", err)
	}
	return client, token, nil
}

// Package agentupdate holds the outbound adapters that read agent package
// metadata from public registries and install the allowlisted packages.
// It fetches version facts and runs the package manager; it never guesses
// at an installation it does not recognize.
package agentupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/mod/semver"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// maxBody caps the registry document. A /latest manifest is a few KiB;
// anything past 1 MiB is not the document this adapter asked for.
const maxBody = 1 << 20

// npmPackages are the only package names this adapter will ask about or
// install.
var npmPackages = map[string]bool{
	"@agentclientprotocol/claude-agent-acp": true,
	"@agentclientprotocol/codex-acp":        true,
}

// RunFunc executes a local command and returns what it wrote to stdout and
// stderr. env entries overlay the process environment; dir is the working
// directory ("" inherits).
type RunFunc func(ctx context.Context, env []string, dir string, name string, args ...string) (stdout, stderr []byte, err error)

// NPM reads the latest published version of an allowlisted npm package
// from a registry's packument endpoint and installs exact versions under a
// prefix with the npm found next to that installation or on the login
// PATH. It implements dservice.AgentPackages.
type NPM struct {
	client  *http.Client
	baseURL string
	run     RunFunc
	login   func() string
}

var _ dservice.AgentPackages = (*NPM)(nil)

// NewNPM binds the adapter to an HTTP client, a registry base
// (https://registry.npmjs.org in production, an httptest server in tests),
// the process runner, and the login PATH npm is looked up on.
func NewNPM(client *http.Client, baseURL string, run RunFunc, loginPath func() string) *NPM {
	return &NPM{client: client, baseURL: strings.TrimRight(baseURL, "/"), run: run, login: loginPath}
}

// Latest returns the stable version the registry reports for packageName.
// A name outside the allowlist fails before any request; only a 200 whose
// document names packageName and carries a full stable semver version
// counts. Returned errors never carry the response body.
func (n *NPM) Latest(ctx context.Context, packageName string) (string, error) {
	if !npmPackages[packageName] {
		return "", fmt.Errorf("agentupdate: %q is not an updatable agent package", packageName)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		n.baseURL+"/"+url.PathEscape(packageName)+"/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	res, err := n.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("agentupdate: registry request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agentupdate: registry answered %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return "", fmt.Errorf("agentupdate: read registry document: %w", err)
	}
	if len(body) > maxBody {
		return "", fmt.Errorf("agentupdate: registry document exceeds %d bytes", maxBody)
	}
	var doc struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("agentupdate: decode registry document: %w", err)
	}
	if doc.Name != packageName {
		return "", fmt.Errorf("agentupdate: registry answered for a different package")
	}
	v := "v" + doc.Version
	// Canonical equality demands the full MAJOR.MINOR.PATCH form; the
	// explicit checks keep prerelease and build suffixes out.
	if semver.Canonical(v) != v || semver.Prerelease(v) != "" || semver.Build(v) != "" {
		return "", fmt.Errorf("agentupdate: registry version is not a stable release")
	}
	return doc.Version, nil
}

// Install puts exactly version of packageName under prefix by running
// `npm install -g --prefix <prefix> <package>@<version>`. A package
// outside the allowlist and a version that is not a full stable semver
// version are refused before anything runs; the platform file decides
// how npm is found and whether it runs at all.
func (n *NPM) Install(ctx context.Context, prefix, packageName, version string) error {
	if !npmPackages[packageName] {
		return fmt.Errorf("agentupdate: %q is not an updatable agent package", packageName)
	}
	v := "v" + version
	if semver.Canonical(v) != v || semver.Prerelease(v) != "" || semver.Build(v) != "" {
		return fmt.Errorf("agentupdate: %q is not a stable release version", version)
	}
	return n.install(ctx, prefix, packageName, version)
}

// npmDenied matches npm's error code line for a refused filesystem write.
var npmDenied = regexp.MustCompile(`(?m)^npm (?:error|ERR!) code (?:EACCES|EPERM)\s*$`)

// runNPM executes the resolved npm with the install arguments and maps
// its failure: a deadline is a timeout, npm's own error lines are the
// message, and anything else is the run error itself.
func (n *NPM) runNPM(ctx context.Context, env []string, dir, npm string, args ...string) error {
	_, stderr, runErr := n.run(ctx, env, dir, npm, args...)
	if runErr == nil {
		return nil
	}
	if errors.Is(runErr, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
		return errors.New("npm did not finish in time")
	}
	// The usual failure on a prefix another user owns (npm run with sudo);
	// npm's own text for it is a page of syscall details.
	if npmDenied.Match(stderr) {
		return fmt.Errorf("NusaShell has no permission to write to %s", dir)
	}
	if text := npmErrorText(stderr); text != "" {
		return errors.New(text)
	}
	return runErr
}

// npmErrorText renders npm's own failure lines — the stderr lines that
// start with "npm error" or "npm ERR!", prefix removed — joined with a
// space, secret-scrubbed and cut to 300 characters. Empty when npm said
// nothing recognizable.
func npmErrorText(stderr []byte) string {
	var parts []string
	for _, line := range strings.Split(string(stderr), "\n") {
		line = strings.TrimSpace(line)
		for _, prefix := range []string{"npm error", "npm ERR!"} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				if rest = strings.TrimSpace(rest); rest != "" {
					parts = append(parts, rest)
				}
				break
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	text := redact.String(strings.Join(parts, " "))
	if utf8.RuneCountInString(text) > 300 {
		text = string([]rune(text)[:300])
	}
	return text
}

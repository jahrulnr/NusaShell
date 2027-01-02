package docker

import (
	"context"
	"errors"
	"regexp"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Docker answers in prose. These are the ones with a way out worth naming.
var explanations = []struct {
	code  string
	match *regexp.Regexp
	lead  string
}{
	{dservice.DockerCodeCertificate, regexp.MustCompile(`(?i)x509:|certificate signed by unknown|certificate is not trusted`),
		"this computer's Docker does not trust the registry's certificate"},
	{dservice.DockerCodeDiskFull, regexp.MustCompile(`(?i)no space left on device|disk quota exceeded`),
		"the disk where Docker keeps its data is full"},
	{dservice.DockerCodeSignIn, regexp.MustCompile(`(?i)unauthorized|authentication required|no basic auth credentials|access denied|pull access denied|403 forbidden|denied: `),
		"the registry wants a sign-in, or this image does not exist"},
	{dservice.DockerCodeNoNetwork, regexp.MustCompile(`(?i)no such host|i/o timeout|TLS handshake timeout|network is unreachable|connection refused|temporary failure in name resolution|context deadline exceeded|server misbehaving`),
		"the registry cannot be reached"},
	{dservice.DockerCodeArchitecture, regexp.MustCompile(`(?i)exec format error|no matching manifest for`),
		"this image is made for another kind of processor"},
	{dservice.DockerCodeUnavailable, regexp.MustCompile(`(?i)cannot connect to the docker daemon|is the docker daemon running|failed to connect to the docker api|dial unix .* (no such file|permission denied)|docker daemon is not running`),
		"Docker does not answer"},
}

// explain puts a name on an error Docker gave as text. The text stays: it
// holds the image or the path.
func explain(err error) error {
	if err == nil || dservice.DockerCode(err) != "" || errors.Is(err, context.Canceled) {
		return err
	}
	text := err.Error()
	for _, e := range explanations {
		if e.match.MatchString(text) {
			return &dservice.DockerCallError{Code: e.code, Err: wrapped{e.lead + ": " + lastLine(text), err}}
		}
	}
	return err
}

// lastLine is where docker puts the reason after a long log.
func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

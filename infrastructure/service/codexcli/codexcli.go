// Package codexcli is the Codex CLI sign-in and refresh adapter (#221,
// path A on #248): the official `codex login --device-auth` binary runs in
// a NusaShell-owned CODEX_HOME, and NusaShell refreshes the token family
// itself. It speaks the device-code and OAuth ports; it owns no policy.
package codexcli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// ClientID is the Codex CLI's public client id. Used for sign-in via the
// binary and for refresh; see #248 (owner-accepted risk).
const ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

// TokenURL is the refresh endpoint.
const TokenURL = "https://auth.openai.com/oauth/token"

const (
	verifyURLHost = "auth.openai.com/codex/device"
	startTimeout  = 30 * time.Second
	pollInterval  = 5 * time.Second
	sessionTTL    = 15 * time.Minute
)

var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// loginRun is one in-flight device login: the process, its private
// CODEX_HOME, and a channel that closes when the process exits. tail keeps
// the last output lines for the failure log; userCode is what the redactor
// strips from them.
type loginRun struct {
	cmd      *exec.Cmd
	home     string
	done     chan struct{}
	exitErr  error // written before done closes
	userCode string

	tailMu sync.Mutex
	tail   []string
}

// DeviceAuthorizer implements appprovider.DeviceAuthorizer by running the
// official `codex login --device-auth` in a NusaShell-owned CODEX_HOME.
type DeviceAuthorizer struct {
	dataDir  string
	lookPath func(string) (string, error)

	mu   sync.Mutex
	runs map[string]*loginRun
}

// NewDeviceAuthorizer. dataDir holds the temporary login homes under
// dataDir/signin/codex/<session>. lookPath is exec.LookPath in production;
// tests inject a fake.
func NewDeviceAuthorizer(dataDir string, lookPath func(string) (string, error)) *DeviceAuthorizer {
	return &DeviceAuthorizer{dataDir: dataDir, lookPath: lookPath, runs: map[string]*loginRun{}}
}

var _ appprovider.DeviceAuthorizer = (*DeviceAuthorizer)(nil)

func randHex() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Start spawns `codex login --device-auth` under a fresh private home and
// reads its banner for the verification URL and one-time code.
func (a *DeviceAuthorizer) Start(ctx context.Context, _ *aggregate.Provider) (appprovider.DeviceCode, error) {
	path, err := a.lookPath("codex")
	if err != nil {
		return appprovider.DeviceCode{}, fmt.Errorf("codexcli: codex binary not found")
	}
	homeID, err := randHex()
	if err != nil {
		return appprovider.DeviceCode{}, fmt.Errorf("codexcli: session id")
	}
	home := filepath.Join(a.dataDir, "signin", "codex", homeID)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return appprovider.DeviceCode{}, fmt.Errorf("codexcli: login home")
	}
	fail := func(err error) (appprovider.DeviceCode, error) {
		_ = os.RemoveAll(home)
		return appprovider.DeviceCode{}, err
	}

	cmd := exec.Command(path, "login", "--device-auth")
	cmd.Env = append(system.LoginEnviron(os.Environ()), "CODEX_HOME="+home)
	startInOwnGroup(cmd)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return fail(fmt.Errorf("codexcli: start login process"))
	}

	lines := make(chan string, 4096)
	go scanLines(pr, lines)

	// The run exists before the banner parse so every output line — banner
	// included — lands in the failure tail; userCode is filled in once the
	// banner yields it.
	run := &loginRun{cmd: cmd, home: home, done: make(chan struct{})}

	var verifyURL, userCode string
	var promptSeen bool
	timer := time.NewTimer(startTimeout)
	defer timer.Stop()
	for verifyURL == "" || userCode == "" {
		select {
		case line, ok := <-lines:
			if !ok {
				killGroup(cmd)
				_ = cmd.Wait()
				_ = pw.Close()
				return fail(fmt.Errorf("codexcli: login process ended before the banner"))
			}
			run.appendTail(line)
			line = strings.TrimSpace(ansiEscape.ReplaceAllString(line, ""))
			if verifyURL == "" {
				verifyURL = bannerURL(line)
			}
			if strings.Contains(line, "Enter this one-time code") {
				promptSeen = true
				continue
			}
			if promptSeen && userCode == "" && line != "" {
				userCode = line
			}
		case <-timer.C:
			killGroup(cmd)
			_ = cmd.Wait()
			_ = pw.Close()
			return fail(fmt.Errorf("codexcli: login banner timed out"))
		case <-ctx.Done():
			killGroup(cmd)
			_ = cmd.Wait()
			_ = pw.Close()
			return fail(ctx.Err())
		}
	}

	run.userCode = userCode
	deviceID, err := randHex()
	if err != nil {
		killGroup(cmd)
		_ = cmd.Wait()
		_ = pw.Close()
		return fail(fmt.Errorf("codexcli: session id"))
	}
	a.mu.Lock()
	a.runs[deviceID] = run
	a.mu.Unlock()

	// The banner is parsed; the process now waits on the owner's browser.
	// Keep draining its output for its whole life — the tail feeds the
	// failure log — and reap it on exit. done closes only after the drain
	// finishes, so a terminal Poll sees the complete tail.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for line := range lines {
			run.appendTail(line)
		}
	}()
	go func() {
		run.exitErr = cmd.Wait()
		_ = pw.Close() // EOF for the scanner once the process is gone
		<-drained
		close(run.done)
	}()

	return appprovider.DeviceCode{
		DeviceID:        deviceID,
		UserCode:        userCode,
		VerificationURL: verifyURL,
		Interval:        pollInterval,
		ExpiresAt:       time.Now().Add(sessionTTL),
	}, nil
}

// bannerURL pulls the verification URL out of a banner line: the field that
// names the device page, with surrounding punctuation trimmed.
func bannerURL(line string) string {
	if !strings.Contains(line, verifyURLHost) {
		return ""
	}
	for f := range strings.FieldsSeq(line) {
		if strings.Contains(f, verifyURLHost) {
			return strings.Trim(f, ".,;:!?)]}\"'")
		}
	}
	return ""
}

// scanLines forwards each stripped-output line until the pipe ends.
func scanLines(pr *io.PipeReader, lines chan<- string) {
	defer close(lines)
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		lines <- sc.Text()
	}
}

// Poll reports pending while the login process runs; once it exits, a zero
// status means auth.json landed and a non-zero one means the owner (or the
// vendor) refused. Every terminal answer drops the home and the run.
func (a *DeviceAuthorizer) Poll(_ context.Context, _ *aggregate.Provider, dc appprovider.DeviceCode) (appprovider.DevicePoll, error) {
	a.mu.Lock()
	run, ok := a.runs[dc.DeviceID]
	if !ok {
		a.mu.Unlock()
		slog.Warn("codex sign-in unknown session", "reason", "not started by this process or already settled")
		return appprovider.DevicePoll{}, valueobject.ErrSignInRefused
	}
	select {
	case <-run.done:
		// Claim the terminal transition: exactly one Poll proceeds.
		delete(a.runs, dc.DeviceID)
		a.mu.Unlock()
	default:
		a.mu.Unlock()
		return appprovider.DevicePoll{Pending: true}, nil
	}
	defer func() { _ = os.RemoveAll(run.home) }()
	if run.exitErr != nil {
		slog.Warn("codex sign-in exited",
			"exit", exitCode(run.exitErr),
			"output_tail", strings.Join(run.redactedTail(), "\n"))
		return appprovider.DevicePoll{}, valueobject.ErrSignInRefused
	}
	tok, err := readAuthJSON(run.home)
	if err != nil {
		slog.Warn("codex sign-in exited", "reason", authJSONReason(err))
		return appprovider.DevicePoll{}, valueobject.ErrSignInRefused
	}
	return appprovider.DevicePoll{Token: tok}, nil
}

// tailLimit bounds the failure log's output_tail.
const tailLimit = 20

// appendTail keeps the last tailLimit sanitized output lines.
func (r *loginRun) appendTail(line string) {
	line = strings.TrimSpace(ansiEscape.ReplaceAllString(line, ""))
	if line == "" {
		return
	}
	r.tailMu.Lock()
	defer r.tailMu.Unlock()
	r.tail = append(r.tail, line)
	if len(r.tail) > tailLimit {
		r.tail = r.tail[len(r.tail)-tailLimit:]
	}
}

// redactedTail is the kept output with the one-time code removed: the line
// after "Enter this one-time code" becomes "<code>", and the code string
// itself is replaced wherever it appears.
func (r *loginRun) redactedTail() []string {
	r.tailMu.Lock()
	defer r.tailMu.Unlock()
	out := make([]string, len(r.tail))
	promptNext := false
	for i, line := range r.tail {
		switch {
		case strings.Contains(line, "Enter this one-time code"):
			out[i] = line
			promptNext = true
		case promptNext:
			out[i] = "<code>"
			promptNext = false
		case r.userCode != "" && strings.Contains(line, r.userCode):
			out[i] = strings.ReplaceAll(line, r.userCode, "<code>")
		default:
			out[i] = line
		}
	}
	return out
}

// exitCode is the process's exit status, or -1 when Wait failed without one
// (a signal, for example).
func exitCode(err error) int {
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode()
	}
	return -1
}

// errAuthIncomplete marks an auth.json that parsed but lacks the fields a
// credential needs; errAuthJSONMalformed marks one that does not parse.
var (
	errAuthIncomplete    = errors.New("codexcli: auth.json misses required fields")
	errAuthJSONMalformed = errors.New("codexcli: auth.json is not valid JSON")
)

// authJSONReason classifies a readAuthJSON failure for the log — a category,
// never the file's contents.
func authJSONReason(err error) string {
	switch {
	case os.IsNotExist(err):
		return "auth.json missing"
	case errors.Is(err, errAuthIncomplete):
		return "auth.json incomplete"
	case errors.Is(err, errAuthJSONMalformed):
		return "auth.json malformed"
	default:
		return "auth.json unreadable"
	}
}

// authFile is the slice of the binary's auth.json this adapter reads.
type authFile struct {
	Tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		AccountID    string `json:"account_id"`
	} `json:"tokens"`
}

// readAuthJSON turns the login home's auth.json into the account's
// credential material.
func readAuthJSON(home string) (valueobject.OAuthToken, error) {
	raw, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil {
		return valueobject.OAuthToken{}, err
	}
	var f authFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return valueobject.OAuthToken{}, fmt.Errorf("%w: %v", errAuthJSONMalformed, err)
	}
	if f.Tokens.AccessToken == "" || f.Tokens.AccountID == "" {
		return valueobject.OAuthToken{}, errAuthIncomplete
	}
	email, name := accountClaims(f.Tokens.IDToken)
	return valueobject.OAuthToken{
		AccessToken:  f.Tokens.AccessToken,
		RefreshToken: f.Tokens.RefreshToken,
		ExpiresAt:    jwtExpiry(f.Tokens.AccessToken),
		Account: valueobject.OAuthAccount{
			ID:    f.Tokens.AccountID,
			Email: email,
			Name:  name,
		},
		ClientID: ClientID,
	}, nil
}

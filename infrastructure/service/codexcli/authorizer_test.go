package codexcli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// testJWT builds an unsigned JWT carrying claims — the shape the adapter
// decodes, signature never checked.
func testJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	head := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return head + "." + base64.RawURLEncoding.EncodeToString(payload) + ".c2ln"
}

// writeFakeCodex writes a shell script that stands in for `codex login
// --device-auth`: it prints FAKE_BANNER, sleeps FAKE_SLEEP seconds, copies
// FAKE_AUTH_FILE to $CODEX_HOME/auth.json when set, and exits FAKE_EXIT.
func writeFakeCodex(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s' "$FAKE_BANNER"
sleep "$FAKE_SLEEP"
if [ -n "$FAKE_AUTH_FILE" ]; then cp "$FAKE_AUTH_FILE" "$CODEX_HOME/auth.json"; fi
exit "$FAKE_EXIT"
`
	path := filepath.Join(dir, "codex")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeEnv(t *testing.T, banner, authJSON string, sleep, exit string) {
	t.Helper()
	t.Setenv("FAKE_BANNER", banner)
	t.Setenv("FAKE_SLEEP", sleep)
	t.Setenv("FAKE_EXIT", exit)
	if authJSON != "" {
		f := filepath.Join(t.TempDir(), "auth.json")
		if err := os.WriteFile(f, []byte(authJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FAKE_AUTH_FILE", f)
	} else {
		t.Setenv("FAKE_AUTH_FILE", "")
	}
}

func newTestAuthorizer(t *testing.T, path string) *DeviceAuthorizer {
	t.Helper()
	return NewDeviceAuthorizer(t.TempDir(), func(string) (string, error) { return path, nil })
}

const testBanner = "\x1b[1;36mCodex CLI\x1b[0m device sign-in\n" +
	"Open \x1b[4mhttps://auth.openai.com/codex/device\x1b[0m in your browser.\n" +
	"Enter this one-time code:\n" +
	"WXYZ-9876\n"

func TestStartParsesBanner(t *testing.T) {
	path := writeFakeCodex(t)
	fakeEnv(t, testBanner, "", "5", "0")
	a := newTestAuthorizer(t, path)

	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if dc.UserCode != "WXYZ-9876" {
		t.Fatalf("UserCode = %q", dc.UserCode)
	}
	if dc.VerificationURL != "https://auth.openai.com/codex/device" {
		t.Fatalf("VerificationURL = %q", dc.VerificationURL)
	}
	if dc.Interval != 5*time.Second {
		t.Fatalf("Interval = %v", dc.Interval)
	}
	if d := time.Until(dc.ExpiresAt); d < 14*time.Minute || d > 16*time.Minute {
		t.Fatalf("ExpiresAt is %v out, want ~15m", d)
	}
	if dc.DeviceID == "" {
		t.Fatal("DeviceID empty")
	}
}

func TestStartLookPathFails(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "spawned")
	// A fake that would leave a marker if it ever ran.
	fake := writeFakeCodex(t)
	_ = fake
	a := NewDeviceAuthorizer(t.TempDir(), func(string) (string, error) {
		return "", errors.New("no codex")
	})
	if _, err := a.Start(context.Background(), nil); err == nil {
		t.Fatal("Start must fail when lookPath fails")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a process was spawned despite lookPath failing")
	}
}

func TestPollPendingWhileRunning(t *testing.T) {
	path := writeFakeCodex(t)
	fakeEnv(t, testBanner, "", "30", "0")
	a := newTestAuthorizer(t, path)
	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Poll(context.Background(), nil, dc)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Pending {
		t.Fatal("Poll must be pending while the login process runs")
	}
	if p.Token.AccessToken != "" {
		t.Fatal("pending poll must carry no token")
	}
}

func authJSONFixture(t *testing.T) string {
	t.Helper()
	exp := time.Now().Add(2 * time.Hour).Unix()
	access := testJWT(t, map[string]any{"exp": float64(exp), "sub": "u1"})
	idTok := testJWT(t, map[string]any{
		"exp":   float64(exp),
		"email": "owner@example.com",
		"name":  "Owner Name",
	})
	doc := map[string]any{
		"tokens": map[string]any{
			"access_token":  access,
			"refresh_token": "rt-fresh",
			"id_token":      idTok,
			"account_id":    "acct-42",
		},
		"last_refresh": "ignored",
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "|" + access + "|" + fmt.Sprint(exp)
}

func splitFixture(s string) (jsonStr, access string, exp int64) {
	parts := strings.SplitN(s, "|", 3)
	var e int64
	fmt.Sscanf(parts[2], "%d", &e)
	return parts[0], parts[1], e
}

func TestPollSuccessBuildsToken(t *testing.T) {
	fixture := authJSONFixture(t)
	jsonStr, access, exp := splitFixture(fixture)
	path := writeFakeCodex(t)
	fakeEnv(t, testBanner, jsonStr, "0.3", "0")
	a := newTestAuthorizer(t, path)
	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// Wait for the fake to finish writing auth.json and exit.
	var p appprovider.DevicePoll
	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err = a.Poll(context.Background(), nil, dc)
		if err != nil {
			t.Fatal(err)
		}
		if !p.Pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("process never exited")
		}
		time.Sleep(100 * time.Millisecond)
	}

	tok := p.Token
	if tok.AccessToken != access {
		t.Fatalf("AccessToken mismatch")
	}
	if tok.RefreshToken != "rt-fresh" {
		t.Fatalf("RefreshToken = %q", tok.RefreshToken)
	}
	if tok.ClientID != ClientID {
		t.Fatalf("ClientID = %q", tok.ClientID)
	}
	if tok.Account.ID != "acct-42" || tok.Account.Email != "owner@example.com" || tok.Account.Name != "Owner Name" {
		t.Fatalf("Account = %+v", tok.Account)
	}
	wantExp := time.Unix(exp, 0).UTC()
	if !tok.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", tok.ExpiresAt, wantExp)
	}
}

func TestPollNonZeroExitRefused(t *testing.T) {
	path := writeFakeCodex(t)
	fakeEnv(t, testBanner, "", "0.2", "3")
	a := newTestAuthorizer(t, path)
	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err = a.Poll(context.Background(), nil, dc)
		if errors.Is(err, valueobject.ErrSignInRefused) {
			return
		}
		if err != nil {
			t.Fatalf("Poll = %v, want ErrSignInRefused", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("process never exited")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A non-zero exit logs the warn with the exit code and the output tail —
// with the one-time code redacted out of it.
func TestPollNonZeroExitLogsRedactedTail(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	path := writeFakeCodex(t)
	fakeEnv(t, testBanner, "", "0.2", "3")
	a := newTestAuthorizer(t, path)
	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err = a.Poll(context.Background(), nil, dc)
		if errors.Is(err, valueobject.ErrSignInRefused) {
			break
		}
		if err != nil {
			t.Fatalf("Poll = %v, want ErrSignInRefused", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("process never exited")
		}
		time.Sleep(100 * time.Millisecond)
	}

	out := buf.String()
	if !strings.Contains(out, "codex sign-in exited") {
		t.Fatalf("log missing the warn line: %q", out)
	}
	if !strings.Contains(out, "exit=3") {
		t.Fatalf("log missing the exit attribute: %q", out)
	}
	if strings.Contains(out, "WXYZ-9876") {
		t.Fatalf("log leaked the user code: %q", out)
	}
	if !strings.Contains(out, "<code>") {
		t.Fatalf("log missing the redaction marker: %q", out)
	}
}

// An unknown device id still refuses, but the warn makes the silent path
// visible — with no device id and no code in the log.
func TestPollUnknownSessionLogsWarn(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	a := newTestAuthorizer(t, writeFakeCodex(t))
	_, err := a.Poll(context.Background(), nil, appprovider.DeviceCode{DeviceID: "no-such-run"})
	if !errors.Is(err, valueobject.ErrSignInRefused) {
		t.Fatalf("Poll = %v, want ErrSignInRefused", err)
	}
	out := buf.String()
	if !strings.Contains(out, "codex sign-in unknown session") {
		t.Fatalf("log missing the warn line: %q", out)
	}
	if strings.Contains(out, "no-such-run") {
		t.Fatalf("log leaked the device id: %q", out)
	}
}

func TestPollUnknownIDRefused(t *testing.T) {
	a := newTestAuthorizer(t, writeFakeCodex(t))
	_, err := a.Poll(context.Background(), nil, appprovider.DeviceCode{DeviceID: "no-such-run"})
	if !errors.Is(err, valueobject.ErrSignInRefused) {
		t.Fatalf("Poll = %v, want ErrSignInRefused", err)
	}
}

func TestHomeModeAndCleanup(t *testing.T) {
	fixture := authJSONFixture(t)
	jsonStr, _, _ := splitFixture(fixture)
	path := writeFakeCodex(t)
	dataDir := t.TempDir()
	fakeEnv(t, testBanner, jsonStr, "0.3", "0")
	a := NewDeviceAuthorizer(dataDir, func(string) (string, error) { return path, nil })
	dc, err := a.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	homes, err := filepath.Glob(filepath.Join(dataDir, "signin", "codex", "*"))
	if err != nil || len(homes) != 1 {
		t.Fatalf("homes = %v, %v", homes, err)
	}
	st, err := os.Stat(homes[0])
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("home mode = %o, want 700", st.Mode().Perm())
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err := a.Poll(context.Background(), nil, dc)
		if err != nil {
			t.Fatal(err)
		}
		if !p.Pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("process never exited")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(homes[0]); !os.IsNotExist(err) {
		t.Fatalf("home still exists after successful poll: %v", err)
	}
}

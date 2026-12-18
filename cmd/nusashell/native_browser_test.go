package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

// clearNativeEnv unsets both bridge variables for the test, restoring
// whatever the process environment held afterwards.
func clearNativeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{envNativeBrowserEndpoint, envNativeBrowserToken} {
		if v, ok := os.LookupEnv(key); ok {
			t.Cleanup(func() { _ = os.Setenv(key, v) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(key) })
		}
		_ = os.Unsetenv(key)
	}
}

const (
	testNativeEndpoint = "http://127.0.0.1:1/mcp"
	testNativeToken    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// Both variables unset is the unchanged chromedp-only boot.
func TestConnectNativeBrowserUnset(t *testing.T) {
	clearNativeEnv(t)
	client, token, err := connectNativeBrowser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if client != nil || token != "" {
		t.Fatalf("client=%v token=%q, want nil/empty", client, token)
	}
}

// Exactly one variable set fails startup naming the pair — never a
// value.
func TestConnectNativeBrowserHalfSet(t *testing.T) {
	clearNativeEnv(t)
	for _, tc := range []struct {
		name  string
		set   string
		value string
	}{
		{"endpoint only", envNativeBrowserEndpoint, testNativeEndpoint},
		{"token only", envNativeBrowserToken, testNativeToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.set, tc.value)
			_, _, err := connectNativeBrowser(context.Background())
			if err == nil {
				t.Fatal("half-configured bridge must fail startup")
			}
			for _, key := range []string{envNativeBrowserEndpoint, envNativeBrowserToken} {
				if !strings.Contains(err.Error(), key) {
					t.Fatalf("error %q does not name %s", err, key)
				}
			}
			if strings.Contains(err.Error(), testNativeToken) || strings.Contains(err.Error(), testNativeEndpoint) {
				t.Fatalf("error leaks a value: %q", err)
			}
		})
	}
}

// A malformed value fails startup naming its own variable.
func TestConnectNativeBrowserMalformed(t *testing.T) {
	clearNativeEnv(t)
	for _, tc := range []struct {
		name    string
		key     string
		value   string
		wantKey string
	}{
		{"short token", envNativeBrowserToken, "abc123", envNativeBrowserToken},
		{"uppercase token", envNativeBrowserToken, strings.Repeat("A", 64), envNativeBrowserToken},
		{"non-hex token", envNativeBrowserToken, strings.Repeat("g", 64), envNativeBrowserToken},
		{"foreign endpoint", envNativeBrowserEndpoint, "http://example.com/mcp", envNativeBrowserEndpoint},
		{"wrong path", envNativeBrowserEndpoint, "http://127.0.0.1:1/other", envNativeBrowserEndpoint},
		{"empty endpoint", envNativeBrowserEndpoint, "", envNativeBrowserEndpoint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envNativeBrowserEndpoint, testNativeEndpoint)
			t.Setenv(envNativeBrowserToken, testNativeToken)
			t.Setenv(tc.key, tc.value)
			_, _, err := connectNativeBrowser(context.Background())
			if err == nil {
				t.Fatal("malformed bridge config must fail startup")
			}
			if !strings.Contains(err.Error(), tc.wantKey) {
				t.Fatalf("error %q does not name %s", err, tc.wantKey)
			}
			if strings.Contains(err.Error(), tc.value) && tc.value != "" {
				t.Fatalf("error leaks the value: %q", err)
			}
		})
	}
}

// A well-formed pair whose bridge is not listening fails startup —
// fail-closed, no degraded chromedp start — and the error never carries
// the token.
func TestConnectNativeBrowserNoBridge(t *testing.T) {
	clearNativeEnv(t)
	t.Setenv(envNativeBrowserEndpoint, testNativeEndpoint)
	t.Setenv(envNativeBrowserToken, testNativeToken)
	client, token, err := connectNativeBrowser(context.Background())
	if err == nil {
		t.Fatal("dead bridge must fail startup")
	}
	if client != nil {
		t.Fatal("client returned on failure")
	}
	if token != "" {
		t.Fatal("token returned on failure")
	}
	if !strings.Contains(err.Error(), "desktop browser bridge") {
		t.Fatalf("error = %q", err)
	}
	if strings.Contains(err.Error(), testNativeToken) {
		t.Fatalf("error leaks the token: %q", err)
	}
}

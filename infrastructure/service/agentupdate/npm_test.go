package agentupdate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// registryFake serves one canned answer and records what it saw; the
// handler runs on the server goroutine, so the count is atomic and the
// URI mutex-guarded.
type registryFake struct {
	*httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	uri  string
}

func newRegistryFake(t *testing.T, status int, body string) *registryFake {
	t.Helper()
	f := &registryFake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.mu.Lock()
		f.uri = r.URL.RequestURI()
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.Server.Close)
	return f
}

func (f *registryFake) lastURI() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uri
}

func TestLatestReturnsRegistryVersion(t *testing.T) {
	for _, tc := range []struct{ name, uri string }{
		{"@agentclientprotocol/claude-agent-acp", "/@agentclientprotocol%2Fclaude-agent-acp/latest"},
		{"@agentclientprotocol/codex-acp", "/@agentclientprotocol%2Fcodex-acp/latest"},
	} {
		f := newRegistryFake(t, http.StatusOK,
			`{"name":"`+tc.name+`","version":"1.4.2","dist":{"tarball":"https://x.test/t.tgz"},"extra":"ignored"}`)
		r := NewNPM(f.Client(), f.URL+"/", nil, nil)
		got, err := r.Latest(context.Background(), tc.name)
		if err != nil {
			t.Fatalf("%s: Latest error: %v", tc.name, err)
		}
		if got != "1.4.2" {
			t.Fatalf("%s: version = %q", tc.name, got)
		}
		if uri := f.lastURI(); uri != tc.uri {
			t.Fatalf("%s: request uri = %s, want %s", tc.name, uri, tc.uri)
		}
		if f.hits.Load() != 1 {
			t.Fatalf("%s: %d requests", tc.name, f.hits.Load())
		}
	}
}

func TestLatestRejectsUnlistedPackageBeforeAnyRequest(t *testing.T) {
	for _, name := range []string{
		"lodash",
		"claude-agent-acp",
		"@agentclientprotocol/other",
		"@agentclientprotocol/claude-agent-acp/extra",
		"",
	} {
		f := newRegistryFake(t, http.StatusOK, `{}`)
		r := NewNPM(f.Client(), f.URL, nil, nil)
		if _, err := r.Latest(context.Background(), name); err == nil {
			t.Fatalf("%q was accepted", name)
		}
		if f.hits.Load() != 0 {
			t.Fatalf("%q produced %d requests", name, f.hits.Load())
		}
	}
}

func TestLatestRejectsBadDocuments(t *testing.T) {
	const name = "@agentclientprotocol/claude-agent-acp"
	for _, tc := range []struct {
		label string
		body  string
	}{
		{"missing name", `{"version":"1.2.3"}`},
		{"different name", `{"name":"@agentclientprotocol/codex-acp","version":"1.2.3"}`},
		{"missing version", `{"name":"` + name + `"}`},
		{"not semver", `{"name":"` + name + `","version":"latest"}`},
		{"partial semver", `{"name":"` + name + `","version":"1.2"}`},
		{"v-prefixed", `{"name":"` + name + `","version":"v1.2.3"}`},
		{"prerelease", `{"name":"` + name + `","version":"1.2.3-rc.1"}`},
		{"build metadata", `{"name":"` + name + `","version":"1.2.3+build.5"}`},
		{"malformed JSON", `{"name":"` + name + `","version":`},
		{"JSON array", `[{"name":"` + name + `","version":"1.2.3"}]`},
		{"oversized", `{"name":"` + name + `","version":"1.2.3","pad":"` + strings.Repeat("x", maxBody) + `"}`},
	} {
		f := newRegistryFake(t, http.StatusOK, tc.body)
		r := NewNPM(f.Client(), f.URL, nil, nil)
		if got, err := r.Latest(context.Background(), name); err == nil {
			t.Fatalf("%s: version %q was accepted", tc.label, got)
		}
	}
}

func TestLatestRejectsNonOKWithoutLeakingBody(t *testing.T) {
	f := newRegistryFake(t, http.StatusInternalServerError, `{"error":"registry exploded"}`)
	r := NewNPM(f.Client(), f.URL, nil, nil)
	_, err := r.Latest(context.Background(), "@agentclientprotocol/claude-agent-acp")
	if err == nil {
		t.Fatal("a 500 produced a version")
	}
	if strings.Contains(err.Error(), "registry exploded") {
		t.Fatalf("error leaked the response body: %v", err)
	}
}

func TestLatestHonorsContext(t *testing.T) {
	f := newRegistryFake(t, http.StatusOK,
		`{"name":"@agentclientprotocol/claude-agent-acp","version":"1.2.3"}`)
	r := NewNPM(f.Client(), f.URL, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Latest(ctx, "@agentclientprotocol/claude-agent-acp"); err == nil {
		t.Fatal("a canceled context still produced a version")
	}
	if f.hits.Load() != 0 {
		t.Fatal("a canceled context still hit the registry")
	}
}

// installFixture gives Install a real npm executable to resolve: one in
// the prefix's bin, one on the "login PATH" dir, both empty scripts —
// the run func is faked, so nothing executes.
type installFixture struct {
	prefix string
	login  string
	ran    bool
	env    []string
	dir    string
	name   string
	args   []string
	runErr error
	stderr []byte
}

func newInstallFixture(t *testing.T) *installFixture {
	t.Helper()
	f := &installFixture{}
	f.prefix = t.TempDir()
	f.login = t.TempDir()
	for _, dir := range []string{f.prefix + "/bin", f.login} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		npm := dir + "/npm"
		if err := os.WriteFile(npm, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *installFixture) run(_ context.Context, env []string, dir, name string, args ...string) ([]byte, []byte, error) {
	f.ran = true
	f.env = env
	f.dir = dir
	f.name = name
	f.args = append([]string(nil), args...)
	return nil, f.stderr, f.runErr
}

func (f *installFixture) adapter() *NPM {
	return NewNPM(nil, "", f.run, func() string { return f.login })
}

func TestInstallRunsNPMWithExactArguments(t *testing.T) {
	f := newInstallFixture(t)
	err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/claude-agent-acp", "1.4.2")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !f.ran {
		t.Fatal("npm was never run")
	}
	wantArgs := []string{"install", "-g", "--prefix", f.prefix,
		"--no-audit", "--no-fund", "--loglevel=error",
		"@agentclientprotocol/claude-agent-acp@1.4.2"}
	if strings.Join(f.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("args = %q, want %q", f.args, wantArgs)
	}
	wantPath := f.prefix + "/bin" + string(os.PathListSeparator) + f.login
	if len(f.env) != 1 || f.env[0] != "PATH="+wantPath {
		t.Fatalf("env = %q, want PATH=%q", f.env, wantPath)
	}
	if f.dir != f.prefix {
		t.Fatalf("dir = %q, want the prefix", f.dir)
	}
	if want := f.prefix + "/bin/npm"; f.name != want {
		t.Fatalf("npm resolved to %q, want %q", f.name, want)
	}
}

// npm next to the installation wins over the login PATH.
func TestInstallPrefersPrefixNPM(t *testing.T) {
	f := newInstallFixture(t)
	// Remove the prefix npm; only the login PATH has one.
	if err := os.Remove(f.prefix + "/bin/npm"); err != nil {
		t.Fatal(err)
	}
	if err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/codex-acp", "2.0.0"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if want := f.login + "/npm"; f.name != want {
		t.Fatalf("npm resolved to %q, want %q", f.name, want)
	}
}

func TestInstallRefusesBeforeRunning(t *testing.T) {
	f := newInstallFixture(t)
	for _, tc := range []struct {
		name    string
		pkg     string
		version string
	}{
		{"foreign package", "left-pad", "1.0.0"},
		{"unscoped name", "claude-agent-acp", "1.0.0"},
		{"range", "@agentclientprotocol/claude-agent-acp", "^1.0.0"},
		{"tag", "@agentclientprotocol/claude-agent-acp", "latest"},
		{"prerelease", "@agentclientprotocol/claude-agent-acp", "1.0.0-beta.1"},
		{"partial version", "@agentclientprotocol/claude-agent-acp", "1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.ran = false
			err := f.adapter().Install(context.Background(), f.prefix, tc.pkg, tc.version)
			if err == nil {
				t.Fatalf("Install(%q, %q) succeeded", tc.pkg, tc.version)
			}
			if f.ran {
				t.Fatal("a refused install still ran npm")
			}
		})
	}
}

func TestInstallNPMNotFound(t *testing.T) {
	f := newInstallFixture(t)
	for _, p := range []string{f.prefix + "/bin/npm", f.login + "/npm"} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/claude-agent-acp", "1.0.0")
	if err == nil || err.Error() != "npm was not found next to this installation or on PATH" {
		t.Fatalf("err = %v", err)
	}
	if f.ran {
		t.Fatal("npm not found but the runner executed")
	}
}

func TestInstallDeadline(t *testing.T) {
	f := newInstallFixture(t)
	f.runErr = context.DeadlineExceeded
	err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/claude-agent-acp", "1.0.0")
	if err == nil || err.Error() != "npm did not finish in time" {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallNPMErrorText(t *testing.T) {
	f := newInstallFixture(t)
	f.runErr = errors.New("exit status 1")
	f.stderr = []byte("npm error code E403\n" +
		"npm error 403 Forbidden - GET https://registry.npmjs.org/x\n" +
		"npm error A complete log of this run can be found in:\n" +
		"some other line\n")
	err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/claude-agent-acp", "1.0.0")
	want := "code E403 403 Forbidden - GET https://registry.npmjs.org/x A complete log of this run can be found in:"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// With no npm error lines the run error's own text is the message.
func TestInstallFallsBackToRunError(t *testing.T) {
	f := newInstallFixture(t)
	f.runErr = errors.New("signal: killed")
	f.stderr = []byte("total noise\n")
	err := f.adapter().Install(context.Background(), f.prefix,
		"@agentclientprotocol/claude-agent-acp", "1.0.0")
	if err == nil || err.Error() != "signal: killed" {
		t.Fatalf("err = %v", err)
	}
}

// A prefix NusaShell may not write to is named plainly, without npm's
// syscall dump.
func TestInstallPermissionDenied(t *testing.T) {
	n := &NPM{run: func(context.Context, []string, string, string, ...string) ([]byte, []byte, error) {
		return nil, []byte("npm error code EACCES\nnpm error syscall rename\nnpm error path /usr/local/lib\n"), errors.New("exit status 243")
	}}
	err := n.runNPM(context.Background(), nil, "/usr/local", "npm")
	if err == nil || err.Error() != "NusaShell has no permission to write to /usr/local" {
		t.Fatalf("err = %v", err)
	}
}

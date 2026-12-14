package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// providerEnv points CONFIG_PATH at a config whose storage.dir is a fresh
// dir on a lease-certified filesystem — the same isolation the other
// store-backed admin tests get from storageTempDir.
func providerEnv(t *testing.T) string {
	t.Helper()
	storageDir := storageTempDir(t)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	raw, err := json.Marshal(map[string]any{
		"storage": map[string]string{"dir": storageDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", cfgPath)
	return storageDir
}

// catalogUpstream serves a mutable /models document — the provider
// catalog the admin Boot's catalog client fetches on every save-time
// import and refresh.
type catalogUpstream struct {
	mu   sync.Mutex
	body string
}

func (c *catalogUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/models" {
		http.NotFound(w, r)
		return
	}
	c.mu.Lock()
	body := c.body
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func (c *catalogUpstream) set(body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.body = body
}

func runProvider(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Provider(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// addCatalogProvider registers gw through the real `provider add` path —
// its save-time import merges the fixture's catalog, so models arrive
// with the metadata the fixture declares.
func addCatalogProvider(t *testing.T, endpoint, models string) {
	t.Helper()
	args := []string{"add", "gw", "--style", "completion", "--endpoint", endpoint}
	if models != "" {
		args = append(args, "--models", models)
	}
	if code, _, errOut := runProvider(t, args...); code != 0 {
		t.Fatalf("provider add: %s", errOut)
	}
}

func runModelSet(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runProvider(t, append([]string{"model", "set"}, args...)...)
}

func TestProviderModelHelpIsIOFree(t *testing.T) {
	// A config LoadBoot cannot read proves the help paths never boot.
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"storage":{"dir":123}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", cfgPath)
	for _, args := range [][]string{
		{"-h"}, {"--help"}, {"help"},
		{"model", "-h"}, {"model", "--help"}, {"model", "help"},
		{"model", "set", "-h"}, {"model", "set", "--help"},
	} {
		code, out, errOut := runProvider(t, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, code, errOut)
		}
		if !strings.Contains(out, "usable-window") {
			t.Fatalf("%v: help lacks the new flags: %q", args, out)
		}
	}
	code, out, _ := runProvider(t, "--help")
	if code != 0 || !strings.Contains(out, "model set <provider-id> <model-id> [flags]") ||
		!strings.Contains(out, "--usable-window <tokens>") || !strings.Contains(out, "--clear-usable-window") {
		t.Fatalf("provider --help: %d %q", code, out)
	}
}

func TestProviderModelSetAndClear(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[
		{"id":"m1","name":"Model One","context_length":4096},
		{"id":"m2","name":"Model Two","context_length":8192}
	]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1,m2")

	// Give the sibling its own usable window first — the target edit must
	// not touch it.
	if code, out, errOut := runModelSet(t, "gw", "m2", "--usable-window=4096"); code != 0 ||
		!strings.Contains(out, "ctx=8192 usable=4096") {
		t.Fatalf("set sibling: %d out %q err %q", code, out, errOut)
	}
	code, out, errOut := runModelSet(t, "gw", "m1", "--usable-window", "2048")
	if code != 0 || !strings.Contains(out, "ctx=4096 usable=2048") {
		t.Fatalf("set: %d out %q err %q", code, out, errOut)
	}
	code, out, errOut = runModelSet(t, "gw", "m1", "--clear-usable-window")
	if code != 0 || !strings.Contains(out, "ctx=4096") || strings.Contains(out, "usable=") {
		t.Fatalf("clear: %d out %q err %q", code, out, errOut)
	}

	// Provider properties and the sibling model survive untouched.
	b, err := LoadBoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	info, err := b.providers.Get(context.Background(), "gw")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "gw" || info.Endpoint != srv.URL || !info.Stream {
		t.Fatalf("provider fields changed: %+v", info)
	}
	byID := map[string]int{}
	usable := map[string]int{}
	for _, m := range info.Models {
		byID[m.ID()] = m.ContextWindow()
		if v, ok := m.UsableContextWindow(); ok {
			usable[m.ID()] = v
		}
	}
	if byID["m1"] != 4096 || byID["m2"] != 8192 {
		t.Fatalf("context windows changed: %v", byID)
	}
	if usable["m2"] != 4096 {
		t.Fatalf("sibling usable window lost: %v", usable)
	}
	if _, present := usable["m1"]; present {
		t.Fatalf("cleared usable window still stored: %v", usable)
	}
}

func TestProviderModelSetRejectsBadWindow(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1")

	for _, v := range []string{"0", "-5", "4097"} {
		code, _, errOut := runModelSet(t, "gw", "m1", "--usable-window", v)
		if code != 1 || !strings.Contains(errOut, "usableContextWindow") {
			t.Fatalf("--usable-window %s: exit %d stderr %q", v, code, errOut)
		}
	}
	// The rejected writes stored nothing.
	code, out, _ := runProvider(t, "show", "gw")
	if code != 0 || strings.Contains(out, "usable=") {
		t.Fatalf("show after refused writes: %d %q", code, out)
	}
}

func TestProviderModelSetUnknownsAndConflicts(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1")

	// Unknown provider and unknown model.
	code, _, errOut := runModelSet(t, "nope", "m1", "--usable-window", "5")
	if code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("unknown provider: %d %q", code, errOut)
	}
	code, _, errOut = runModelSet(t, "gw", "ghost", "--usable-window", "5")
	if code != 1 || !strings.Contains(errOut, `nusashell: provider "gw" has no model "ghost"`) {
		t.Fatalf("unknown model: %d %q", code, errOut)
	}

	// Flag conflicts and missing pieces are usage errors that never write.
	for _, args := range [][]string{
		{"gw", "m1"}, // neither flag
		{"gw", "m1", "--usable-window", "5", "--clear-usable-window"}, // both
		{"gw", "m1", "--clear-usable-window=false"},                   // not a clear
		{"gw", "m1", "extra", "--usable-window", "5"},                 // stray positional
		{"gw", "m1", "--bogus"},                                       // unknown flag
		{"gw"},                                                        // missing model id
		{},                                                            // missing both ids
	} {
		code, _, errOut := runModelSet(t, args...)
		if code != 2 {
			t.Fatalf("%v: want exit 2, got %d (%q)", args, code, errOut)
		}
	}
	if code, _, errOut := runProvider(t, "model"); code != 2 {
		t.Fatalf("provider model: want exit 2, got %d (%q)", code, errOut)
	}
	if code, _, errOut := runProvider(t, "model", "bogus"); code != 2 ||
		!strings.Contains(errOut, "unknown provider model subcommand") {
		t.Fatalf("provider model bogus: %d %q", code, errOut)
	}
	// --clear-usable-window=false pairs with a real set as no clear at all.
	code, out, errOut := runModelSet(t, "gw", "m1", "--usable-window", "2048", "--clear-usable-window=false")
	if code != 0 || !strings.Contains(out, "usable=2048") {
		t.Fatalf("set with =false clear: %d %q %q", code, out, errOut)
	}
	code, _, _ = runModelSet(t, "gw", "m1", "--clear-usable-window")
	if code != 0 {
		t.Fatalf("cleanup clear: %d", code)
	}
	code, out, _ = runProvider(t, "show", "gw")
	if code != 0 || strings.Contains(out, "usable=") {
		t.Fatalf("conflict writes mutated the record: %d %q", code, out)
	}
}

// The usable window is owner knowledge a catalog never advertises: a later
// catalog refresh backfills newly declared metadata and still keeps it.
func TestProviderModelSetSurvivesCatalogRefresh(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "")

	code, out, errOut := runModelSet(t, "gw", "m1", "--usable-window", "2048")
	if code != 0 || !strings.Contains(out, "ctx=4096 usable=2048") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}

	// The catalog grows metadata for the same id; a real application
	// refresh merges it.
	up.set(`{"data":[{"id":"m1","name":"M1 Renamed","context_length":4096,"top_provider":{"max_completion_tokens":1024}}]}`)
	b, err := LoadBoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	outcome, err := b.providers.ImportModels(context.Background(), "gw")
	if err != nil || outcome.CatalogError != "" {
		t.Fatalf("refresh: %v %+v", err, outcome)
	}
	info, err := b.providers.Get(context.Background(), "gw")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 {
		t.Fatalf("models after refresh: %+v", info.Models)
	}
	m := info.Models[0]
	if v, ok := m.UsableContextWindow(); !ok || v != 2048 {
		t.Fatalf("usable window did not survive refresh: %v %v", v, ok)
	}
	if m.Name() != "M1 Renamed" || m.OutputLimit() != 1024 || m.ContextWindow() != 4096 {
		t.Fatalf("catalog metadata not merged: name=%q out=%d ctx=%d",
			m.Name(), m.OutputLimit(), m.ContextWindow())
	}
}

// An api-provenance target the catalog stopped listing is pruned by the
// save-time merge — the command reports the removal and answers the
// unknown-model error instead of printing an obsolete row.
func TestProviderModelSetPrunedByCatalog(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[
		{"id":"m1","context_length":4096},
		{"id":"m2","context_length":8192}
	]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "")

	up.set(`{"data":[{"id":"m1","context_length":4096}]}`)
	code, out, errOut := runModelSet(t, "gw", "m2", "--usable-window", "100")
	if code != 1 {
		t.Fatalf("pruned target: want exit 1, got %d (out %q err %q)", code, out, errOut)
	}
	if !strings.Contains(out, "removed 1 model(s)") || !strings.Contains(out, "m2") {
		t.Fatalf("removal diagnostics missing: %q", out)
	}
	if !strings.Contains(errOut, `nusashell: provider "gw" has no model "m2"`) {
		t.Fatalf("unknown-model wording missing: %q", errOut)
	}
	code, out, _ = runProvider(t, "show", "gw")
	if code != 0 || strings.Contains(out, "m2") {
		t.Fatalf("pruned model still listed: %d %q", code, out)
	}
}

func TestProviderModelSetCorruptProvider(t *testing.T) {
	storageDir := providerEnv(t)
	if err := os.MkdirAll(filepath.Join(storageDir, "providers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "providers", "bad.json"), []byte(`{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runModelSet(t, "bad", "m1", "--usable-window", "5")
	if code != 1 || !strings.Contains(errOut, "is corrupt") {
		t.Fatalf("corrupt provider: %d %q", code, errOut)
	}
}

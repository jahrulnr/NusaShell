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

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// providerEnv points CONFIG_PATH at a config whose storage.dir is a fresh
// dir — the same isolation the other store-backed admin tests get from
// t.TempDir.
func providerEnv(t *testing.T) string {
	t.Helper()
	storageDir := t.TempDir()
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
	hits int
}

func (c *catalogUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/models" {
		http.NotFound(w, r)
		return
	}
	c.mu.Lock()
	c.hits++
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

func (c *catalogUpstream) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits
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

// addEnvKeyProvider registers gw through `provider add` with an env:
// key ref — the catalog import runs only while the variable resolves.
func addEnvKeyProvider(t *testing.T, endpoint, envName string) {
	t.Helper()
	args := []string{"add", "gw", "--style", "completion", "--endpoint", endpoint,
		"--key-env", envName}
	if code, _, errOut := runProvider(t, args...); code != 0 {
		t.Fatalf("provider add: %s", errOut)
	}
}

const catalogSkipLine = "catalog not refreshed: the key env:NUSASHELL_TEST_KEY does not resolve in this shell — run it where it is set, or refresh from the WebUI"

// A provider whose env: key ref does not resolve in this shell is still
// editable: the record commits with the new endpoint, the stored ref
// survives verbatim, the models stay, and the catalog refresh is skipped
// with a notice naming the ref instead of a "corrupt" refusal.
func TestProviderSetWithUnresolvedEnvKey(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	up2 := &catalogUpstream{body: `{"data":[{"id":"other","context_length":1}]}`}
	srv2 := httptest.NewServer(up2)
	defer srv2.Close()

	// The add-time import resolves the key and merges m1; the variable
	// then disappears, as it does in a shell that never sourced it.
	t.Setenv("NUSASHELL_TEST_KEY", "k")
	addEnvKeyProvider(t, srv.URL, "NUSASHELL_TEST_KEY")
	os.Unsetenv("NUSASHELL_TEST_KEY")

	hits := up.count() + up2.count()
	code, out, errOut := runProvider(t, "set", "gw", "--endpoint", srv2.URL)
	if code != 0 || !strings.Contains(out, "updated provider gw") ||
		!strings.Contains(errOut, catalogSkipLine) {
		t.Fatalf("set: %d out %q err %q", code, out, errOut)
	}
	if got := up.count() + up2.count(); got != hits {
		t.Fatalf("catalog fetched during skipped refresh: %d -> %d", hits, got)
	}

	b, err := LoadBoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	info, err := b.providers.Get(context.Background(), "gw")
	if err != nil {
		t.Fatal(err)
	}
	if info.Endpoint != srv2.URL {
		t.Fatalf("endpoint = %q, want %q", info.Endpoint, srv2.URL)
	}
	if info.KeyRef != "env:NUSASHELL_TEST_KEY" {
		t.Fatalf("key ref = %q, want env:NUSASHELL_TEST_KEY", info.KeyRef)
	}
	if !info.Broken || info.Unreadable {
		t.Fatalf("Broken=%v Unreadable=%v, want true/false", info.Broken, info.Unreadable)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "m1" || info.Models[0].ContextWindow() != 4096 {
		t.Fatalf("models not preserved: %+v", info.Models)
	}
}

// The same skip covers a style change: the record commits, the catalog
// stays exactly as stored — no merge, no prune.
func TestProviderSetStyleWithUnresolvedEnvKey(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()

	t.Setenv("NUSASHELL_TEST_KEY", "k")
	addEnvKeyProvider(t, srv.URL, "NUSASHELL_TEST_KEY")
	os.Unsetenv("NUSASHELL_TEST_KEY")

	hits := up.count()
	code, out, errOut := runProvider(t, "set", "gw", "--style", "generatecontent")
	if code != 0 || !strings.Contains(out, "updated provider gw") ||
		!strings.Contains(errOut, catalogSkipLine) {
		t.Fatalf("set: %d out %q err %q", code, out, errOut)
	}
	if up.count() != hits {
		t.Fatalf("catalog fetched during skipped refresh: %d -> %d", hits, up.count())
	}

	b, err := LoadBoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	info, err := b.providers.Get(context.Background(), "gw")
	if err != nil {
		t.Fatal(err)
	}
	if info.Style.String() != "generatecontent" {
		t.Fatalf("style = %q, want generatecontent", info.Style)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "m1" {
		t.Fatalf("models changed without a refresh: %+v", info.Models)
	}
}

// `provider model set` takes the same path — the per-model edit commits
// and the refresh skips with the same notice.
func TestProviderModelSetWithUnresolvedEnvKey(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()

	t.Setenv("NUSASHELL_TEST_KEY", "k")
	addEnvKeyProvider(t, srv.URL, "NUSASHELL_TEST_KEY")
	os.Unsetenv("NUSASHELL_TEST_KEY")

	code, out, errOut := runModelSet(t, "gw", "m1", "--usable-window", "2048")
	if code != 0 || !strings.Contains(out, "usable=2048") ||
		!strings.Contains(errOut, catalogSkipLine) {
		t.Fatalf("model set: %d out %q err %q", code, out, errOut)
	}
}

// A --key-env flag naming a variable this shell does not have skips the
// refresh the same way — the notice names the ref being stored.
func TestProviderSetKeyEnvUnsetFlag(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1")

	code, out, errOut := runProvider(t, "set", "gw", "--key-env", "NUSASHELL_TEST_KEY2")
	want := "catalog not refreshed: the key env:NUSASHELL_TEST_KEY2 does not resolve in this shell — run it where it is set, or refresh from the WebUI"
	if code != 0 || !strings.Contains(out, "updated provider gw") ||
		!strings.Contains(errOut, want) {
		t.Fatalf("set: %d out %q err %q", code, out, errOut)
	}
}

// A resolvable env: ref refreshes the catalog exactly as before — no
// skip notice, the merge runs.
func TestProviderSetRefreshesCatalogWhenKeyResolves(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()

	t.Setenv("NUSASHELL_TEST_KEY", "k")
	addEnvKeyProvider(t, srv.URL, "NUSASHELL_TEST_KEY")

	up.set(`{"data":[{"id":"m1","context_length":4096},{"id":"m2","context_length":8192}]}`)
	hits := up.count()
	code, out, errOut := runProvider(t, "set", "gw", "--name", "renamed")
	if code != 0 || !strings.Contains(out, "updated provider gw") ||
		strings.Contains(errOut, "catalog not refreshed") ||
		!strings.Contains(out, "imported 1 model(s)") {
		t.Fatalf("set: %d out %q err %q", code, out, errOut)
	}
	if up.count() != hits+1 {
		t.Fatalf("catalog fetches = %d, want %d", up.count(), hits+1)
	}
}

// An undecodable record still refuses `provider set` — Unreadable, not
// Broken, is the corrupt check.
func TestProviderSetCorruptProvider(t *testing.T) {
	storageDir := providerEnv(t)
	if err := os.MkdirAll(filepath.Join(storageDir, "providers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "providers", "bad.json"), []byte(`{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runProvider(t, "set", "bad", "--endpoint", "https://example.com/v1")
	if code != 1 || !strings.Contains(errOut, "is corrupt") {
		t.Fatalf("corrupt provider: %d %q", code, errOut)
	}
}

// `provider model set --type` writes the model's type through the same
// upsert as the window flags, and combines with either of them.
func TestProviderModelSetType(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1")

	// --type alone sets the type and leaves the window untouched.
	code, out, errOut := runModelSet(t, "gw", "m1", "--type", "embedding")
	if code != 0 || !strings.Contains(out, "type=embedding") {
		t.Fatalf("type set: %d out %q err %q", code, out, errOut)
	}
	// A window flag alone leaves the type untouched.
	code, out, errOut = runModelSet(t, "gw", "m1", "--usable-window", "2048")
	if code != 0 || !strings.Contains(out, "type=embedding") || !strings.Contains(out, "usable=2048") {
		t.Fatalf("window after type: %d out %q err %q", code, out, errOut)
	}
	// --type combines with a window flag.
	code, out, errOut = runModelSet(t, "gw", "m1", "--type", "rerank", "--usable-window", "1024")
	if code != 0 || !strings.Contains(out, "type=rerank") || !strings.Contains(out, "usable=1024") {
		t.Fatalf("type+window: %d out %q err %q", code, out, errOut)
	}
	// --type combines with clearing the window.
	code, out, errOut = runModelSet(t, "gw", "m1", "--type", "image", "--clear-usable-window")
	if code != 0 || !strings.Contains(out, "type=image") || strings.Contains(out, "usable=") {
		t.Fatalf("type+clear: %d out %q err %q", code, out, errOut)
	}

	b, err := LoadBoot(false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	info, err := b.providers.Get(context.Background(), "gw")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 {
		t.Fatalf("models: %+v", info.Models)
	}
	m := info.Models[0]
	if m.ModelType().String() != "image" {
		t.Fatalf("stored type = %q, want image", m.ModelType())
	}
	if _, ok := m.UsableContextWindow(); ok {
		t.Fatal("cleared usable window still stored")
	}
}

// Bad values and empty requests are usage errors that never write.
func TestProviderModelSetTypeRejects(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "m1")

	code, _, errOut := runModelSet(t, "gw", "m1", "--type", "bogus")
	if code != 2 || !strings.Contains(errOut, `nusashell: unknown model type "bogus"`) {
		t.Fatalf("bad type: %d %q", code, errOut)
	}
	code, _, errOut = runModelSet(t, "gw", "m1")
	if code != 2 || !strings.Contains(errOut, "pass --type, --usable-window, or --clear-usable-window") {
		t.Fatalf("nothing passed: %d %q", code, errOut)
	}
	code, _, errOut = runModelSet(t, "gw", "m1", "--usable-window", "5", "--clear-usable-window")
	if code != 2 || !strings.Contains(errOut, "pass only one of --usable-window and --clear-usable-window") {
		t.Fatalf("both window flags: %d %q", code, errOut)
	}

	code, out, _ := runProvider(t, "show", "gw")
	if code != 0 || strings.Contains(out, "type=") || strings.Contains(out, "usable=") {
		t.Fatalf("refused writes mutated the record: %d %q", code, out)
	}
}

// A type set through the CLI is owner knowledge: a later catalog refresh
// that declares a different kind does not undo it.
func TestProviderModelSetTypeSurvivesCatalogRefresh(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[{"id":"m1","context_length":4096}]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "")

	code, _, errOut := runModelSet(t, "gw", "m1", "--type", "embedding")
	if code != 0 {
		t.Fatalf("type set: %d %q", code, errOut)
	}

	// The catalog now calls the same id a chat model; the owner's type
	// must win the merge.
	up.set(`{"data":[{"id":"m1","name":"M1","context_length":4096,"type":"chat"}]}`)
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
	if got := info.Models[0].ModelType().String(); got != "embedding" {
		t.Fatalf("type after refresh = %q, want embedding", got)
	}
}

// Regression for #478: `provider set --models` replaces the stored id
// set — an id that stays keeps its settings (type and its source, the
// usable window, catalog metadata); a new id starts bare; a dropped id
// loses its record. --model is the same path with one entry.
func TestProviderSetModelsKeepsRetainedSettings(t *testing.T) {
	providerEnv(t)
	up := &catalogUpstream{body: `{"data":[
		{"id":"qwen3.5-4b","name":"Qwen 3.5 4B","context_length":131072},
		{"id":"bge-m3","name":"BGE M3","context_length":8192}
	]}`}
	srv := httptest.NewServer(up)
	defer srv.Close()
	addCatalogProvider(t, srv.URL, "qwen3.5-4b,bge-m3,manual-extra")

	// Owner-side settings a bare-id rebuild would drop.
	if code, _, errOut := runModelSet(t, "gw", "qwen3.5-4b", "--usable-window", "92000"); code != 0 {
		t.Fatalf("usable window seed: %d %q", code, errOut)
	}
	if code, _, errOut := runModelSet(t, "gw", "bge-m3", "--type", "embedding"); code != 0 {
		t.Fatalf("type seed: %d %q", code, errOut)
	}

	// An empty catalog makes the save-time merge skip, so the stored set
	// is exactly what providerWrite submitted — no enrichment muddies it.
	up.set(`{"data":[]}`)

	loadModels := func(t *testing.T) map[string]entity.Model {
		t.Helper()
		b, err := LoadBoot(false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = b.Close() }()
		info, err := b.providers.Get(context.Background(), "gw")
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]entity.Model{}
		for _, m := range info.Models {
			byID[m.ID()] = m
		}
		return byID
	}

	code, out, errOut := runProvider(t, "set", "gw", "--models", "qwen3.5-4b,bge-m3,new-bare")
	if code != 0 || !strings.Contains(out, "updated provider gw") {
		t.Fatalf("set --models: %d out %q err %q", code, out, errOut)
	}
	byID := loadModels(t)
	if len(byID) != 3 {
		t.Fatalf("models after --models: %d entries", len(byID))
	}
	if _, ok := byID["manual-extra"]; ok {
		t.Fatal("dropped id still stored")
	}
	qwen := byID["qwen3.5-4b"]
	if qwen.ContextWindow() != 131072 || qwen.Name() != "Qwen 3.5 4B" {
		t.Fatalf("qwen catalog metadata lost: ctx=%d name=%q", qwen.ContextWindow(), qwen.Name())
	}
	if v, ok := qwen.UsableContextWindow(); !ok || v != 92000 {
		t.Fatalf("qwen usable window = %d/%v, want 92000", v, ok)
	}
	bge := byID["bge-m3"]
	if bge.ModelType() != enum.ModelTypeEmbedding || bge.TypeSource() != enum.TypeSourceOwner {
		t.Fatalf("bge-m3 type = %q/%q, want embedding/owner", bge.ModelType(), bge.TypeSource())
	}
	fresh := byID["new-bare"]
	if fresh.ContextWindow() != 0 || fresh.ModelType() != "" {
		t.Fatalf("new id not bare: ctx=%d type=%q", fresh.ContextWindow(), fresh.ModelType())
	}
	if _, ok := fresh.UsableContextWindow(); ok {
		t.Fatal("new id carries a usable window")
	}

	// --model is the same path with a single entry.
	code, out, errOut = runProvider(t, "set", "gw", "--model", "qwen3.5-4b")
	if code != 0 || !strings.Contains(out, "updated provider gw") {
		t.Fatalf("set --model: %d out %q err %q", code, out, errOut)
	}
	byID = loadModels(t)
	if len(byID) != 1 {
		t.Fatalf("models after --model: %d entries", len(byID))
	}
	qwen = byID["qwen3.5-4b"]
	if qwen.ContextWindow() != 131072 {
		t.Fatalf("alias lost context window: %d", qwen.ContextWindow())
	}
	if v, ok := qwen.UsableContextWindow(); !ok || v != 92000 {
		t.Fatalf("alias lost usable window: %d/%v", v, ok)
	}
}

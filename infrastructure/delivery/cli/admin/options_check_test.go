package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// optionsFakeServer is the running-server contract the shared options helper
// reads: agent session options and provider media capabilities, after the
// same auth status probe every server-backed CLI performs.
type optionsFakeServer struct {
	mu sync.Mutex

	agentStatus string
	agentBody   string
	mediaStatus string
	mediaBody   string
	hits        []string
	queries     []url.Values
}

func newOptionsFakeServer() *optionsFakeServer {
	agent := map[string]any{
		"data": []map[string]any{
			{"id": "mode", "name": "Mode", "type": "select", "choices": []map[string]string{{"value": "plan"}, {"value": "build"}}},
			{"id": "fast", "name": "Fast", "type": "boolean"},
			{"id": "note", "name": "Note", "type": "text"},
		},
		"status": "ready",
		"source": "session",
	}
	media := map[string]any{
		"media":      "image",
		"status":     "ready",
		"aggregated": false,
		"endpoint":   "",
		"endpoints":  []any{},
		"options": []map[string]any{
			{"key": "aspect_ratio", "type": "enum", "values": []string{"1:1", "16:9"}},
			{"key": "size", "type": "enum", "values": []string{"1K", "2K"}},
		},
		"providerOptions": []any{},
		"unavailable":     []any{},
		"fetchedAt":       "2026-01-01T00:00:00Z",
	}
	agentRaw, _ := json.Marshal(agent)
	mediaRaw, _ := json.Marshal(media)
	return &optionsFakeServer{agentStatus: "ready", agentBody: string(agentRaw), mediaStatus: "ready", mediaBody: string(mediaRaw)}
}

func (f *optionsFakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	f.mu.Lock()
	f.hits = append(f.hits, r.URL.Path)
	f.queries = append(f.queries, r.URL.Query())
	f.mu.Unlock()
	switch r.URL.Path {
	case "/api/agents/claude/options":
		if f.agentStatus != "ready" {
			w.WriteHeader(503)
			w.Write([]byte(`{"detail":"agent could not be asked"}`))
			return
		}
		w.Write([]byte(f.agentBody))
	case "/api/providers/gw/media-capabilities":
		if f.mediaStatus != "ready" {
			w.WriteHeader(502)
			w.Write([]byte(`{"detail":"provider capabilities unavailable"}`))
			return
		}
		w.Write([]byte(f.mediaBody))
	default:
		w.WriteHeader(404)
		w.Write([]byte(`{"detail":"not found"}`))
	}
}

func (f *optionsFakeServer) seen() ([]string, []url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...), append([]url.Values(nil), f.queries...)
}

func runOptionsCheck(f *httptest.Server, require bool, targets ...optionsTarget) (bool, string) {
	var errb bytes.Buffer
	ok := optionsCheck(&errb, strings.TrimPrefix(f.URL, "http://"), require, targets...)
	return ok, errb.String()
}

func TestOptionsCheckAgentSuccessWarningAndStrict(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, false, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if !ok || errOut != "agent claude options ok · live · 3 declared · 1 applied\n" {
		t.Fatalf("valid pick: ok=%v stderr=%q", ok, errOut)
	}

	ok, errOut = runOptionsCheck(srv, false, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "weird"}}))
	if !ok || !strings.Contains(errOut, "agent claude options warning · live · 3 declared · 0 applied · mode=weird must be one of plan, build") {
		t.Fatalf("invalid enum default: ok=%v stderr=%q", ok, errOut)
	}

	ok, errOut = runOptionsCheck(srv, true, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "weird"}}))
	if ok || !strings.Contains(errOut, "nusashell: agent claude options refused · live · 3 declared · 0 applied · mode=weird must be one of plan, build — write refused by --require-options") {
		t.Fatalf("invalid enum strict: ok=%v stderr=%q", ok, errOut)
	}

	ok, errOut = runOptionsCheck(srv, true, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "note", Value: "any free-form value"}}))
	if !ok || strings.Contains(errOut, "warning") || strings.Contains(errOut, "refused") {
		t.Fatalf("free-form declared option strict: ok=%v stderr=%q", ok, errOut)
	}

	ok, errOut = runOptionsCheck(srv, true, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "theme", Value: "dark"}}))
	if !ok || !strings.Contains(errOut, "theme=dark is not declared") || strings.Contains(errOut, "write refused") {
		t.Fatalf("undeclared free agent option strict: ok=%v stderr=%q", ok, errOut)
	}
}

func TestOptionsCheckReusesOneAgentAnswerWithinAWrite(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, true,
		agentOptionsTarget("lead agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}),
		agentOptionsTarget("sidekick agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "build"}}),
	)
	if !ok || strings.Contains(errOut, "stored") || strings.Count(errOut, "options ok · live") != 2 {
		t.Fatalf("same-agent sides: ok=%v stderr=%q", ok, errOut)
	}
	hits, _ := f.seen()
	if len(hits) != 1 {
		t.Fatalf("same agent was asked %d times, want 1 cached answer", len(hits))
	}
}

func TestOptionsCheckAsksEachModelSeparately(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, true,
		agentOptionsTarget("lead agent claude", "claude", "opus", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}),
		agentOptionsTarget("sidekick agent claude", "claude", "composer", valueobject.ConfigSelections{{ID: "mode", Value: "build"}}),
	)
	if !ok || strings.Count(errOut, "options ok · live") != 2 {
		t.Fatalf("different models: ok=%v stderr=%q", ok, errOut)
	}
	hits, queries := f.seen()
	if len(hits) != 2 {
		t.Fatalf("same agent different models asked %d times, want 2", len(hits))
	}
	got := []string{queries[0].Get("modelId"), queries[1].Get("modelId")}
	if got[0] != "opus" || got[1] != "composer" {
		t.Fatalf("modelId queries = %v, want opus then composer", got)
	}
}

func TestOptionsCheckReportsStoredAsNotValidatedLive(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	f.agentBody = strings.Replace(f.agentBody, `"source":"session"`, `"source":"catalog"`, 1)
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, false, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if !ok || !strings.Contains(errOut, "agent claude options warning · stored · 3 declared · 1 applied · not validated live") {
		t.Fatalf("stored default: ok=%v stderr=%q", ok, errOut)
	}

	ok, errOut = runOptionsCheck(srv, true, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if ok || !strings.Contains(errOut, "write refused by --require-options") {
		t.Fatalf("stored strict: ok=%v stderr=%q", ok, errOut)
	}
}

func TestOptionsCheckProviderCapabilitiesShareTheSameReportShape(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, false, mediaOptionsTarget("provider gw/m1", "gw", "m1", "openai", map[string]any{"aspect_ratio": "9:9"}))
	if !ok || !strings.Contains(errOut, "provider gw/m1 options warning · live · 2 declared · 0 applied · aspect_ratio=9:9 must be one of 1:1, 16:9") {
		t.Fatalf("media invalid enum: ok=%v stderr=%q", ok, errOut)
	}
	hits, queries := f.seen()
	if len(hits) != 1 || hits[0] != "/api/providers/gw/media-capabilities" {
		t.Fatalf("hits = %v", hits)
	}
	q := queries[0]
	if q.Get("model") != "m1" || q.Get("endpoint") != "openai" || q.Get("refresh") != "true" {
		t.Fatalf("capabilities query = %v", q)
	}
}

func TestOptionsCheckProviderUnavailableReasonReachesWarning(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	f.mediaBody = strings.Replace(f.mediaBody, `"unavailable":[]`, `"unavailable":[{"key":"quality","reason":"endpoint cannot pin quality"}]`, 1)
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, false, mediaOptionsTarget("provider gw/m1", "gw", "m1", "openai", map[string]any{"quality": "high"}))
	if !ok || !strings.Contains(errOut, "quality=high endpoint cannot pin quality") {
		t.Fatalf("media unavailable reason: ok=%v stderr=%q", ok, errOut)
	}
}

func TestOptionsCheckAgentEndpointFailureIsSkipped(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	f := newOptionsFakeServer()
	f.agentStatus = "unavailable"
	srv := httptest.NewServer(f)
	defer srv.Close()

	ok, errOut := runOptionsCheck(srv, false, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if !ok || !strings.Contains(errOut, "agent claude options skipped(agent options unavailable: agent could not be asked) · not validated") || strings.Contains(errOut, "must be one of") {
		t.Fatalf("endpoint failure skipped: ok=%v stderr=%q", ok, errOut)
	}
}

func TestOptionsCheckServerFailureIsSkippedNotInvalid(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/config.json")
	var errb bytes.Buffer
	ok := optionsCheck(&errb, "127.0.0.1:1", false, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if !ok || !strings.Contains(errb.String(), "agent claude options skipped(no server at 127.0.0.1:1) · not validated") || strings.Contains(errb.String(), "not declared") {
		t.Fatalf("no server default: ok=%v stderr=%q", ok, errb.String())
	}

	errb.Reset()
	ok = optionsCheck(&errb, "127.0.0.1:1", true, agentOptionsTarget("agent claude", "claude", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}))
	if ok || !strings.Contains(errb.String(), "write refused by --require-options") {
		t.Fatalf("no server strict: ok=%v stderr=%q", ok, errb.String())
	}
}

func optionsLineShape(line, subject string) string {
	return strings.TrimPrefix(strings.TrimSpace(line), subject+" options ")
}

func TestPersonaAndFusionUseTheSameOptionsCheckShape(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "persona-options-cli-")
	pCode, pOut, pErr := runPersona("create", "--name", "Opts", "--agent", "claude", "--agent-option", "mode=weird", "--addr", addr)
	if pCode != 0 || !strings.HasPrefix(pOut, "persona persona_") {
		t.Fatalf("persona create: code=%d stdout=%q stderr=%q", pCode, pOut, pErr)
	}

	storeSandbox(t, "fusion-options-cli-")
	fCode, fOut, fErr := runFusion("create", "--name", "Opts", "--lead-agent", "claude", "--lead-option", "mode=weird",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--addr", addr)
	if fCode != 0 || !strings.HasPrefix(fOut, "fusion fusion_") {
		t.Fatalf("fusion create: code=%d stdout=%q stderr=%q", fCode, fOut, fErr)
	}

	pLine := strings.TrimSpace(pErr)
	fLine := strings.TrimSpace(fErr)
	if !strings.HasPrefix(pLine, "agent claude options warning · ") || !strings.HasPrefix(fLine, "lead agent claude options warning · ") {
		t.Fatalf("warning lines:\npersona %q\nfusion  %q", pLine, fLine)
	}
	if optionsLineShape(pLine, "agent claude") != optionsLineShape(fLine, "lead agent claude") {
		t.Fatalf("same failure rendered different shapes:\npersona %q\nfusion  %q", pLine, fLine)
	}
	for _, line := range []string{pLine, fLine} {
		if !strings.Contains(line, "mode=weird must be one of plan, build") {
			t.Fatalf("warning does not name id, value, and offered values: %q", line)
		}
	}
}

func TestPersonaOptionsCheckUnknownStrictNoServerAndBypass(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "persona-options-cli-")
	code, _, errOut := runPersona("create", "--name", "Unknown", "--agent", "claude", "--agent-option", "theme=dark", "--addr", addr)
	if code != 0 || !strings.Contains(errOut, "theme=dark is not declared") {
		t.Fatalf("unknown default: code=%d stderr=%q", code, errOut)
	}

	storeSandbox(t, "persona-options-cli-")
	code, _, errOut = runPersona("create", "--name", "Strict", "--agent", "claude", "--agent-option", "mode=weird", "--addr", addr, "--require-options")
	if code != 1 || !strings.Contains(errOut, "write refused by --require-options") {
		t.Fatalf("invalid strict: code=%d stderr=%q", code, errOut)
	}
	for _, got := range listPersonas(t) {
		if !got.Builtin {
			t.Fatalf("strict refusal stored %+v", got)
		}
	}

	storeSandbox(t, "persona-options-cli-")
	code, _, errOut = runPersona("create", "--name", "FreeStrict", "--agent", "claude", "--agent-option", "theme=dark", "--addr", addr, "--require-options")
	if code != 0 || !strings.Contains(errOut, "theme=dark is not declared") || strings.Contains(errOut, "write refused") {
		t.Fatalf("undeclared free strict: code=%d stderr=%q", code, errOut)
	}

	storeSandbox(t, "persona-options-cli-")
	code, _, errOut = runPersona("create", "--name", "Offline", "--agent", "claude", "--agent-option", "mode=plan", "--addr", "127.0.0.1:1")
	if code != 0 || !strings.Contains(errOut, "skipped(no server at 127.0.0.1:1)") {
		t.Fatalf("no server default: code=%d stderr=%q", code, errOut)
	}

	storeSandbox(t, "persona-options-cli-")
	code, _, errOut = runPersona("create", "--name", "OfflineStrict", "--agent", "claude", "--agent-option", "mode=plan", "--addr", "127.0.0.1:1", "--require-options")
	if code != 1 || !strings.Contains(errOut, "skipped(no server at 127.0.0.1:1)") {
		t.Fatalf("no server strict: code=%d stderr=%q", code, errOut)
	}
	for _, got := range listPersonas(t) {
		if !got.Builtin {
			t.Fatalf("strict offline refusal stored %+v", got)
		}
	}

	storeSandbox(t, "persona-options-cli-")
	before, _ := f.seen()
	code, _, errOut = runPersona("create", "--name", "Bypass", "--agent", "claude", "--agent-option", "theme=dark", "--addr", addr, "--no-options-check")
	after, _ := f.seen()
	if code != 0 || errOut != "" || len(after) != len(before) {
		t.Fatalf("bypass: code=%d stderr=%q hits before=%d after=%d", code, errOut, len(before), len(after))
	}

	code, _, errOut = runPersona("create", "--name", "Conflict", "--agent", "claude", "--agent-option", "mode=plan", "--require-options", "--no-options-check")
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("conflicting control flags: code=%d stderr=%q", code, errOut)
	}

}

func TestAgentWithoutPicksDoesNotTouchTheServer(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "persona-options-cli-")
	before, _ := f.seen()
	code, _, errOut := runPersona("create", "--name", "NoPicks", "--agent", "claude", "--addr", addr, "--require-options")
	after, _ := f.seen()
	if code != 0 || errOut != "" || len(after) != len(before) {
		t.Fatalf("agent without picks: code=%d stderr=%q hits before=%d after=%d", code, errOut, len(before), len(after))
	}
}

func TestFusionStrictRefusalStoresNothing(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "fusion-options-cli-")
	code, _, errOut := runFusion("create", "--name", "Strict", "--lead-agent", "claude", "--lead-option", "fast=maybe",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--addr", addr, "--require-options")
	if code != 1 || !strings.Contains(errOut, "fast=maybe must be true or false") {
		t.Fatalf("strict refusal: code=%d stderr=%q", code, errOut)
	}
	if got := listFusions(t); len(got) != 0 {
		t.Fatalf("strict refusal stored %+v", got)
	}
}

func TestEditWithoutOptionFlagsDoesNotRevalidateStoredPicks(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "persona-options-cli-")
	created := createPersona(t, "--name", "EditScope", "--agent", "claude", "--agent-option", "theme=dark", "--no-options-check")
	before, _ := f.seen()
	code, _, errOut := runPersona("edit", created.ID, "--description", "unchanged options are not input", "--addr", addr, "--require-options")
	after, _ := f.seen()
	if code != 0 || errOut != "" || len(after) != len(before) {
		t.Fatalf("description-only edit: code=%d stderr=%q hits before=%d after=%d", code, errOut, len(before), len(after))
	}

	code, _, errOut = runPersona("edit", created.ID, "--agent-option", "mode=weird", "--addr", addr, "--require-options")
	if code != 1 || !strings.Contains(errOut, "mode=weird must be one of plan, build") {
		t.Fatalf("option edit strict: code=%d stderr=%q", code, errOut)
	}
}

// A bracketed agent model id carries no session picks — the runtime resolves
// split and member ids itself (#285 design B) — so persona and fusion writes
// validate only the explicit option list.
func TestBracketedModelIDsCarryNoSessionPicks(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "persona-options-cli-")
	// A bracketed model id carries no session picks — the runtime resolves
	// split and member ids itself (#285 design B) — so the write validates
	// only explicit options and a bracket id alone checks nothing. The
	// create-time catalog gate still applies: the id must be one the agent
	// offers, here a member of the opus group.
	seedAgentCatalog(t, "claude", drepo.AgentCatalog{
		ModelsReported: true,
		Models: []dservice.AgentModel{{ID: "opus", Name: "opus", Members: []dservice.AgentModelMember{
			{ID: "opus[fast=maybe]"},
		}}},
	})
	code, _, errOut := runPersona("create", "--name", "CompositeStored", "--agent", "claude", "--model", "opus[fast=maybe]", "--addr", addr, "--require-options")
	if code != 0 || strings.Contains(errOut, "options") {
		t.Fatalf("persona bracketed model stores verbatim: code=%d stderr=%q", code, errOut)
	}

	storeSandbox(t, "fusion-options-cli-")
	code, _, errOut = runFusion("create", "--name", "CompositeOverride", "--lead-agent", "claude", "--lead-model", "opus[fast=maybe]", "--lead-option", "fast=false",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--addr", addr, "--require-options")
	if code != 0 || strings.Contains(errOut, "fast=maybe") || !strings.Contains(errOut, "options ok · live") {
		t.Fatalf("fusion explicit option overrides composite pick: code=%d stderr=%q", code, errOut)
	}
}

func TestFusionEditWithoutOptionFlagsDoesNotRevalidateStoredPicks(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "fusion-options-cli-")
	created := createFusion(t, "--name", "FusionEditScope", "--lead-provider", "gw", "--lead-model", "m1",
		"--sidekick-agent", "claude", "--sidekick-option", "theme=dark", "--no-options-check")
	before, _ := f.seen()
	code, _, errOut := runFusion("edit", created.ID, "--description", "unchanged sidekick options are not input", "--addr", addr, "--require-options")
	after, _ := f.seen()
	if code != 0 || errOut != "" || len(after) != len(before) {
		t.Fatalf("description-only fusion edit: code=%d stderr=%q hits before=%d after=%d", code, errOut, len(before), len(after))
	}

	code, _, errOut = runFusion("edit", created.ID, "--sidekick-option", "mode=weird", "--addr", addr, "--require-options")
	if code != 1 || !strings.Contains(errOut, "sidekick agent claude options refused") || !strings.Contains(errOut, "mode=weird must be one of plan, build") {
		t.Fatalf("fusion option edit strict: code=%d stderr=%q", code, errOut)
	}

	code, _, errOut = runFusion("create", "--name", "FusionControlConflict", "--lead-agent", "claude", "--lead-option", "mode=plan",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--require-options", "--no-options-check")
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("fusion conflicting control flags: code=%d stderr=%q", code, errOut)
	}
}

func TestFusionSameAgentSidesShareOneLiveAnswer(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "fusion-options-cli-")
	code, out, errOut := runFusion("create", "--name", "SameAgentStrict", "--lead-agent", "claude", "--lead-option", "mode=plan",
		"--sidekick-agent", "claude", "--sidekick-option", "mode=build", "--addr", addr, "--require-options")
	if code != 0 || !strings.HasPrefix(out, "fusion fusion_") || strings.Count(errOut, "options ok · live") != 2 {
		t.Fatalf("same-agent strict create: code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	hits, _ := f.seen()
	if len(hits) != 1 {
		t.Fatalf("same agent was asked %d times, want one shared answer", len(hits))
	}
}

func TestFusionSidekickOptionTargetIsLabeledAndChecked(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "fusion-options-cli-")
	code, _, errOut := runFusion("create", "--name", "SidekickOpts", "--lead-provider", "gw", "--lead-model", "m1",
		"--sidekick-agent", "claude", "--sidekick-option", "mode=weird", "--addr", addr)
	if code != 0 || !strings.Contains(errOut, "sidekick agent claude options warning · live · 3 declared · 0 applied · mode=weird") {
		t.Fatalf("sidekick warning: code=%d stderr=%q", code, errOut)
	}
}

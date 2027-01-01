package appprovider

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

func newApp(t *testing.T) (*ProviderApp, drepo.SecretStore, string) {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	dir := t.TempDir()
	repo := repoprovider.NewProviderRepository(dir, secrets)
	return New(repo, secrets, nil, nil, nil, nil, nil), secrets, dir
}

func TestUpsertGetRoundtrip(t *testing.T) {
	app, secrets, dir := newApp(t)
	off := false
	maxOut := 4096
	media, err := valueobject.NewMediaOptions("openai", nil, map[string]map[string]any{"openai": {"moderation": "low"}})
	if err != nil {
		t.Fatal(err)
	}
	in := ProviderInput{
		ID:       "openrouter",
		Name:     "OpenRouter",
		Style:    enum.StyleCompletion,
		Endpoint: "https://openrouter.ai/api",
		ApiKey:   new("sk-or-literal"),
		Stream:   &off,
		Models: []ModelInput{{
			ID:              "claude-opus-4",
			MaxOutputTokens: &maxOut,
			Effort:          enum.EffortHigh,
			ModelType:       enum.ModelTypeText,
			Style:           enum.StyleMessages,
			ContextWindow:   200_000,
			InputModalities: []enum.Modality{enum.ModalityText, enum.ModalityImage},
			Pricing:         &valueobject.Pricing{},
			MediaOptions:    media,
		}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	// The literal vaulted under the canonical name; the record carries
	// only its "secret:" reference.
	got, err := secrets.Get(t.Context(), "provider/openrouter/api_key")
	if err != nil || got != "sk-or-literal" {
		t.Fatalf("vault = %q, %v", got, err)
	}
	raw, _ := os.ReadFile(dir + "/openrouter.json")
	if strings.Contains(string(raw), "sk-or-literal") ||
		!strings.Contains(string(raw), "secret:provider/openrouter/api_key") {
		t.Fatalf("record must carry the key name only, got: %s", raw)
	}

	info, err := app.Get(t.Context(), "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if info.Endpoint != in.Endpoint || info.Style != enum.StyleCompletion ||
		info.KeyRef != "secret:provider/openrouter/api_key" || info.Stream {
		t.Fatalf("info mismatch: %+v", info)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "claude-opus-4" {
		t.Fatalf("models mismatch: %+v", info.Models)
	}
	m := info.Models[0]
	if m.Effort() != enum.EffortHigh || m.ModelType() != enum.ModelTypeText ||
		m.Style() != enum.StyleMessages ||
		m.ContextWindow() != 200_000 || !m.AcceptsInput(enum.ModalityImage) ||
		m.MaxOutputTokens() == nil || *m.MaxOutputTokens() != 4096 {
		t.Fatalf("model fields mismatch: %+v", m)
	}
	// The read-modify-write codec must carry the pin — a projection-based
	// rewrite (rename, key rotate) must never silently drop it.
	if got := InputFromInfo(info).Models[0].Style; got != enum.StyleMessages {
		t.Fatalf("InputFromInfo dropped the style pin: %q", got)
	}
	if got := InputFromInfo(info).Models[0].MediaOptions; !reflect.DeepEqual(got, media) {
		t.Fatalf("InputFromInfo dropped the media options: %#v", got)
	}
}

// The declared aggregator is part of the document: it reads back, the
// projection codec carries it, a rewrite without it clears it, and a
// value outside the set is a 400 before anything is stored.
func TestUpsertAggregator(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{ID: "omni", Style: enum.StyleCompletion, Endpoint: "http://localhost:20128/v1", Aggregator: enum.AggregatorOmniRoute}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "omni")
	if err != nil || info.Aggregator != enum.AggregatorOmniRoute {
		t.Fatalf("aggregator %q %v", info.Aggregator, err)
	}
	if got := InputFromInfo(info).Aggregator; got != enum.AggregatorOmniRoute {
		t.Fatalf("InputFromInfo dropped the aggregator: %q", got)
	}
	in.Aggregator = enum.AggregatorNone
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if info, _ := app.Get(t.Context(), "omni"); info.Aggregator != enum.AggregatorNone {
		t.Fatalf("a document without the aggregator kept %q", info.Aggregator)
	}
	in.Aggregator = "litellm"
	if _, err := app.Upsert(t.Context(), in); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown aggregator: %v", err)
	}
}

// ApiKey nil keeps the stored credential — and keeps it as the stored
// ref, so an env: indirection survives an unrelated rename instead of
// being pinned to the value it resolved to that day.
func TestUpsertKeepKeyPreservesEnvRef(t *testing.T) {
	app, _, _ := newApp(t)
	t.Setenv("TEST_GW_KEY", "sk-from-env")
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleMessages,
		Endpoint: "https://x", ApiKey: new("env:TEST_GW_KEY"),
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	in.ApiKey = nil // keep — rename only
	in.Name = "renamed"
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if info.KeyRef != "env:TEST_GW_KEY" {
		t.Fatalf("keep flattened env ref to %q", info.KeyRef)
	}
	if info.Name != "renamed" {
		t.Fatal("rename lost")
	}
}

// Rotation writes the new literal into the same vault entry; a pointer
// to "" deletes the vault value along with the record's ref.
func TestUpsertRotateAndClearKey(t *testing.T) {
	app, secrets, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleMessages,
		Endpoint: "https://x", ApiKey: new("sk-v1"),
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	in.ApiKey = new("sk-v2")
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if got, _ := secrets.Get(t.Context(), "provider/g/api_key"); got != "sk-v2" {
		t.Fatalf("rotated vault = %q", got)
	}
	info, _ := app.Get(t.Context(), "g")
	if info.KeyRef != "secret:provider/g/api_key" {
		t.Fatalf("rotated key ref = %q", info.KeyRef)
	}

	in.ApiKey = new("")
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(t.Context(), "g")
	if info.KeyRef != "" {
		t.Fatalf("cleared key still has ref %q", info.KeyRef)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/api_key"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("cleared key still in vault")
	}
}

func TestUpsertValidation(t *testing.T) {
	app, _, _ := newApp(t)
	base := ProviderInput{ID: "g", Name: "n", Endpoint: "https://x"}

	bad := base
	bad.Style = enum.Style("bogus")
	if _, err := app.Upsert(t.Context(), bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad style → %v, want 400", err)
	}

	bad = base
	bad.Style = enum.StyleMessages
	bad.Endpoint = ""
	if _, err := app.Upsert(t.Context(), bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("missing endpoint → %v, want 400", err)
	}

	bad = base
	bad.Style = enum.StyleMessages
	bad.Models = []ModelInput{{ID: "a"}, {ID: "a"}}
	if _, err := app.Upsert(t.Context(), bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("dup model ids → %v, want 400", err)
	}

	bad = base
	bad.Style = enum.StyleMessages
	bad.Models = []ModelInput{{ID: "a", InputModalities: []enum.Modality{enum.Modality("bogus")}}}
	if _, err := app.Upsert(t.Context(), bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad modality → %v, want 400", err)
	}

	bad = base
	bad.Style = enum.StyleMessages
	bad.Models = []ModelInput{{ID: "a", Style: enum.Style("bogus")}}
	if _, err := app.Upsert(t.Context(), bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad model style → %v, want 400", err)
	}
}

func TestList(t *testing.T) {
	app, _, _ := newApp(t)
	for _, id := range []string{"b", "a"} {
		in := ProviderInput{ID: id, Name: "n", Style: enum.StyleMessages, Endpoint: "https://x"}
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	list, err := app.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "a" || list[1].ID != "b" {
		t.Fatalf("List = %+v", list)
	}
}

// The service label is the aggregate's endpoint classification carried
// into the read projection: the two OpenAI surfaces label distinctly,
// every other endpoint projects the empty string.
func TestServiceLabelProjection(t *testing.T) {
	app, _, _ := newApp(t)
	for id, endpoint := range map[string]string{
		"cg":   "https://chatgpt.com/backend-api/codex",
		"oai":  "https://api.openai.com/v1",
		"or":   "https://openrouter.ai/api/v1",
		"fake": "https://chatgpt.com.evil.test/v1",
	} {
		in := ProviderInput{ID: id, Name: "n", Style: enum.StyleCompletion, Endpoint: endpoint}
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{
		"cg":   "ChatGPT plan",
		"oai":  "OpenAI API",
		"or":   "",
		"fake": "",
	} {
		info, err := app.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if info.ServiceLabel != want {
			t.Fatalf("%s ServiceLabel = %q, want %q", id, info.ServiceLabel, want)
		}
	}
}

// A literal sitting in the record (hand-edited file) is key material —
// it must not cross the projection. KeyRef collapses to "" while KeySet
// still reports the credential exists.
func TestGetSanitizesStoredLiteral(t *testing.T) {
	app, _, dir := newApp(t)
	raw := `{"id":"lit","style":"messages","endpoint":"https://x","apiKey":"sk-plain-in-file"}`
	if err := os.WriteFile(dir+"/lit.json", []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "lit")
	if err != nil {
		t.Fatal(err)
	}
	if info.KeyRef != "" || !info.KeySet || info.Broken {
		t.Fatalf("stored literal must show KeySet only: %+v", info)
	}
}

// Switching an auto-vaulted key to an env: ref must drop the canonical
// vault entry — the rotated-away material can't linger in the store.
func TestTransitionToEnvCleansVault(t *testing.T) {
	app, secrets, _ := newApp(t)
	t.Setenv("TEST_GW_ENV", "sk-env")
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleMessages,
		Endpoint: "https://x", ApiKey: new("sk-v1"),
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	in.ApiKey = new("env:TEST_GW_ENV")
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/api_key"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("transition to env: left vault entry behind")
	}
	info, _ := app.Get(t.Context(), "g")
	if info.KeyRef != "env:TEST_GW_ENV" || info.Broken {
		t.Fatalf("info after transition: %+v", info)
	}
}

// A "secret:<key>" value is a caller-managed indirection — stored
// verbatim, no canonical vault write — and Broken reflects whether it
// resolves, so an unset env var or missing secret shows instead of
// hiding the record.
func TestSecretRefPassthroughAndBroken(t *testing.T) {
	app, secrets, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleMessages,
		Endpoint: "https://x", ApiKey: new("secret:custom/key"),
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if info.KeyRef != "secret:custom/key" || !info.Broken {
		t.Fatalf("unresolvable secret ref must mark Broken: %+v", info)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/api_key"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("caller-managed ref wrote to the canonical vault key")
	}
	if err := secrets.Set(t.Context(), "custom/key", "v"); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(t.Context(), "g")
	if info.Broken {
		t.Fatal("resolved ref still marked Broken")
	}
}

// A provider whose ref can't resolve still renders — fields and all —
// marked Broken, and a file that can't even decode lists as a stub.
func TestBrokenProvidersSurface(t *testing.T) {
	app, _, dir := newApp(t)
	in := ProviderInput{
		ID: "sick", Name: "n", Style: enum.StyleMessages,
		Endpoint: "https://x", ApiKey: new("env:DEFINITELY_UNSET_APP"),
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/dead.json", []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := app.Get(t.Context(), "sick")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Broken || info.Endpoint != "https://x" {
		t.Fatalf("unresolvable key should render as Broken, not error: %+v", info)
	}

	list, err := app.List(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	var dead ProviderInfo
	for _, gi := range list {
		if gi.ID == "dead" {
			dead = gi
		}
	}
	if dead.ID != "dead" || !dead.Broken {
		t.Fatalf("corrupt file must list as Broken stub: %+v", list)
	}
}

// Ref schemes with no name after the prefix fail at write, not at the
// next Load.
func TestEmptyRefRejected(t *testing.T) {
	app, _, _ := newApp(t)
	for _, key := range []string{"env:", "secret:"} {
		in := ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleMessages,
			Endpoint: "https://x", ApiKey: &key,
		}
		if _, err := app.Upsert(t.Context(), in); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("apiKey %q → %v, want 400", key, err)
		}
	}
}

func TestGetDeleteNotFound(t *testing.T) {
	app, _, _ := newApp(t)
	if _, err := app.Get(t.Context(), "nope"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Get missing → %v", err)
	}
	if err := app.Delete(t.Context(), "nope"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Delete missing → %v", err)
	}

	in := ProviderInput{ID: "g", Name: "n", Style: enum.StyleMessages, Endpoint: "https://x"}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(t.Context(), "g"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Get(t.Context(), "g"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("deleted provider still gets")
	}
}

// Server-owned hidden fields: optionalContent never crosses a transport,
// so a full-document upsert must carry it forward for surviving model
// ids. nil keeps the stored map, a non-nil map overrides, a dropped id
// loses it with the record.
func TestUpsertPreservesOptionalContent(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()

	// First upsert sets the hidden map directly (the CLI path).
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleMessages, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m1", OptionalContent: map[string]string{
			"gemini.thought_signature": "sig-1"}}},
	}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}

	// A full replace omitting the field preserves it.
	in.Models = []ModelInput{{ID: "m1"}}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Models[0].OptionalContent()["gemini.thought_signature"]; got != "sig-1" {
		t.Fatalf("surviving model lost hidden content: %v", info.Models[0].OptionalContent())
	}

	// A non-nil map is an explicit override — an empty one clears.
	in.Models = []ModelInput{{ID: "m1", OptionalContent: map[string]string{}}}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(ctx, "g")
	if len(info.Models[0].OptionalContent()) != 0 {
		t.Fatalf("explicit empty map must override stored: %v", info.Models[0].OptionalContent())
	}

	// Dropping the model id drops its hidden content with the record;
	// re-adding the id later starts empty.
	in.Models = []ModelInput{{ID: "m1", OptionalContent: map[string]string{
		"gemini.thought_signature": "sig-2"}}, {ID: "m2"}}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Models = []ModelInput{{ID: "m2"}} // m1's record is gone here
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Models = []ModelInput{{ID: "m2"}, {ID: "m1"}}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(ctx, "g")
	for _, m := range info.Models {
		if m.ID() == "m1" && len(m.OptionalContent()) != 0 {
			t.Fatalf("re-added model must not resurrect dropped content: %v",
				m.OptionalContent())
		}
	}
}

// An endpoint is the base URL every provider call is built from. Saving
// "not a url" succeeds today (only emptiness is checked) and every later
// send fails as a generic network error; the UI even says "saved."
// Reject a non-absolute, non-http(s) endpoint at write time.
func TestUpsertRejectsMalformedEndpoint(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion,
		Endpoint: "not a url",
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("malformed endpoint → %v, want 400", err)
	}
}

// Generation parameters are provider contracts. A negative temperature
// is never valid and a probability outside [0,1] is not a TopP; accepting
// them stores a provider that can only fail at send time. Reject at write.
func TestUpsertRejectsOutOfRangeModelParams(t *testing.T) {
	app, _, _ := newApp(t)
	neg := -0.5
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", Temperature: &neg}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("negative temperature → %v, want 400", err)
	}
	over := 1.5
	in.Models = []ModelInput{{ID: "m", TopP: &over}}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("TopP > 1 → %v, want 400", err)
	}
}

// Temperature has an upper bound as well as a lower one. Providers cap it
// at 2 (some at 1); storing 100 guarantees a rejected request on every
// send. The negative-side check alone leaves this the other half.
func TestUpsertRejectsExcessiveTemperature(t *testing.T) {
	app, _, _ := newApp(t)
	hot := 100.0
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", Temperature: &hot}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("temperature 100 → %v, want 400", err)
	}
}

// A model cannot reserve more output tokens than its whole context
// window. The budgeting code subtracts OutputLimit from ContextWindow;
// storing 2k output over a 1k window leaves no room for input and makes
// every turn compact/thrash before the provider even sees it.
func TestUpsertRejectsOutputLimitAboveContext(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", ContextWindow: 1000, OutputLimit: 2000}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("output limit above context → %v, want 400", err)
	}
}

// Presence/frequency penalties are bounded knobs too (OpenAI-style
// providers use [-2, 2]). A value of 100 is impossible on every surface
// this provider can target; storing it guarantees a provider rejection.
func TestUpsertRejectsAbsurdPenalty(t *testing.T) {
	app, _, _ := newApp(t)
	penalty := 100.0
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", PresencePenalty: &penalty}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("presence penalty 100 → %v, want 400", err)
	}
}

// MaxOutputTokens is the per-request output cap. It cannot exceed the
// whole context window either; the previous cross-check covers only the
// catalog OutputLimit, leaving a request cap that asks for more tokens
// than the model can hold.
func TestUpsertRejectsMaxOutputTokensAboveContext(t *testing.T) {
	app, _, _ := newApp(t)
	cw, maxOut := 1000, 2000
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", ContextWindow: cw, MaxOutputTokens: &maxOut}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("maxOutputTokens above context → %v, want 400", err)
	}
}

// The catalog's OutputLimit is the provider's maximum response length;
// MaxOutputTokens is the per-request cap we ask for. Asking for more
// than the declared maximum is impossible and should be rejected at
// write time instead of on every send.
func TestUpsertRejectsMaxOutputTokensAboveOutputLimit(t *testing.T) {
	app, _, _ := newApp(t)
	maxOut := 8000
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", ContextWindow: 8192, OutputLimit: 4096, MaxOutputTokens: &maxOut}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("maxOutputTokens above outputLimit → %v, want 400", err)
	}
}

// Adapters append their own path (/chat/completions, /messages,
// /models/…) to the base endpoint. A query or fragment on the stored
// base therefore ends up in the wrong place ("...?api-version=x/
// chat/completions"), so a save that looks valid is broken on every
// send. Reject query/fragment bases until an adapter can merge them.
func TestUpsertRejectsEndpointQueryOrFragment(t *testing.T) {
	app, _, _ := newApp(t)
	base := ProviderInput{ID: "g", Name: "n", Style: enum.StyleCompletion}
	for _, ep := range []string{
		"https://example.test/v1?api-version=2024-01-01",
		"https://example.test/v1#frag",
	} {
		base.Endpoint = ep
		if _, err := app.Upsert(t.Context(), base); err == nil || apperror.As(err).StatusCode() != 400 {
			t.Fatalf("endpoint %q → %v, want 400", ep, err)
		}
	}
}

// MaxOutputTokens is sent verbatim as the request's max_tokens whenever
// the pointer is non-nil. A pointer to zero is therefore a request to
// cap the reply at zero tokens, which every provider rejects — the
// editor's "0" (and any API client) must not become a stored request
// that can never succeed. Nil is the unset sentinel; zero is invalid.
func TestUpsertRejectsZeroMaxOutputTokens(t *testing.T) {
	app, _, _ := newApp(t)
	zero := 0
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", MaxOutputTokens: &zero}},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("maxOutputTokens=0 → %v, want 400", err)
	}
}

// UsableContextWindow is a quality judgement below the maximum, never a
// second spelling of unset: zero and negative totals are rejected (nil is
// the unset form), and a total above a known window is impossible. With an
// unknown window it stands alone. A full-replace Upsert that omits it clears
// it while the maximum — the capacity every other read uses — stays intact.
func TestUpsertValidatesUsableContextWindow(t *testing.T) {
	app, _, _ := newApp(t)
	base := ProviderInput{ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x"}

	for name, tc := range map[string]struct {
		window int
		usable int
	}{
		"zero":         {window: 1_000_000, usable: 0},
		"negative":     {window: 1_000_000, usable: -1},
		"zero unknown": {window: 0, usable: 0},
		"above window": {window: 1_000_000, usable: 2_000_000},
	} {
		in := base
		in.Models = []ModelInput{{ID: "m", ContextWindow: tc.window, UsableContextWindow: &tc.usable}}
		if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
			t.Fatalf("%s → %v, want 400", name, err)
		}
	}

	// Unknown maximum: the usable total is the budgeting answer, allowed.
	usable := 200_000
	in := base
	in.Models = []ModelInput{{ID: "m", UsableContextWindow: &usable}}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatalf("usable with unknown maximum: %v", err)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := info.Models[0].UsableContextWindow(); !ok || v != usable {
		t.Fatalf("stored usable = (%d, %v), want (%d, true)", v, ok, usable)
	}
	if info.Models[0].ContextWindow() != 0 {
		t.Fatalf("usable must not write the maximum: %d", info.Models[0].ContextWindow())
	}
	// The read-modify-write codec carries the field — a rename rebuilt from
	// the projection must not clear the owner's limit.
	if rebuilt := InputFromInfo(info); rebuilt.Models[0].UsableContextWindow == nil || *rebuilt.Models[0].UsableContextWindow != usable {
		t.Fatal("InputFromInfo dropped the usable window")
	}

	// Full replace: omitting the field clears it, and the maximum grows to
	// the declared capacity without touching the usable rule.
	in.Models = []ModelInput{{ID: "m", ContextWindow: 1_000_000}}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	info, err = app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := info.Models[0].UsableContextWindow(); ok {
		t.Fatalf("full replace must clear the usable window, kept %d", v)
	}
	if info.Models[0].ContextWindow() != 1_000_000 {
		t.Fatalf("maximum = %d, want 1000000", info.Models[0].ContextWindow())
	}

	// A usable total equal to the maximum is valid.
	equal := 1_000_000
	in.Models = []ModelInput{{ID: "m", ContextWindow: 1_000_000, UsableContextWindow: &equal}}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatalf("usable equal to the maximum: %v", err)
	}
}

// TopK is a positive cutoff on a provider's token candidate set — an
// explicit zero cannot mean "no tokens" or "provider default" while
// still crossing the wire as top_k:0 (Gemini's range starts at 1, and
// OpenAI-compatible routes treat a non-nil top_k as a request). Write
// must reject it or normalize it to unset, never store a zero that
// every send forwards.
func TestUpsertZeroTopKDoesNotBecomeAWireZero(t *testing.T) {
	app, _, _ := newApp(t)
	zero := 0
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", TopK: &zero}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		return // rejecting the zero is the other safe outcome
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	var top *int
	found := false
	for i := range info.Models {
		if info.Models[i].ID() == "m" {
			top, found = info.Models[i].TopK(), true
			break
		}
	}
	if !found {
		t.Fatal("model missing")
	}
	if top != nil && *top == 0 {
		t.Fatalf("stored topK=0 would be sent as a provider cutoff")
	}
}

// A syntactically valid http(s) URL can still carry a port outside the
// TCP range. url.Parse accepts it, but every send fails at dial time —
// the same "saved but unusable" failure the endpoint shape validation
// exists to catch. Reject the port at write time.
func TestUpsertRejectsOutOfRangeEndpointPort(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion,
		Endpoint: "https://example.test:99999",
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("out-of-range endpoint port → %v, want 400", err)
	}
}

// A trailing colon names an empty port; url.Parse accepts it but the
// request address cannot be dialed. It is the same unusable base the
// range check rejects, just represented as "no port" rather than a
// number.
func TestUpsertRejectsEmptyEndpointPort(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion,
		Endpoint: "https://example.test:",
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty endpoint port → %v, want 400", err)
	}
}

// Credentials in an endpoint URL are not a credential reference — they
// are secret material embedded in the stored, browser-projected base URL.
// The provider has a first-class ApiKey field for that; reject userinfo in
// the endpoint so a password cannot leak through settings/UI/logs.
func TestUpsertRejectsEndpointUserInfo(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion,
		Endpoint: "https://user:secret@example.test/v1",
	}
	if _, err := app.Upsert(t.Context(), in); err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("endpoint userinfo → %v, want 400", err)
	}
}

// Provenance is server-derived: resaving the document keeps every stored
// flag — a catalog import must not be promoted to owner (the prune would
// never run again) and an owner entry must not be demoted — while a
// genuinely new id is stamped owner. This holds for any caller of
// Upsert, including the read-modify-write codec, which carries no
// provenance of its own.
func TestUpsertPreservesModelProvenance(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	in := ProviderInput{
		ID: "g", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}, {ID: "b"}},
	}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	// A catalog pass adds "c" as api; a and b keep their owner flag.
	app.catalog = fakeCatalog{ids: []string{"a", "b", "c"}}
	if got := app.RefreshModels(ctx); len(got) != 1 || len(got[0].Added) != 1 {
		t.Fatalf("seed refresh = %+v, want c added", got)
	}
	// A provider with no catalog surface keeps the post-write import a
	// no-op, so the writes below exercise the write path alone.
	app.catalog = fakeCatalog{nilList: true}

	// Resave the same ids plus a new one — no flag may move.
	in.Models = []ModelInput{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]enum.ModelOrigin{
		"a": enum.ModelOriginOwner,
		"b": enum.ModelOriginOwner,
		"c": enum.ModelOriginAPI, // existing api id must not rise to owner
		"d": enum.ModelOriginOwner,
	}
	flags := map[string]enum.ModelOrigin{}
	for _, m := range info.Models {
		flags[m.ID()] = m.AddedBy()
	}
	if len(flags) != len(want) {
		t.Fatalf("models = %v, want exactly %v", flags, want)
	}
	for id, origin := range want {
		if flags[id] != origin {
			t.Fatalf("%s addedBy = %q, want %q", id, flags[id], origin)
		}
	}
}

// Cloud-identity writes: the credential document vaults the service-account
// JSON under its own key, the record's apiKey names the canonical credential
// slot, and Load hydrates the cloud_identity kind back.
func TestUpsertCloudIdentityServiceAccount(t *testing.T) {
	app, secrets, dir := newApp(t)
	const saJSON = `{"type":"service_account","client_email":"w@p.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\n"}`
	in := ProviderInput{
		ID: "vertex", Name: "Vertex", Style: enum.StyleGenerateContent,
		Endpoint: "https://us-central1-aiplatform.googleapis.com/v1/projects/p/locations/us-central1/publishers/google",
		Credential: &CloudIdentityInput{
			Source:         valueobject.CloudSourceServiceAccount,
			ServiceAccount: saJSON,
		},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	// The SA JSON lives at its own vault entry; the canonical slot holds
	// the credential record naming it.
	if got, err := secrets.Get(t.Context(), "provider/vertex/cloud_identity"); err != nil || got != saJSON {
		t.Fatalf("cloud vault = %q, %v", got, err)
	}
	raw, _ := os.ReadFile(dir + "/vertex.json")
	if strings.Contains(string(raw), "service_account") ||
		!strings.Contains(string(raw), "secret:provider/vertex/api_key") {
		t.Fatalf("record must carry only the canonical ref, got: %s", raw)
	}
	credRaw, err := secrets.Get(t.Context(), "provider/vertex/api_key")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind":"cloud_identity"`, `"source":"service_account"`, `"vault_ref":"provider/vertex/cloud_identity"`} {
		if !strings.Contains(credRaw, want) {
			t.Fatalf("credential record %q missing %s", credRaw, want)
		}
	}

	// Load hydrates the kind and its material — the JSON itself stays
	// inside the vault, never on the aggregate.
	prov, err := app.providers.Load(t.Context(), "vertex")
	if err != nil {
		t.Fatal(err)
	}
	ci, ok := prov.Credential().CloudIdentity()
	if !ok || ci.Source != valueobject.CloudSourceServiceAccount || ci.VaultRef != "provider/vertex/cloud_identity" {
		t.Fatalf("hydrated credential = %+v ok=%v", ci, ok)
	}
	info, err := app.Get(t.Context(), "vertex")
	if err != nil {
		t.Fatal(err)
	}
	if info.Credential.Kind() != enum.CredentialCloudIdentity || info.KeyResolved != true {
		t.Fatalf("info credential = %+v resolved=%v", info.Credential, info.KeyResolved)
	}
}

// adc carries no document: the credential record has no vault_ref and no
// second vault entry exists.
func TestUpsertCloudIdentityADC(t *testing.T) {
	app, secrets, _ := newApp(t)
	in := ProviderInput{
		ID: "vertex", Name: "Vertex", Style: enum.StyleGenerateContent,
		Endpoint:   "https://aiplatform.googleapis.com/v1",
		Credential: &CloudIdentityInput{Source: valueobject.CloudSourceADC},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	credRaw, err := secrets.Get(t.Context(), "provider/vertex/api_key")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(credRaw, "vault_ref") {
		t.Fatalf("adc record carries a ref: %s", credRaw)
	}
	if _, err := secrets.Get(t.Context(), "provider/vertex/cloud_identity"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("adc left a cloud entry: %v", err)
	}
}

// credential and apiKey are mutually exclusive in one document.
func TestUpsertCloudIdentityConflictsWithAPIKey(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		ApiKey:     new("sk-x"),
		Credential: &CloudIdentityInput{Source: valueobject.CloudSourceADC},
	}
	if _, err := app.Upsert(t.Context(), in); err == nil {
		t.Fatal("credential+apiKey upsert succeeded")
	} else if ae := apperror.As(err); ae == nil || ae.StatusCode() != 400 {
		t.Fatalf("err = %v, want 400", err)
	}
}

// Input validation: adc takes no document, service_account requires one,
// and an unknown source surfaces the domain's exact refusal.
func TestUpsertCloudIdentityValidation(t *testing.T) {
	app, _, _ := newApp(t)
	base := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
	}
	cases := []struct {
		name    string
		cred    *CloudIdentityInput
		wantErr string
	}{
		{"adc with document", &CloudIdentityInput{Source: valueobject.CloudSourceADC, ServiceAccount: "{}"}, "adc takes no service account"},
		{"service_account empty", &CloudIdentityInput{Source: valueobject.CloudSourceServiceAccount}, "needs the service account JSON"},
		{"unknown source", &CloudIdentityInput{Source: "gcp"}, "source must be adc or service_account"},
	}
	for _, tc := range cases {
		in := base
		in.Credential = tc.cred
		_, err := app.Upsert(t.Context(), in)
		if err == nil {
			t.Fatalf("%s: upsert succeeded", tc.name)
		}
		ae := apperror.As(err)
		if ae == nil || ae.StatusCode() != 400 || !strings.Contains(ae.Caused(), tc.wantErr) {
			t.Fatalf("%s: err = %v, want 400 caused by %q", tc.name, err, tc.wantErr)
		}
	}
}

// Leaving service_account — to adc or to an api key — deletes the vaulted
// JSON; clearing the credential does too.
func TestUpsertCloudIdentityCleanup(t *testing.T) {
	app, secrets, _ := newApp(t)
	saIn := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Credential: &CloudIdentityInput{
			Source:         valueobject.CloudSourceServiceAccount,
			ServiceAccount: `{"type":"service_account"}`,
		},
	}
	if _, err := app.Upsert(t.Context(), saIn); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/cloud_identity"); err != nil {
		t.Fatal("SA entry missing after upsert")
	}

	// service_account → adc drops the document.
	adcIn := saIn
	adcIn.Credential = &CloudIdentityInput{Source: valueobject.CloudSourceADC}
	if _, err := app.Upsert(t.Context(), adcIn); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/cloud_identity"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("adc transition kept the SA entry: %v", err)
	}

	// Back to service_account, then an api key — the document dies too.
	if _, err := app.Upsert(t.Context(), saIn); err != nil {
		t.Fatal(err)
	}
	keyIn := saIn
	keyIn.Credential = nil
	keyIn.ApiKey = new("sk-back")
	if _, err := app.Upsert(t.Context(), keyIn); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/cloud_identity"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("api-key transition kept the SA entry: %v", err)
	}
	if got, _ := secrets.Get(t.Context(), "provider/g/api_key"); got != "sk-back" {
		t.Fatalf("canonical slot = %q, want literal", got)
	}
}

// A PUT carrying neither credential nor apiKey keeps the stored cloud
// identity — and its vaulted service-account document. Found live: the
// cleanup once fired on the keep path and deleted the JSON under an
// unchanged credential.
func TestUpsertKeepsCloudIdentityDocument(t *testing.T) {
	app, secrets, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Credential: &CloudIdentityInput{
			Source:         valueobject.CloudSourceServiceAccount,
			ServiceAccount: `{"type":"service_account"}`,
		},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	// Same document minus the credential field — name edit only.
	keep := in
	keep.Name = "renamed"
	keep.Credential = nil
	if _, err := app.Upsert(t.Context(), keep); err != nil {
		t.Fatal(err)
	}
	if got, err := secrets.Get(t.Context(), "provider/g/cloud_identity"); err != nil || got != `{"type":"service_account"}` {
		t.Fatalf("keep-path deleted the SA entry: %q, %v", got, err)
	}
	prov, err := app.providers.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	ci, ok := prov.Credential().CloudIdentity()
	if !ok || ci.Source != valueobject.CloudSourceServiceAccount {
		t.Fatalf("kept credential = %+v ok=%v", ci, ok)
	}
}

// The owner's warn/bad balance levels are part of the provider document:
// a valid pair stores and reads back through the projection, a bad pair
// fails with the domain's exact refusal, and an update that omits the
// field keeps the stored pair — the same keep-on-omit rule the credential
// follows.
func TestUpsertBalanceThresholds(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	in := ProviderInput{ID: "or", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://openrouter.ai/api"}

	set, err := valueobject.NewBalanceThresholds("5", "1")
	if err != nil {
		t.Fatal(err)
	}
	in.BalanceThresholds = &set
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(ctx, "or")
	if err != nil {
		t.Fatal(err)
	}
	if info.BalanceThresholds != set {
		t.Fatalf("stored thresholds = %+v, want %+v", info.BalanceThresholds, set)
	}
	// The read-modify-write codec must carry the pair — a projection-based
	// rewrite can never silently drop it.
	if got := InputFromInfo(info).BalanceThresholds; got == nil || *got != set {
		t.Fatalf("InputFromInfo dropped the thresholds: %+v", got)
	}

	// An update that does not mention thresholds keeps the stored pair.
	in.BalanceThresholds = nil
	in.Name = "renamed"
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(ctx, "or")
	if info.BalanceThresholds != set {
		t.Fatalf("omitted thresholds lost: %+v", info.BalanceThresholds)
	}

	// A bad pair fails with the domain's exact error text.
	bad := valueobject.BalanceThresholds{Warn: "1", Bad: "5"}
	in.BalanceThresholds = &bad
	_, err = app.Upsert(ctx, in)
	if ae := apperror.As(err); ae.StatusCode() != 400 || !strings.Contains(ae.Error(), "bad must be less than or equal to warn") {
		t.Fatalf("bad pair = %v, want 400 with the domain refusal", err)
	}

	// Both empty is the unset spelling — it clears the pair.
	unset := valueobject.BalanceThresholds{}
	in.BalanceThresholds = &unset
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, _ = app.Get(ctx, "or")
	if !info.BalanceThresholds.Unset() {
		t.Fatalf("cleared thresholds = %+v", info.BalanceThresholds)
	}
}

// A provider save resends the stored type unchanged keeps its provenance:
// a catalog fill survives a routine save, a changed type becomes the
// owner's, an emptied type clears both, and a new model's type is the
// owner's from the start.
func TestUpsertTypeSourceEchoRule(t *testing.T) {
	ctx := t.Context()
	newInput := func(models ...ModelInput) ProviderInput {
		return ProviderInput{ID: "p", Style: enum.StyleCompletion, Endpoint: "https://x", Models: models}
	}

	t.Run("same type keeps catalog source", func(t *testing.T) {
		app, _, _ := newApp(t)
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m"})); err != nil {
			t.Fatal(err)
		}
		// The document now carries the catalog-filled type back verbatim.
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m", ModelType: enum.ModelTypeMusic})); err != nil {
			t.Fatal(err)
		}
		info, _ := app.Get(ctx, "p")
		if info.Models[0].ModelType() != enum.ModelTypeMusic || info.Models[0].TypeSource() != enum.TypeSourceCatalog {
			t.Fatalf("echoed type = %q/%q, want music/catalog", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("changed type sets owner", func(t *testing.T) {
		app, _, _ := newApp(t)
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m"})); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m", ModelType: enum.ModelTypeVideo})); err != nil {
			t.Fatal(err)
		}
		info, _ := app.Get(ctx, "p")
		if info.Models[0].ModelType() != enum.ModelTypeVideo || info.Models[0].TypeSource() != enum.TypeSourceOwner {
			t.Fatalf("changed type = %q/%q, want video/owner", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("cleared type clears source", func(t *testing.T) {
		app, _, _ := newApp(t)
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m"})); err != nil {
			t.Fatal(err)
		}
		// No catalog on the second save: the merge would legitimately
		// refill the cleared type, so the cleared state is only visible
		// on the write half of Upsert.
		app.catalog = nil
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m"})); err != nil {
			t.Fatal(err)
		}
		info, _ := app.Get(ctx, "p")
		if info.Models[0].ModelType() != "" || info.Models[0].TypeSource() != "" {
			t.Fatalf("cleared type = %q/%q, want empty", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("new model type is owner", func(t *testing.T) {
		app, _, _ := newApp(t)
		if _, err := app.Upsert(ctx, newInput(ModelInput{ID: "m", ModelType: enum.ModelTypeMusic})); err != nil {
			t.Fatal(err)
		}
		info, _ := app.Get(ctx, "p")
		if info.Models[0].ModelType() != enum.ModelTypeMusic || info.Models[0].TypeSource() != enum.TypeSourceOwner {
			t.Fatalf("new model type = %q/%q, want music/owner", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})
}

// countingCatalog answers ListModels immediately and counts the calls —
// a write's post-save import is the only caller a write test cares about.
type countingCatalog struct{ n int }

func (c *countingCatalog) ListModels(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.CatalogModel, error) {
	c.n++
	return nil, nil
}

func (c *countingCatalog) ListUpstreams(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.Upstream, error) {
	return nil, nil
}

// UpsertRecord commits the document without the post-write catalog
// import — the path a caller takes when the stored credential cannot
// resolve in its own process and the import's Load could only fail.
func TestUpsertRecordSkipsCatalogImport(t *testing.T) {
	app, _, _ := newApp(t)
	cat := &countingCatalog{}
	app.catalog = cat
	in := ProviderInput{
		ID: "p", Style: enum.StyleCompletion,
		Endpoint: "https://example.com/v1", ApiKey: new("k"),
	}
	if _, err := app.UpsertRecord(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if cat.n != 0 {
		t.Fatalf("UpsertRecord fetched the catalog %d times", cat.n)
	}
	info, err := app.Get(t.Context(), "p")
	if err != nil || info.Endpoint != in.Endpoint {
		t.Fatalf("record not committed: %v %+v", err, info)
	}
	// Upsert on the same app still imports — the skip is the caller's choice.
	if _, err := app.Upsert(t.Context(), ProviderInput{
		ID: "q", Style: enum.StyleCompletion,
		Endpoint: "https://example.com/v1", ApiKey: new("k"),
	}); err != nil {
		t.Fatal(err)
	}
	if cat.n != 1 {
		t.Fatalf("Upsert fetched the catalog %d times, want 1", cat.n)
	}
}

// Broken splits two ways the management edits treat differently: a
// record that cannot decode is Unreadable, while a record whose key ref
// merely fails to resolve in this process stays readable and editable.
func TestProviderInfoUnreadable(t *testing.T) {
	app, _, dir := newApp(t)
	t.Setenv("NUSASHELL_TEST_UNREADABLE_KEY", "")
	if _, err := app.Upsert(t.Context(), ProviderInput{
		ID: "envkey", Style: enum.StyleCompletion,
		Endpoint: "https://example.com/v1",
		ApiKey:   new("env:NUSASHELL_TEST_UNREADABLE_KEY"),
	}); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "envkey")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Broken || info.Unreadable {
		t.Fatalf("unresolved env ref: Broken=%v Unreadable=%v, want true/false",
			info.Broken, info.Unreadable)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = app.Get(t.Context(), "bad")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Broken || !info.Unreadable {
		t.Fatalf("undecodable record: Broken=%v Unreadable=%v, want true/true",
			info.Broken, info.Unreadable)
	}
}

package repoprovider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

func newRepo(t *testing.T) drepo.Provider {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	return NewProviderRepository(t.TempDir(), secrets)
}

func TestSaveLoadRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, err := aggregate.NewProvider("openrouter", "OpenRouter", "https://openrouter.ai/api", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewAPIKeyCredential("sk-or-literal"))

	m, _ := entity.NewModel("claude-opus-4")
	m.SetTemperature(new(0.7))
	m.SetMaxOutputTokens(new(4096))
	m.SetEffort(enum.EffortHigh)
	m.SetModelType(enum.ModelTypeText)
	m.SetStyle(enum.StyleMessages)
	m.SetContextWindow(200_000)
	m.SetName("Claude Opus 4")
	m.SetCanonical("anthropic/claude-opus-4-20250514")
	m.SetAliasOf("anthropic/claude-opus-4")
	m.SetOutputLimit(32_000)
	m.SetSupportedEfforts([]enum.Effort{enum.EffortLow, enum.EffortMax})
	m.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	p, _ := valueobject.NewPricing(15, 75, 1.5, 18.75, false)
	m.SetPricing(p)
	m.SetOptionalContent("openrouter.provider_order", "anthropic")
	g.SetModels([]entity.Model{m})

	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}

	got, err := repo.Load(t.Context(), "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if got.Endpoint() != "https://openrouter.ai/api" || got.Style() != enum.StyleCompletion ||
		got.Credential().APIKey() != "sk-or-literal" || !got.StreamMode() {
		t.Fatalf("provider fields mismatch: %+v", got)
	}
	gm, ok := got.Model("claude-opus-4")
	if !ok {
		t.Fatal("catalog model missing")
	}
	if *gm.Temperature() != 0.7 || *gm.MaxOutputTokens() != 4096 ||
		gm.Effort() != enum.EffortHigh || gm.ModelType() != enum.ModelTypeText ||
		gm.Style() != enum.StyleMessages || gm.ContextWindow() != 200_000 {
		t.Fatalf("model fields mismatch: %+v", gm)
	}
	if !gm.AcceptsInput(enum.ModalityImage) || gm.AcceptsInput(enum.ModalityVideo) {
		t.Fatal("modalities mismatch")
	}
	if gm.Pricing().InputPerM() != 15 {
		t.Fatal("pricing lost")
	}
	if gm.Name() != "Claude Opus 4" || gm.Canonical() != "anthropic/claude-opus-4-20250514" ||
		gm.AliasOf() != "anthropic/claude-opus-4" ||
		gm.OutputLimit() != 32_000 || len(gm.SupportedEfforts()) != 2 ||
		gm.SupportedEfforts()[1] != enum.EffortMax {
		t.Fatalf("catalog metadata lost: %+v", gm)
	}
	if gm.OptionalContent()["openrouter.provider_order"] != "anthropic" {
		t.Fatal("optionalContent lost")
	}
}

// Media options round-trip with their types: a number stays a number,
// false stays present, a slug holding "/" stays one key.
func TestMediaOptionsRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleCompletion)
	opts, err := valueobject.NewMediaOptions("google-vertex/us", map[string]any{"seed": 7, "quality": "auto"},
		map[string]map[string]any{"google-vertex/us": {"grounding": false}, "openai": {"moderation": "low"}})
	if err != nil {
		t.Fatal(err)
	}
	img, _ := entity.NewModel("google/gemini-3.1-flash-image")
	img.SetMediaOptions(opts)
	plain, _ := entity.NewModel("plain")
	g.SetModels([]entity.Model{img, plain})
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	gm, _ := got.Model("google/gemini-3.1-flash-image")
	if !reflect.DeepEqual(gm.MediaOptions(), opts) {
		t.Fatalf("media options %#v, want %#v", gm.MediaOptions(), opts)
	}
	if pm, _ := got.Model("plain"); !pm.MediaOptions().IsZero() {
		t.Fatalf("a model without options hydrated some: %#v", pm.MediaOptions())
	}
}

// "env:NAME" keys resolve from the environment at Load — the file itself
// stays credential-free.
func TestApiKeyEnvRef(t *testing.T) {
	repo := newRepo(t)
	t.Setenv("TEST_GW_KEY", "secret-from-env")
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("env:TEST_GW_KEY"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}

	// File stores the ref, not the secret.
	raw, _ := os.ReadFile(repo.(*ProviderRepository).file("g"))
	if string(raw) == "" || strings.Contains(string(raw), "secret-from-env") {
		t.Fatal("apiKey leaked into storage")
	}
	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if got.Credential().APIKey() != "secret-from-env" {
		t.Fatal("env ref not resolved")
	}
}

// A literal key with no SecretStore is a deployment defect — refuse to
// persist instead of silently writing plaintext into the JSON file.
func TestApiKeyLiteralNeedsStore(t *testing.T) {
	repo := NewProviderRepository(t.TempDir(), nil)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("sk-literal"))
	if err := repo.Save(t.Context(), &g); apperror.As(err).StatusCode() != 500 {
		t.Fatalf("literal key without secret store must fail: %v", err)
	}
}

// With a SecretStore injected, a literal apiKey is vaulted at Save and the
// file only carries its "secret:" reference — Load resolves it back.
func TestApiKeySecretRef(t *testing.T) {
	dir := t.TempDir()
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	repo := NewProviderRepository(dir, secrets)

	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("sk-real-key"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}

	raw, _ := os.ReadFile(dir + "/g.json")
	if strings.Contains(string(raw), "sk-real-key") {
		t.Fatal("plaintext key leaked into storage")
	}
	if !strings.Contains(string(raw), "secret:provider/g/api_key") {
		t.Fatalf("expected secret ref in file, got: %s", raw)
	}

	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if got.Credential().APIKey() != "sk-real-key" {
		t.Fatal("secret ref not resolved")
	}

	// Rotation: re-save a new literal → same ref, new stored value.
	g2, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g2.SetCredential(valueobject.NewAPIKeyCredential("sk-rotated"))
	if err := repo.Save(t.Context(), &g2); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Load(t.Context(), "g")
	if got.Credential().APIKey() != "sk-rotated" {
		t.Fatal("rotated key not resolved")
	}

	// Delete cascades into the store.
	if err := repo.Delete(t.Context(), "g"); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(t.Context(), "provider/g/api_key"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("secret orphaned after provider delete")
	}
}

func TestListAndDelete(t *testing.T) {
	repo := newRepo(t)
	for _, id := range []string{"a", "b"} {
		g, _ := aggregate.NewProvider(id, "n", "https://x", enum.StyleMessages)
		if err := repo.Save(t.Context(), &g); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID() != "a" || list[1].ID() != "b" {
		t.Fatalf("List = %+v", list)
	}
	if err := repo.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Load(t.Context(), "a"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatal("deleted provider still loads")
	}
}

func TestNotFound(t *testing.T) {
	repo := newRepo(t)
	if _, err := repo.Load(t.Context(), "nope"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Load missing: %v", err)
	}
	if err := repo.Delete(t.Context(), "nope"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Delete missing: %v", err)
	}
}

// Inspect reads without resolving: an unresolvable ref still loads, and a
// file that can't decode at all surfaces as a nil-Provider snapshot rather
// than hiding — the management plane's view, unlike Load's picker view.
// KeyResolved reports the same resolution Load enforces, non-fatally.
func TestInspect(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("env:DEFINITELY_UNSET_INSPECT"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}

	snap, err := repo.Inspect(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Provider == nil || snap.ApiKeyRef != "env:DEFINITELY_UNSET_INSPECT" ||
		snap.KeyResolved {
		t.Fatalf("Inspect = %+v", snap)
	}

	// The probe tracks the resolution source — set env flips the flag.
	t.Setenv("DEFINITELY_UNSET_INSPECT", "now-set")
	snap, err = repo.Inspect(t.Context(), "g")
	if err != nil || !snap.KeyResolved {
		t.Fatalf("resolved env ref must report KeyResolved: %+v, %v", snap, err)
	}

	if err := os.WriteFile(repo.(*ProviderRepository).file("bad"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err = repo.Inspect(t.Context(), "bad")
	if err != nil || snap.Provider != nil || snap.ID != "bad" {
		t.Fatalf("corrupt Inspect = %+v, %v", snap, err)
	}

	list, err := repo.InspectList(t.Context())
	if err != nil || len(list) != 2 || list[1].Provider == nil {
		t.Fatalf("InspectList = %+v, %v", list, err)
	}

	if _, err := repo.Inspect(t.Context(), "nope"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Inspect missing: %v", err)
	}
}

// An "env:NAME" ref to an unset variable must fail fast at Load — silently
// resolving to "" turns a config error into an upstream 401.
func TestApiKeyEnvUnset(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("env:DEFINITELY_UNSET_VAR_XYZ"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	_, err := repo.Load(t.Context(), "g")
	if err == nil {
		t.Fatal("unset env ref must fail, not resolve to empty key")
	}
	// The owner reads this refusal on the turn: a 409 naming the variable,
	// never the 500 "internal error" a plain error becomes.
	if ae := apperror.As(err); ae.StatusCode() != 409 || !strings.Contains(ae.Error(), "DEFINITELY_UNSET_VAR_XYZ") {
		t.Fatalf("unset env ref = %d %q, want a 409 naming the variable", ae.StatusCode(), ae.Error())
	}
}

// Ids become filenames — separators and parent refs must be rejected.
func TestInvalidIDRejected(t *testing.T) {
	repo := newRepo(t)
	if _, err := repo.Load(t.Context(), "../escape"); err == nil ||
		apperror.As(err).StatusCode() != 400 {
		t.Fatalf("traversal id → %v, want 400", err)
	}
	g, _ := aggregate.NewProvider("../x", "n", "https://x", enum.StyleMessages)
	if err := repo.Save(t.Context(), &g); err == nil {
		t.Fatal("traversal id must not Save")
	}
}

// Concurrent Save on one id shares a .tmp path — the mutex must serialize.
func TestConcurrentSave(t *testing.T) {
	repo := newRepo(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleMessages)
			_ = repo.Save(t.Context(), &g)
		})
	}
	wg.Wait()
	if _, err := repo.Load(t.Context(), "g"); err != nil {
		t.Fatalf("concurrent saves left unreadable file: %v", err)
	}
}

// List skips record-level problems (corrupt JSON) but never swallows a
// genuine I/O fault — a provider whose file exists but can't be read
// fails the listing rather than silently vanishing. Load-vs-Delete is
// already safe by construction: rename and unlink are atomic at the name
// level, so no torn read is possible.
func TestListPropagatesUnreadableRecord(t *testing.T) {
	dir := t.TempDir()
	repo := NewProviderRepository(dir, nil)

	rec := `{"id":"g1","style":"completion","endpoint":"https://x","stream":false}`
	if err := os.WriteFile(filepath.Join(dir, "g1.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "g2.json"), []byte(rec[:len(rec)-1]), 0o600); err != nil {
		t.Fatal(err)
	}
	// g1 exists and decodes; make it unreadable.
	if err := os.Chmod(filepath.Join(dir, "g1.json"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "g1.json"), 0o600) })

	got, err := repo.List(t.Context())
	if err == nil {
		t.Fatalf("List returned %d providers and no error — an unreadable record must fail the listing, not hide", len(got))
	}
}

// Write validation rejects an explicit maxOutputTokens=0, but a record
// written before that rule (or repaired by hand) still loads into an
// active provider with the zero pointer intact — every send then carries
// max_tokens:0. Load must not activate an impossible request param:
// reject the record or normalize the zero back to unset.
func TestLoadNormalizesZeroMaxOutputTokens(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[{"id":"m","maxOutputTokens":0}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		return // rejecting the invalid record is also safe
	}
	m, ok := g.Model("m")
	if !ok {
		t.Fatal("model missing after load")
	}
	if v := m.MaxOutputTokens(); v != nil && *v == 0 {
		t.Fatalf("loaded provider still sends max_tokens=0")
	}
}

// Write-time validation covers temperature, topP, penalties, and the
// context/output cross-field rule; stored records must not bypass it.
// A hand-edited or pre-rule record with impossible generation params
// otherwise becomes an active provider that sends every request with
// values the provider rejects.
func TestLoadRejectsOrNormalizesInvalidGenerationParams(t *testing.T) {
	dir := t.TempDir()
	rec := `{
		"id":"g","style":"completion","endpoint":"https://x","stream":true,
		"models":[{"id":"m","contextWindow":8192,"outputLimit":16384,
			"temperature":5,"topP":2,"presencePenalty":3,"frequencyPenalty":-4}]
	}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		return // rejecting the record is safe
	}
	m, ok := g.Model("m")
	if !ok {
		t.Fatal("model missing after load")
	}
	if v := m.Temperature(); v != nil && (*v < 0 || *v > 2) {
		t.Fatalf("loaded temperature=%v outside [0,2]", *v)
	}
	if v := m.TopP(); v != nil && (*v < 0 || *v > 1) {
		t.Fatalf("loaded topP=%v outside [0,1]", *v)
	}
	if v := m.PresencePenalty(); v != nil && (*v < -2 || *v > 2) {
		t.Fatalf("loaded presencePenalty=%v outside [-2,2]", *v)
	}
	if v := m.FrequencyPenalty(); v != nil && (*v < -2 || *v > 2) {
		t.Fatalf("loaded frequencyPenalty=%v outside [-2,2]", *v)
	}
	if m.ContextWindow() > 0 && m.OutputLimit() > m.ContextWindow() {
		t.Fatalf("loaded outputLimit=%d exceeds contextWindow=%d", m.OutputLimit(), m.ContextWindow())
	}
}

// A catalog is keyed by model id; Upsert rejects duplicates, but a
// hand-edited or older record can still carry them. Loading it makes
// Model(id) first-match and leaves the second row unreachable while the
// picker displays both. Load must reject the record or collapse the
// duplicate before the provider becomes active.
func TestLoadRejectsOrCollapsesDuplicateModelIDs(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,
		"models":[{"id":"m","contextWindow":200000},{"id":"m","contextWindow":400000}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		return // rejecting the record is safe
	}
	seen := map[string]bool{}
	for _, m := range g.Models() {
		if seen[m.ID()] {
			t.Fatalf("loaded provider keeps duplicate model id %q", m.ID())
		}
		seen[m.ID()] = true
	}
}

// A record written before a validation rule — or repaired by hand — must
// not activate negative capacity limits: a negative context hides the
// model from the picker while looking "declared", and a negative image
// cap silently fails open because every check is `limit > 0`. Write
// validation rejects these values; hydrate must reject or normalize them
// just like the generation-param cases above.
func TestLoadRejectsOrNormalizesNegativeResourceLimits(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,
		"models":[{"id":"m","contextWindow":-1,"outputLimit":-2,"maxImages":-3}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		return // rejecting the invalid record is also safe
	}
	m, ok := g.Model("m")
	if !ok {
		t.Fatal("model missing after load")
	}
	if m.ContextWindow() < 0 || m.OutputLimit() < 0 || m.MaxImages() < 0 {
		t.Fatalf("loaded negative limits: context=%d output=%d images=%d",
			m.ContextWindow(), m.OutputLimit(), m.MaxImages())
	}
}

// A stored pricing block is a declaration only when the writer marked it
// declared or it carries a nonzero rate: released writers omitted all-zero
// cards, so an unmarked zero block is not a declaration — it reads as
// unknown and the catalog merge may still backfill it. A marked zero card
// round-trips declared and free.
func TestPricingRecordDeclaresZeroExplicitly(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[
		{"id":"absent"},
		{"id":"unmarked-zero","pricing":{"inputPerM":0,"outputPerM":0,"cacheReadPerM":0,"cacheWritePerM":0}},
		{"id":"legacy-positive","pricing":{"inputPerM":15,"outputPerM":75,"cacheReadPerM":1.5,"cacheWritePerM":18.75}},
		{"id":"marked-zero","pricing":{"declared":true,"inputPerM":0,"outputPerM":0,"cacheReadPerM":0,"cacheWritePerM":0}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	model := func(id string) entity.Model {
		t.Helper()
		m, ok := g.Model(id)
		if !ok {
			t.Fatalf("model %q missing after load", id)
		}
		return m
	}
	for _, id := range []string{"absent", "unmarked-zero"} {
		p := model(id).Pricing()
		if p.Declared() || p.IsFree() {
			t.Fatalf("%s: want undeclared and not free, got Declared=%v IsFree=%v", id, p.Declared(), p.IsFree())
		}
	}
	legacy := model("legacy-positive").Pricing()
	if !legacy.Declared() || legacy.IsFree() || legacy.InputPerM() != 15 || legacy.OutputPerM() != 75 {
		t.Fatalf("legacy card must keep its declared rates: %+v", legacy)
	}
	marked := model("marked-zero").Pricing()
	if !marked.Declared() || !marked.IsFree() {
		t.Fatalf("marked zero must be declared and free: %+v", marked)
	}

	// Re-encoding writes the marker back on declared cards and serializes
	// no pricing at all for undeclared ones.
	enc := encodeProvider(g)
	pricingOf := func(id string) *pricingRecord {
		t.Helper()
		for _, mr := range enc.Models {
			if mr.ID == id {
				return mr.Pricing
			}
		}
		t.Fatalf("encoded model %q missing", id)
		return nil
	}
	if pr := pricingOf("marked-zero"); pr == nil || !pr.Declared || pr.InputPerM != 0 || pr.OtherCharges {
		t.Fatalf("marked zero must re-encode its declaration: %+v", pr)
	}
	if pr := pricingOf("legacy-positive"); pr == nil || !pr.Declared || pr.InputPerM != 15 {
		t.Fatalf("legacy card must re-encode declared with its rates: %+v", pr)
	}
	for _, id := range []string{"absent", "unmarked-zero"} {
		if pr := pricingOf(id); pr != nil {
			t.Fatalf("%s must not serialize pricing: %+v", id, pr)
		}
	}
}

// The per-request rate media calls bill survives the provider record:
// records written before the field existed read it as undeclared (nil),
// never as free, and a stored rate round-trips.
func TestPricingRecordRequestRate(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[
		{"id":"old","pricing":{"declared":true,"inputPerM":0,"outputPerM":0,"cacheReadPerM":0,"cacheWritePerM":0,"otherCharges":true}},
		{"id":"priced","pricing":{"declared":true,"inputPerM":0,"outputPerM":0,"cacheReadPerM":0,"cacheWritePerM":0,"otherCharges":true,"requestRate":0.05}}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	old, ok := g.Model("old")
	if !ok {
		t.Fatal("model old missing")
	}
	if rr := old.Pricing().RequestRate(); rr != nil {
		t.Fatalf("old record RequestRate = %v, want nil", *rr)
	}
	priced, ok := g.Model("priced")
	if !ok {
		t.Fatal("model priced missing")
	}
	rr := priced.Pricing().RequestRate()
	if rr == nil || *rr != 0.05 {
		t.Fatalf("priced RequestRate = %v, want 0.05", rr)
	}
	enc := encodeProvider(g)
	for _, mr := range enc.Models {
		if mr.ID == "priced" && (mr.Pricing == nil || mr.Pricing.RequestRate == nil || *mr.Pricing.RequestRate != 0.05) {
			t.Fatalf("requestRate did not round-trip: %+v", mr.Pricing)
		}
		if mr.ID == "old" && mr.Pricing != nil && mr.Pricing.RequestRate != nil {
			t.Fatalf("old record gained a requestRate: %+v", mr.Pricing.RequestRate)
		}
	}
}

type failingSecretDelete struct{}

func (failingSecretDelete) Get(context.Context, string) (string, error) { return "", nil }
func (failingSecretDelete) Set(context.Context, string, string) error   { return nil }
func (failingSecretDelete) Delete(context.Context, string) error {
	return errors.New("secret store unavailable")
}
func (failingSecretDelete) Close() error { return nil }

// Delete removes the record before its vault cleanup. If the cleanup
// fails, returning an error while the record is already gone makes the
// user retry a delete that can only answer 404. Either tolerate the
// orphaned vault entry or keep the record so the retry is meaningful.
func TestDeleteKeepsRecordWhenSecretCleanupFails(t *testing.T) {
	dir := t.TempDir()
	repo := NewProviderRepository(dir, failingSecretDelete{})
	g, err := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewAPIKeyCredential("secret:provider/g/api_key"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	err = repo.Delete(t.Context(), "g")
	if err == nil {
		return // tolerating the orphaned secret is the other safe outcome
	}
	if _, statErr := os.Stat(filepath.Join(dir, "g.json")); statErr != nil {
		t.Fatalf("delete reported failure after removing the record: %v", statErr)
	}
}

// Delete cleans the vault before removing the record. If the record
// removal then fails, the record remains with a dangling secret ref and
// can no longer be loaded. A delete failure must leave a usable record;
// cleanup order must not trade a transient filesystem error for a broken
// provider.
func TestDeleteKeepsRecordUsableWhenFileRemovalFails(t *testing.T) {
	dir := t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755); _ = secrets.Close() })
	repo := NewProviderRepository(dir, secrets)
	g, err := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewAPIKeyCredential("sk-live"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(t.Context(), "g"); err == nil {
		t.Fatal("delete succeeded despite a read-only directory")
	}
	if _, err := repo.Load(t.Context(), "g"); err != nil {
		t.Fatalf("failed delete left the record unusable: %v", err)
	}
}

type failingSecretStore struct{ drepo.SecretStore }

func (failingSecretStore) Get(context.Context, string) (string, error) {
	return "", errors.New("secret store bus down")
}

// A transient vault outage is an operational failure, not a corrupt
// provider. Inspect's contract says genuine I/O faults propagate; treating
// it as KeyResolved=false makes every provider appear broken during an
// outage and hides the real failure from the operator.
func TestInspectPropagatesSecretStoreOutage(t *testing.T) {
	dir := t.TempDir()
	repo := NewProviderRepository(dir, failingSecretStore{})
	g, err := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewAPIKeyCredential("secret:provider/g/api_key"))
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Inspect(t.Context(), "g"); err == nil {
		t.Fatal("secret store outage was reported as a broken record, not an error")
	}
}

// A supported-effort level this build does not know is dropped, not fatal:
// the catalog import already tolerates it, and a record written by a newer
// build must not take the whole provider down.
func TestDecodeDropsUnknownSupportedEffort(t *testing.T) {
	rec := providerRecord{
		ID: "or", Name: "OpenRouter", Style: "completion", Endpoint: "https://openrouter.ai/api/v1", Stream: true,
		Models: []modelRecord{{ID: "glm", SupportedEfforts: []string{"high", "ultra", "max"}}},
	}
	p, err := decodeProvider(rec, "")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := p.Model("glm")
	if !ok {
		t.Fatal("model missing after decode")
	}
	got := m.SupportedEfforts()
	if len(got) != 2 || got[0] != enum.EffortHigh || got[1] != enum.EffortMax {
		t.Fatalf("efforts = %v, want [high max]", got)
	}
}

// The aggregator a self-hosted provider runs round-trips; an unknown one
// on disk fails the record instead of hydrating as no aggregator, which
// would send its requests down another provider's surface.
func TestAggregatorRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("nine", "", "http://localhost:20128/v1", enum.StyleCompletion)
	if err := g.SetAggregator(enum.AggregatorNineRouter); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "nine")
	if err != nil || got.Aggregator() != enum.AggregatorNineRouter {
		t.Fatalf("aggregator %q %v", got.Aggregator(), err)
	}
	raw, _ := os.ReadFile(repo.(*ProviderRepository).file("nine"))
	if !strings.Contains(string(raw), `"aggregator": "9router"`) {
		t.Errorf("record %s", raw)
	}

	if err := os.WriteFile(repo.(*ProviderRepository).file("odd"),
		[]byte(`{"id":"odd","style":"completion","endpoint":"http://localhost:1/v1","stream":true,"aggregator":"litellm"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Load(t.Context(), "odd"); err == nil {
		t.Error("an unknown aggregator hydrated")
	}
}

// The provenance flag round-trips: an owner entry keeps its flag through
// save/load, and every written model carries the field explicitly —
// api included — so a later refresh can tell catalog imports apart.
func TestModelAddedByRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	owner, _ := entity.NewModel("manual")
	owner.SetAddedBy(enum.ModelOriginOwner)
	cataloged, _ := entity.NewModel("from-catalog") // api by default
	g.SetModels([]entity.Model{owner, cataloged})
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(repo.(*ProviderRepository).file("g"))
	if !strings.Contains(string(raw), `"addedBy": "owner"`) ||
		!strings.Contains(string(raw), `"addedBy": "api"`) {
		t.Fatalf("addedBy must be written for every model: %s", raw)
	}
	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]enum.ModelOrigin{
		"manual":       enum.ModelOriginOwner,
		"from-catalog": enum.ModelOriginAPI,
	} {
		m, ok := got.Model(id)
		if !ok || m.AddedBy() != want {
			t.Fatalf("%s addedBy = %q (found %v), want %q", id, m.AddedBy(), ok, want)
		}
	}
}

// A record written before the flag existed carries no addedBy — its
// models read as api, the provenance every entry of that era had.
func TestModelAddedByAbsentReadsAPI(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[{"id":"old"}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := g.Model("old")
	if !ok || m.AddedBy() != enum.ModelOriginAPI {
		t.Fatalf("legacy model addedBy = %q (found %v), want api", m.AddedBy(), ok)
	}
}

// An addedBy outside the known set is a corrupt record, not a value to
// guess at — the same rule every other enum field on the record follows.
func TestModelAddedByUnknownFailsDecode(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[{"id":"m","addedBy":"bogus"}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewProviderRepository(dir, nil).Load(t.Context(), "g"); err == nil {
		t.Fatal("unknown addedBy hydrated")
	}
}

// The usable window round-trips through the record: below the maximum when
// the catalog declares both, and standing alone when the maximum is unknown.
func TestModelUsableContextWindowRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	usable := 256_000
	capped, _ := entity.NewModel("capped")
	capped.SetContextWindow(1_000_000)
	capped.SetUsableContextWindow(&usable)
	alone, _ := entity.NewModel("alone")
	alone.SetUsableContextWindow(&usable)
	g.SetModels([]entity.Model{capped, alone})
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}

	raw, _ := os.ReadFile(repo.(*ProviderRepository).file("g"))
	if !strings.Contains(string(raw), `"usableContextWindow": 256000`) {
		t.Fatalf("usableContextWindow must be written: %s", raw)
	}

	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	cm, ok := got.Model("capped")
	if !ok {
		t.Fatal("capped model missing")
	}
	if v, has := cm.UsableContextWindow(); !has || v != usable {
		t.Fatalf("capped usable = (%d, %v), want (%d, true)", v, has, usable)
	}
	if cm.ContextWindow() != 1_000_000 {
		t.Fatalf("the maximum must round-trip unchanged: %d", cm.ContextWindow())
	}
	am, ok := got.Model("alone")
	if !ok {
		t.Fatal("alone model missing")
	}
	if v, has := am.UsableContextWindow(); !has || v != usable || am.ContextWindow() != 0 {
		t.Fatalf("alone usable = (%d, %v), window %d", v, has, am.ContextWindow())
	}
	if got := am.BudgetWindow(); got != usable {
		t.Fatalf("alone budget window = %d, want %d", got, usable)
	}
}

// A record written before the field existed carries no usableContextWindow;
// absent loads as unset, so budgeting follows the stored maximum as before.
func TestModelUsableContextWindowAbsentReadsUnset(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[{"id":"old","contextWindow":200000}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := g.Model("old")
	if !ok {
		t.Fatal("model missing")
	}
	if v, has := m.UsableContextWindow(); has {
		t.Fatalf("legacy record hydrated with usable=%d", v)
	}
	if got := m.BudgetWindow(); got != 200_000 {
		t.Fatalf("legacy budget window = %d, want the maximum", got)
	}
}

// A hand-edited record whose usable window cannot be honored — zero,
// negative, or above the maximum — hydrates as unset: the maximum still
// budgets instead of a total that starves or overruns the allowance.
func TestLoadNormalizesImpossibleUsableContextWindow(t *testing.T) {
	for name, body := range map[string]string{
		"zero":         `{"id":"m","contextWindow":200000,"usableContextWindow":0}`,
		"negative":     `{"id":"m","contextWindow":200000,"usableContextWindow":-1}`,
		"above window": `{"id":"m","contextWindow":200000,"usableContextWindow":400000}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[` + body + `]}`
			if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
				t.Fatal(err)
			}
			g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
			if err != nil {
				return // rejecting the record is also safe
			}
			m, ok := g.Model("m")
			if !ok {
				t.Fatal("model missing")
			}
			if v, has := m.UsableContextWindow(); has {
				t.Fatalf("impossible usable window hydrated: %d", v)
			}
			if got := m.BudgetWindow(); got != 200_000 {
				t.Fatalf("budget window = %d, want the maximum", got)
			}
		})
	}
}

// The balanceThresholds key is written only when the owner configured a
// pair: a provider without them emits no key at all, and the pair
// round-trips through Save/Load as the domain value.
func TestBalanceThresholdsSavedOnlyWhenSet(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("or", "n", "https://openrouter.ai/api", enum.StyleCompletion)
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(repo.(*ProviderRepository).file("or"))
	if strings.Contains(string(raw), "balanceThresholds") {
		t.Fatalf("unset thresholds wrote a record key: %s", raw)
	}

	bt, err := valueobject.NewBalanceThresholds("5", "1")
	if err != nil {
		t.Fatal(err)
	}
	g = g.WithBalanceThresholds(bt)
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(repo.(*ProviderRepository).file("or"))
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	pair, ok := doc["balanceThresholds"].(map[string]any)
	if !ok || pair["warn"] != "5" || pair["bad"] != "1" {
		t.Fatalf("set thresholds missing from record: %s", raw)
	}
	got, err := repo.Load(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	if got.BalanceThresholds() != bt {
		t.Fatalf("loaded thresholds = %+v, want %+v", got.BalanceThresholds(), bt)
	}
}

// A provider file written before the field existed loads with unset
// thresholds and no error — the absent key is the unset spelling.
func TestBalanceThresholdsLoadAbsentIsUnset(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if !g.BalanceThresholds().Unset() {
		t.Fatalf("pre-feature record thresholds = %+v, want unset", g.BalanceThresholds())
	}
}

// typeSource round-trips with the model record: a catalog-set type keeps
// its provenance across save/load, and a record written before the field
// existed — a type with no typeSource — reads as owner, the conservative
// provenance the refresh rule relies on.
func TestModelTypeSourceRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	cat, _ := entity.NewModel("cat-model")
	cat.SetModelType(enum.ModelTypeMusic)
	cat.SetTypeSource(enum.TypeSourceCatalog)
	own, _ := entity.NewModel("own-model")
	own.SetModelType(enum.ModelTypeVideo)
	own.SetTypeSource(enum.TypeSourceOwner)
	g.SetModels([]entity.Model{cat, own})
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]entity.Model{}
	for _, m := range got.Models() {
		byID[m.ID()] = m
	}
	if byID["cat-model"].TypeSource() != enum.TypeSourceCatalog ||
		byID["cat-model"].ModelType() != enum.ModelTypeMusic {
		t.Fatalf("catalog provenance lost: %q/%q", byID["cat-model"].ModelType(), byID["cat-model"].TypeSource())
	}
	if byID["own-model"].TypeSource() != enum.TypeSourceOwner {
		t.Fatalf("owner provenance lost: %q", byID["own-model"].TypeSource())
	}
}

func TestModelTypeSourceAbsentReadsOwner(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,
		"models":[{"id":"m","modelType":"music"},{"id":"n","modelType":"video","typeSource":"catalog"}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]entity.Model{}
	for _, m := range g.Models() {
		byID[m.ID()] = m
	}
	if byID["m"].TypeSource() != enum.TypeSourceOwner {
		t.Fatalf("pre-provenance record must read owner, got %q", byID["m"].TypeSource())
	}
	if byID["n"].TypeSource() != enum.TypeSourceCatalog {
		t.Fatalf("explicit catalog source not decoded: %q", byID["n"].TypeSource())
	}
}

// pricingSource round-trips with the model record: an owner-written card
// keeps its provenance across save/load, a catalog-filled or pre-feature
// record carries no key and reads as the catalog's — the refresh rule's
// "absent means catalog" half.
func TestModelPricingSourceRoundtrip(t *testing.T) {
	repo := newRepo(t)
	g, _ := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	own, _ := entity.NewModel("own-model")
	p, err := valueobject.NewPricing(1, 2, 0.1, 0.2, false)
	if err != nil {
		t.Fatal(err)
	}
	own.SetPricing(p)
	own.SetPricingOwned(true)
	cat, _ := entity.NewModel("cat-model")
	cat.SetPricing(p)
	g.SetModels([]entity.Model{own, cat})
	if err := repo.Save(t.Context(), &g); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]entity.Model{}
	for _, m := range got.Models() {
		byID[m.ID()] = m
	}
	if !byID["own-model"].PricingOwned() {
		t.Fatal("owner pricing provenance lost")
	}
	if byID["cat-model"].PricingOwned() {
		t.Fatal("catalog card must not read owner")
	}
}

func TestModelPricingSourceAbsentReadsCatalog(t *testing.T) {
	dir := t.TempDir()
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,
		"models":[{"id":"m","pricing":{"declared":true,"inputPerM":1,"outputPerM":2,"cacheReadPerM":0,"cacheWritePerM":0}},
			{"id":"n","pricing":{"declared":true,"inputPerM":1,"outputPerM":2,"cacheReadPerM":0,"cacheWritePerM":0},"pricingSource":"owner"}]}`
	if err := os.WriteFile(filepath.Join(dir, "g.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewProviderRepository(dir, nil).Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]entity.Model{}
	for _, m := range g.Models() {
		byID[m.ID()] = m
	}
	if byID["m"].PricingOwned() {
		t.Fatal("pre-provenance record must read catalog, got owner")
	}
	if !byID["n"].PricingOwned() {
		t.Fatal("explicit owner source not decoded")
	}
}

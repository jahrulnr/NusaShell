package entity

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestNewModel(t *testing.T) {
	if _, err := NewModel(""); err == nil {
		t.Fatal("expected error for empty id")
	}
	m, err := NewModel("claude-opus-4")
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if m.ID() != "claude-opus-4" {
		t.Fatalf("unexpected model: %+v", m)
	}
}

// Unset generation params must stay nil so adapters omit them from the wire.
func TestModelParamsPointerSemantics(t *testing.T) {
	m, _ := NewModel("m")
	if m.Temperature() != nil || m.MaxOutputTokens() != nil {
		t.Fatal("unset params must be nil")
	}
	zero := 0.0
	m.SetTemperature(&zero)
	if m.Temperature() == nil || *m.Temperature() != 0 {
		t.Fatal("explicit zero must be distinguishable from unset")
	}
}

func TestModelModalityPredicates(t *testing.T) {
	m, _ := NewModel("m")

	// Empty list = unknown catalog → fail open.
	if !m.AcceptsInput(enum.ModalityImage) {
		t.Fatal("empty modality list must fail open")
	}

	m.SetInputModalities([]enum.Modality{enum.ModalityText})
	if m.AcceptsInput(enum.ModalityImage) {
		t.Fatal("declared text-only model must reject image input")
	}
	if !m.AcceptsInput(enum.ModalityText) {
		t.Fatal("declared text model must accept text")
	}
}

func TestModelUnknownContextDefaults(t *testing.T) {
	m, _ := NewModel("m")
	if m.CompactionBudgetTokens(90) != 172_800 {
		t.Fatalf("unknown window budget = %d, want 192000*90%%", m.CompactionBudgetTokens(90))
	}
	if m.CompactionBudgetTokens(100) != 192_000 {
		t.Fatalf("unknown window cap = %d, want 192000", m.CompactionBudgetTokens(100))
	}
	custom, _ := NewModel("c")
	out := 32_000
	custom.SetMaxOutputTokens(&out)
	if custom.CompactionBudgetTokens(100) != 224_000 {
		t.Fatalf("custom max output budget = %d", custom.CompactionBudgetTokens(100))
	}
	d := m.ApplyUnknownContextDefaults()
	if d.ContextWindow() != DefaultUnknownContextWindow {
		t.Fatalf("context window = %d", d.ContextWindow())
	}
	if d.MaxOutputTokens() == nil || *d.MaxOutputTokens() != DefaultUnknownMaxOutputTokens {
		t.Fatalf("max output = %v", d.MaxOutputTokens())
	}
	if m.ContextWindow() != 0 {
		t.Fatal("defaults must not mutate the original catalog copy")
	}

	known, _ := NewModel("k")
	known.SetContextWindow(200_000)
	if known.CompactionBudgetTokens(100) != 136_000 {
		t.Fatalf("200k window input cap = %d, want 136000", known.CompactionBudgetTokens(100))
	}
	if known.CompactionBudgetTokens(90) != 122_400 {
		t.Fatalf("200k window budget = %d, want 136000*90%%", known.CompactionBudgetTokens(90))
	}
	wide, _ := NewModel("w")
	wide.SetContextWindow(400_000)
	if wide.CompactionBudgetTokens(90) != (400_000-DefaultUnknownMaxOutputTokens)*90/100 {
		t.Fatalf("wide window budget = %d", wide.CompactionBudgetTokens(90))
	}
	edge, _ := NewModel("e")
	edge.SetContextWindow(DefaultUnknownContextWindow)
	if edge.CompactionBudgetTokens(100) != DefaultUnknownContextWindow-DefaultUnknownMaxOutputTokens {
		t.Fatalf("a wide window reserves the reply too: %d", edge.CompactionBudgetTokens(100))
	}
}

// A declared output limit sizes the headroom the input allowance
// reserves — capped at the default so a provider ceiling cannot starve
// the input side. A request-level maxOutputTokens always wins: it is the
// ceiling actually sent.
func TestModelOutputReserve(t *testing.T) {
	declared, _ := NewModel("d")
	declared.SetContextWindow(65_536)
	declared.SetOutputLimit(16_384)
	if got := declared.CompactionBudgetTokens(100); got != 49_152 {
		t.Fatalf("declared output reserve: cap = %d, want 65536-16384", got)
	}

	over, _ := NewModel("o")
	over.SetContextWindow(200_000)
	over.SetOutputLimit(131_072) // provider ceiling above the default reserve
	if got := over.CompactionBudgetTokens(100); got != 136_000 {
		t.Fatalf("output limit must cap at the default reserve: %d, want 136000", got)
	}

	bound, _ := NewModel("b")
	bound.SetContextWindow(200_000)
	bound.SetOutputLimit(131_072)
	out := 8_000
	bound.SetMaxOutputTokens(&out)
	if got := bound.CompactionBudgetTokens(100); got != 192_000 {
		t.Fatalf("request param must win the reserve: %d, want 192000", got)
	}

	clamped, _ := NewModel("cl")
	clamped.SetContextWindow(200_000)
	clamped.SetOutputLimit(131_072)
	big := 200_000
	clamped.SetMaxOutputTokens(&big)
	if got := clamped.CompactionBudgetTokens(100); got != 68_928 {
		t.Fatalf("request must clamp to the declared ceiling: %d, want 68928", got)
	}

	starved, _ := NewModel("s")
	starved.SetContextWindow(100_000)
	starved.SetMaxOutputTokens(&big)
	if got := starved.CompactionBudgetTokens(100); got != 0 {
		t.Fatalf("reserve above the window clamps to zero: %d", got)
	}
}

// A usable window caps the total budgeting derives from without touching the
// catalog maximum: 256K of a 1M model budgets exactly like a 256K-max model,
// while every capacity read still sees 1M.
func TestModelUsableContextWindow(t *testing.T) {
	usable := 256_000
	wide, _ := NewModel("w")
	wide.SetContextWindow(1_000_000)
	wide.SetUsableContextWindow(&usable)

	if v, ok := wide.UsableContextWindow(); !ok || v != usable {
		t.Fatalf("usable = (%d, %v), want (%d, true)", v, ok, usable)
	}
	if got := wide.BudgetWindow(); got != usable {
		t.Fatalf("budget window = %d, want the usable %d", got, usable)
	}
	if got := wide.CompactionInputAllowance(); got != 192_000 {
		t.Fatalf("allowance = %d, want 256000-64000", got)
	}
	if got := wide.CompactionBudgetTokens(90); got != 172_800 {
		t.Fatalf("budget = %d, want 192000*90%%", got)
	}
	if got := wide.ContextWindow(); got != 1_000_000 {
		t.Fatalf("the maximum must not be rewritten: %d", got)
	}

	// With no known maximum, the usable window is the whole budgeting total —
	// better than the blind unknown-window fallback.
	unknown, _ := NewModel("u")
	unknown.SetUsableContextWindow(&usable)
	if got := unknown.BudgetWindow(); got != usable {
		t.Fatalf("unknown-max budget window = %d, want %d", got, usable)
	}
	if got := unknown.CompactionInputAllowance(); got != 192_000 {
		t.Fatalf("unknown-max allowance = %d, want 192000", got)
	}

	// The reply reserve still comes off the usable total, never the maximum.
	reserved, _ := NewModel("r")
	reserved.SetContextWindow(1_000_000)
	reserved.SetUsableContextWindow(&usable)
	out := 32_000
	reserved.SetMaxOutputTokens(&out)
	if got := reserved.CompactionInputAllowance(); got != 224_000 {
		t.Fatalf("reserve from usable = %d, want 224000", got)
	}

	// Clearing returns to today's numbers exactly.
	wide.SetUsableContextWindow(nil)
	if v, ok := wide.UsableContextWindow(); ok {
		t.Fatalf("clearing must read as unset, got %d", v)
	}
	if got := wide.CompactionBudgetTokens(90); got != (1_000_000-DefaultUnknownMaxOutputTokens)*90/100 {
		t.Fatalf("unset budget = %d, want the maximum's", got)
	}
	if got := wide.ContextWindow(); got != 1_000_000 {
		t.Fatalf("clearing must not touch the maximum: %d", got)
	}
}

func TestModelSupportsEffort(t *testing.T) {
	m, _ := NewModel("m")
	if !m.SupportsEffort(enum.EffortMax) {
		t.Fatal("undeclared list must fail open")
	}
	m.SetSupportedEfforts([]enum.Effort{enum.EffortLow, enum.EffortHigh})
	if m.SupportsEffort(enum.EffortMax) || !m.SupportsEffort(enum.EffortLow) {
		t.Fatal("declared list must gate effort choice")
	}
	if !m.SupportsEffort(enum.EffortDefault) {
		t.Fatal("unset effort always passes — nothing is sent")
	}
}

func TestModelFamilyVariant(t *testing.T) {
	m, _ := NewModel("z-ai/glm-5.2:free")
	m.SetCanonical("z-ai/glm-5.2-20260301")
	if m.Variant() != "free" {
		t.Fatalf("variant = %q, want free", m.Variant())
	}
	if m.Family() != "z-ai/glm-5.2" {
		t.Fatalf("family = %q, want z-ai/glm-5.2", m.Family())
	}
	alias, _ := NewModel("~z-ai/glm-flash-latest")
	alias.SetAliasOf("z-ai/glm-5.3-flash")
	if alias.Family() != "z-ai/glm-5.3-flash" {
		t.Fatalf("alias family = %q", alias.Family())
	}
	// Real catalogs pair "~" aliases with -MMDD targets while the target's
	// canonical carries -YYYYMMDD — both date conventions must collapse.
	dated, _ := NewModel("~deepseek/deepseek-flash-latest")
	dated.SetAliasOf("deepseek/deepseek-v4.1-flash-1017")
	if dated.Family() != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("-MMDD alias target must join its family: %q", dated.Family())
	}
	bare, _ := NewModel("deepseek-v4.1-flash")
	if bare.Variant() != "" || bare.Family() != "deepseek-v4.1-flash" {
		t.Fatalf("bare id: variant=%q family=%q", bare.Variant(), bare.Family())
	}
}

func TestModelWireStyle(t *testing.T) {
	m, _ := NewModel("m")
	// Unset inherits the provider's declared style.
	if m.Style() != "" || m.WireStyle(enum.StyleCompletion) != enum.StyleCompletion {
		t.Fatalf("unset must inherit: style=%q wire=%q", m.Style(), m.WireStyle(enum.StyleCompletion))
	}
	// An explicit pin beats the provider default — one mixed-protocol
	// endpoint then serves the model on its own surface.
	m.SetStyle(enum.StyleMessages)
	if m.WireStyle(enum.StyleCompletion) != enum.StyleMessages {
		t.Fatalf("override must win: %q", m.WireStyle(enum.StyleCompletion))
	}
	m.SetStyle("")
	if m.WireStyle(enum.StyleResponses) != enum.StyleResponses {
		t.Fatalf("clearing must restore the provider default: %q", m.WireStyle(enum.StyleResponses))
	}
}

func TestModelAddedBy(t *testing.T) {
	m, _ := NewModel("m")
	if m.AddedBy() != enum.ModelOriginAPI {
		t.Fatalf("new model must default to api provenance: %q", m.AddedBy())
	}
	m.SetAddedBy(enum.ModelOriginOwner)
	if m.AddedBy() != enum.ModelOriginOwner {
		t.Fatalf("addedBy not recorded: %q", m.AddedBy())
	}
	// A zero field — a record written before provenance existed — reads
	// as api, the flag every entry of that era effectively carried.
	if got := (Model{}).AddedBy(); got != enum.ModelOriginAPI {
		t.Fatalf("zero addedBy must read as api: %q", got)
	}
}

func TestModelEffort(t *testing.T) {
	m, _ := NewModel("m")
	if !m.Effort().IsUnset() {
		t.Fatal("default effort must be unset")
	}
	m.SetEffort(enum.EffortHigh)
	if m.Effort() != enum.EffortHigh || m.Effort().IsUnset() {
		t.Fatal("effort not recorded")
	}
}

// A media role takes a model of its own type: a declared type decides,
// and an undeclared one is judged by the modalities it declares.
func TestModelServesType(t *testing.T) {
	typed := func(mt enum.ModelType, in, out []enum.Modality) Model {
		m, _ := NewModel("m")
		m.SetModelType(mt)
		m.SetInputModalities(in)
		m.SetOutputModalities(out)
		return m
	}
	text := []enum.Modality{enum.ModalityText}
	image := []enum.Modality{enum.ModalityImage}
	audio := []enum.Modality{enum.ModalityAudio}
	for _, tc := range []struct {
		name string
		m    Model
		t    enum.ModelType
		want bool
	}{
		{"declared image serves image", typed(enum.ModelTypeImage, text, image), enum.ModelTypeImage, true},
		{"declared image does not serve video", typed(enum.ModelTypeImage, text, image), enum.ModelTypeVideo, false},
		{"chat model does not serve image", typed(enum.ModelTypeText, text, text), enum.ModelTypeImage, false},
		{"untyped image output serves image", typed("", text, image), enum.ModelTypeImage, true},
		{"untyped text output does not serve image", typed("", text, text), enum.ModelTypeImage, false},
		{"untyped audio out serves speech", typed("", text, audio), enum.ModelTypeSpeech, true},
		{"untyped text-and-audio out does not serve speech", typed("", text, []enum.Modality{enum.ModalityText, enum.ModalityAudio}), enum.ModelTypeSpeech, false},
		{"untyped audio-and-file out does not serve speech", typed("", text, []enum.Modality{enum.ModalityAudio, enum.ModalityFile}), enum.ModelTypeSpeech, false},
		{"untyped undeclared out still serves speech", typed("", text, nil), enum.ModelTypeSpeech, true},
		{"untyped audio in, text out serves transcription", typed("", audio, text), enum.ModelTypeTranscription, true},
		{"untyped text in does not serve transcription", typed("", text, text), enum.ModelTypeTranscription, false},
		{"undeclared everything stays open", typed("", nil, nil), enum.ModelTypeVideo, true},
		{"undeclared everything stays open for embedding", typed("", nil, nil), enum.ModelTypeEmbedding, true},
		{"text role delegates to ServesChat", typed(enum.ModelTypeImage, text, image), enum.ModelTypeText, false},
		{"declared rerank serves rerank", typed(enum.ModelTypeRerank, text, text), enum.ModelTypeRerank, true},
		{"untyped text model never serves rerank", typed("", text, text), enum.ModelTypeRerank, false},
		{"undeclared everything never serves rerank", typed("", nil, nil), enum.ModelTypeRerank, false},
		{"declared text does not serve rerank", typed(enum.ModelTypeText, text, text), enum.ModelTypeRerank, false},
		{"declared music serves music", typed(enum.ModelTypeMusic, text, audio), enum.ModelTypeMusic, true},
		{"declared music does not serve speech", typed(enum.ModelTypeMusic, text, audio), enum.ModelTypeSpeech, false},
		{"declared audio does not serve music", typed(enum.ModelTypeAudio, text, audio), enum.ModelTypeMusic, false},
		{"untyped audio output never serves music", typed("", text, audio), enum.ModelTypeMusic, false},
		{"undeclared everything never serves music", typed("", nil, nil), enum.ModelTypeMusic, false},
	} {
		if got := tc.m.ServesType(tc.t); got != tc.want {
			t.Errorf("%s: ServesType(%s) = %v, want %v", tc.name, tc.t, got, tc.want)
		}
	}
}

// HasAudioOutput answers only what the catalog declared: an audio output
// among the listed modalities, and false both for a list without audio
// and for the undeclared list AcceptsOutput fails open on.
func TestModelHasAudioOutput(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  []enum.Modality
		want bool
	}{
		{"audio alone", []enum.Modality{enum.ModalityAudio}, true},
		{"text and audio", []enum.Modality{enum.ModalityText, enum.ModalityAudio}, true},
		{"text alone", []enum.Modality{enum.ModalityText}, false},
		{"undeclared", nil, false},
	} {
		m, _ := NewModel("m")
		m.SetOutputModalities(tc.out)
		if got := m.HasAudioOutput(); got != tc.want {
			t.Errorf("%s: HasAudioOutput() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The prompt-cache lifetime is what the call itself requested on the surface
// it speaks, then what the model declares on any surface, then the lifetime
// the provider publishes for the endpoint and model, then the default. A
// completion call requests the TTL SentPromptCacheTTL admits, a messages call
// the ttl inside its cache_control option. The style is the wire style, so a
// model that inherits the provider's style (catalog style "") still resolves.
func TestPromptCacheLifetime(t *testing.T) {
	modelAs := func(id, ttl string, declared []string, cacheControl string) Model {
		m, err := NewModel(id)
		if err != nil {
			t.Fatal(err)
		}
		m.SetPromptCacheTTL(ttl)
		m.SetPromptCacheDeclared(declared)
		if cacheControl != "" {
			m.SetOptionalContent("messages.cache_control", cacheControl)
		}
		return m
	}
	model := func(ttl string, declared []string, cacheControl string) Model {
		return modelAs("m", ttl, declared, cacheControl)
	}
	for _, tc := range []struct {
		name         string
		m            Model
		style        enum.Style
		endpoint     string
		rejected     bool
		wantLifetime time.Duration
	}{
		{"completion sends the declared 1h", model("1h", []string{"5m", "1h"}, ""), enum.StyleCompletion, "", false, time.Hour},
		{"completion ttl the catalog does not declare sends nothing", model("1h", []string{"5m"}, ""), enum.StyleCompletion, "", false, DefaultPromptCacheLifetime},
		{"completion keeps the model's 1h when the configured ttl differs", model("5m", []string{"1h"}, ""), enum.StyleCompletion, "", false, time.Hour},
		{"completion keeps the model's 1h when no ttl is configured", model("", []string{"1h"}, ""), enum.StyleCompletion, "", false, time.Hour},
		{"several declared and none sent takes the shortest", model("", []string{"1h", "5m"}, ""), enum.StyleCompletion, "", false, 5 * time.Minute},
		{"completion ttl the provider refused sends nothing", model("1h", []string{"1h"}, ""), enum.StyleCompletion, "", true, DefaultPromptCacheLifetime},
		{"completion without a configured ttl sends nothing", model("", nil, ""), enum.StyleCompletion, "", false, DefaultPromptCacheLifetime},
		{"completion ttl outside the vocabulary sends nothing", model("2h", []string{"2h"}, ""), enum.StyleCompletion, "", false, DefaultPromptCacheLifetime},
		{"declared 30m times a completion call", model("30m", []string{"30m"}, ""), enum.StyleCompletion, "", false, 30 * time.Minute},
		{"declared 30m times a responses call", model("30m", []string{"30m"}, ""), enum.StyleResponses, "", false, 30 * time.Minute},
		{"declared 30m times a generatecontent call", model("30m", []string{"30m"}, ""), enum.StyleGenerateContent, "", false, 30 * time.Minute},
		{"declared 30m times a messages call without cache_control", model("30m", []string{"30m"}, ""), enum.StyleMessages, "", false, 30 * time.Minute},
		{"the owner's 5m beats the published 30m", modelAs("gpt-6.2-sol", "5m", []string{"5m"}, ""), enum.StyleCompletion, "https://api.openai.com/v1", false, 5 * time.Minute},
		{"nothing declared takes the published 30m", modelAs("gpt-6.2-sol", "", nil, ""), enum.StyleResponses, "https://api.openai.com/v1", false, 30 * time.Minute},
		{"rejected completion on an unknown host assumes the default", model("1h", []string{"1h"}, ""), enum.StyleCompletion, "https://example.com/v1", true, DefaultPromptCacheLifetime},
		{"rejected completion still takes deepseek's published 1h", model("1h", []string{"1h"}, ""), enum.StyleCompletion, "https://api.deepseek.com/v1", true, time.Hour},
		{"messages cache_control ttl 1h lives an hour", model("", nil, `{"type":"ephemeral","ttl":"1h"}`), enum.StyleMessages, "", false, time.Hour},
		{"messages cache_control without ttl assumes the default", model("", nil, `{"type":"ephemeral"}`), enum.StyleMessages, "", false, DefaultPromptCacheLifetime},
		{"messages cache_control ttl outside the requestable pair assumes the default", model("", nil, `{"type":"ephemeral","ttl":"24h"}`), enum.StyleMessages, "", false, DefaultPromptCacheLifetime},
		{"messages without cache_control keeps the declared 1h", model("", []string{"1h"}, ""), enum.StyleMessages, "", false, time.Hour},
		{"messages sends the configured 1h the model declares beside 5m", model("1h", []string{"5m", "1h"}, ""), enum.StyleMessages, "", false, time.Hour},
		{"messages whose cache_control was refused assumes the default", model("1h", []string{"1h"}, ""), enum.StyleMessages, "", true, DefaultPromptCacheLifetime},
		{"messages cache_control wins over the declaration", model("", []string{"1h"}, `{"type":"ephemeral"}`), enum.StyleMessages, "", false, DefaultPromptCacheLifetime},
		{"messages cache_control that is not an object assumes the default", model("", nil, "ephemeral"), enum.StyleMessages, "", false, DefaultPromptCacheLifetime},
		{"responses keeps the declared 1h", model("5m", []string{"1h"}, ""), enum.StyleResponses, "", false, time.Hour},
		{"responses without a declaration assumes the default", model("1h", nil, ""), enum.StyleResponses, "", false, DefaultPromptCacheLifetime},
		{"no style keeps the declared 1h", model("1h", []string{"1h"}, ""), "", "", false, time.Hour},
	} {
		if got := tc.m.PromptCacheLifetime(tc.style, tc.endpoint, tc.rejected); got != tc.wantLifetime {
			t.Errorf("%s: PromptCacheLifetime(%q, %q, %v) = %v, want %v", tc.name, tc.style, tc.endpoint, tc.rejected, got, tc.wantLifetime)
		}
	}
	for _, tc := range []struct {
		name     string
		m        Model
		rejected bool
		wantTTL  string
		wantOK   bool
	}{
		{"declared 1h is sent", model("1h", []string{"5m", "1h"}, ""), false, "1h", true},
		{"undeclared ttl is not sent", model("1h", []string{"5m"}, ""), false, "", false},
		{"refused option is not sent", model("1h", []string{"1h"}, ""), true, "", false},
		{"unset ttl is not sent", model("", nil, ""), false, "", false},
		{"ttl outside the vocabulary is not sent", model("2h", []string{"2h"}, ""), false, "", false},
		{"declared 30m is never sent", model("30m", []string{"30m"}, ""), false, "", false},
	} {
		if ttl, ok := tc.m.SentPromptCacheTTL(tc.rejected); ttl != tc.wantTTL || ok != tc.wantOK {
			t.Errorf("%s: SentPromptCacheTTL(%v) = (%q, %v), want (%q, %v)", tc.name, tc.rejected, ttl, ok, tc.wantTTL, tc.wantOK)
		}
	}
}

// The catalog refresh decides a stored type by its provenance: an empty
// type takes the catalog's and becomes catalog-sourced; a catalog-sourced
// type follows a changed catalog value; an owner-sourced or unprovenanced
// type is never rewritten; an empty catalog type clears nothing.
func TestApplyCatalogModelType(t *testing.T) {
	model := func(mt enum.ModelType, src enum.TypeSource) Model {
		m, _ := NewModel("m")
		m.SetModelType(mt)
		m.SetTypeSource(src)
		return m
	}
	for _, tc := range []struct {
		name        string
		stored      enum.ModelType
		source      enum.TypeSource
		catalog     enum.ModelType
		wantType    enum.ModelType
		wantSource  enum.TypeSource
		wantChanged bool
	}{
		{"empty takes catalog and becomes catalog-sourced", "", "", enum.ModelTypeMusic, enum.ModelTypeMusic, enum.TypeSourceCatalog, true},
		{"empty with catalog source still fills", "", enum.TypeSourceCatalog, enum.ModelTypeImage, enum.ModelTypeImage, enum.TypeSourceCatalog, true},
		{"empty catalog leaves empty", "", "", "", "", "", false},
		{"catalog-sourced follows a changed catalog type", enum.ModelTypeSpeech, enum.TypeSourceCatalog, enum.ModelTypeMusic, enum.ModelTypeMusic, enum.TypeSourceCatalog, true},
		{"catalog-sourced same type is unchanged", enum.ModelTypeMusic, enum.TypeSourceCatalog, enum.ModelTypeMusic, enum.ModelTypeMusic, enum.TypeSourceCatalog, false},
		{"empty catalog never clears a stored type", enum.ModelTypeMusic, enum.TypeSourceCatalog, "", enum.ModelTypeMusic, enum.TypeSourceCatalog, false},
		{"owner-sourced differs from catalog and is kept", enum.ModelTypeVideo, enum.TypeSourceOwner, enum.ModelTypeMusic, enum.ModelTypeVideo, enum.TypeSourceOwner, false},
		{"owner-sourced with empty catalog is kept", enum.ModelTypeVideo, enum.TypeSourceOwner, "", enum.ModelTypeVideo, enum.TypeSourceOwner, false},
		{"unprovenanced type reads as owner and is kept", enum.ModelTypeText, "", enum.ModelTypeMusic, enum.ModelTypeText, enum.TypeSourceOwner, false},
	} {
		m := model(tc.stored, tc.source)
		if got := m.ApplyCatalogModelType(tc.catalog); got != tc.wantChanged {
			t.Fatalf("%s: changed = %v, want %v", tc.name, got, tc.wantChanged)
		}
		if m.ModelType() != tc.wantType || m.TypeSource() != tc.wantSource {
			t.Fatalf("%s: type/source = %q/%q, want %q/%q", tc.name, m.ModelType(), m.TypeSource(), tc.wantType, tc.wantSource)
		}
	}
}

// IsFree is the declared card's verdict first — a declared zero card is
// free, a declared charge is not — and only an undeclared card falls back
// to the id's ":free"/"-free" suffix, case-insensitive. A suffix that is
// only part of a longer word ("free-model", "x-freeform", "x:free-high")
// is not the free tier spelling.
func TestModelIsFree(t *testing.T) {
	card := func(in, out, cr, cw float64, other bool) valueobject.Pricing {
		p, err := valueobject.NewPricing(in, out, cr, cw, other)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name    string
		id      string
		pricing *valueobject.Pricing
		want    bool
	}{
		{"declared zero card is free", "vendor/x", ptr(card(0, 0, 0, 0, false)), true},
		{"declared charge beats a free suffix", "vendor/x:free", ptr(card(1, 2, 0, 0, false)), false},
		{"declared other charge is not free", "vendor/x", ptr(card(0, 0, 0, 0, true)), false},
		{"undeclared :free suffix", "vendor/x:free", nil, true},
		{"undeclared -free suffix", "vendor/x-free", nil, true},
		{"undeclared uppercase suffix", "X-FREE", nil, true},
		{"free-model is not the suffix", "free-model", nil, false},
		{"x-freeform is not the suffix", "x-freeform", nil, false},
		{"x:free-high is not the suffix", "x:free-high", nil, false},
		{"plain id undeclared", "vendor/x", nil, false},
	} {
		m, err := NewModel(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if tc.pricing != nil {
			m.SetPricing(*tc.pricing)
		}
		if got := m.IsFree(); got != tc.want {
			t.Errorf("%s: IsFree = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// CachePings is the card's keep-warm math with one override: a free
// model has nothing to save, so it answers zero even when the declared
// card's arithmetic would not.
func TestModelCachePings(t *testing.T) {
	zero, err := valueobject.NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	paid, err := valueobject.NewPricing(3, 15, 0.3, 3.75, false)
	if err != nil {
		t.Fatal(err)
	}
	freeByID, err := NewModel("vendor/x-free")
	if err != nil {
		t.Fatal(err)
	}
	paidModel, err := NewModel("vendor/x")
	if err != nil {
		t.Fatal(err)
	}
	paidModel.SetPricing(paid)
	if got := freeByID.CachePings(); got != 0 {
		t.Fatalf("free-by-id pings = %d, want 0", got)
	}
	if got, want := paidModel.CachePings(), paid.CachePings(); got != want {
		t.Fatalf("paid pings = %d, want %d", got, want)
	}
	freeCard, err := NewModel("vendor/x")
	if err != nil {
		t.Fatal(err)
	}
	freeCard.SetPricing(zero)
	if got := freeCard.CachePings(); got != 0 {
		t.Fatalf("declared-free pings = %d, want 0", got)
	}
}

func ptr[T any](v T) *T { return &v }

// RefusingInput derives from a value copy, but the refused list must not
// share its backing array: once the list has spare capacity, two
// derivations from the same base each keep their own appended mod, and
// the base stays clean.
func TestRefusingInputDerivationsAreIndependent(t *testing.T) {
	base, err := NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	// Three refusals leave the slice at len 3 cap 4 — one spare slot, the
	// shape that lets a shared backing array leak between derivations.
	base = base.RefusingInput([]enum.Modality{enum.ModalityImage, enum.ModalityAudio, enum.ModalityVideo})
	withFile := base.RefusingInput([]enum.Modality{enum.ModalityFile})
	withText := base.RefusingInput([]enum.Modality{enum.ModalityText})
	if !withFile.RefusesInput(enum.ModalityFile) || withFile.RefusesInput(enum.ModalityText) {
		t.Fatalf("file derivation = file:%v text:%v", withFile.RefusesInput(enum.ModalityFile), withFile.RefusesInput(enum.ModalityText))
	}
	if !withText.RefusesInput(enum.ModalityText) || withText.RefusesInput(enum.ModalityFile) {
		t.Fatalf("text derivation = file:%v text:%v", withText.RefusesInput(enum.ModalityFile), withText.RefusesInput(enum.ModalityText))
	}
	for _, mod := range []enum.Modality{enum.ModalityFile, enum.ModalityText} {
		if base.RefusesInput(mod) {
			t.Fatalf("base model picked up refused modality %s", mod)
		}
	}
}

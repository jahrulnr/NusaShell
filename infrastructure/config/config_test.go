package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type testStore struct{}

func (testStore) Read(path string) ([]byte, error)          { return os.ReadFile(path) }
func (testStore) WriteAtomic(path string, raw []byte) error { return os.WriteFile(path, raw, 0o644) }
func (testStore) Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	return err == nil, err
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFileValuesWin(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":8,"max_turn_steps":3},"service":{"idle_timeout":"10s"}}`)); err != nil {
		t.Fatal(err)
	}
	if c.Conversation.MailboxCap != 8 || c.Conversation.MaxTurnStep != 3 {
		t.Fatalf("file values must win: %+v", c.Conversation)
	}
	if c.Service.IdleTimeout != Duration(10*time.Second) {
		t.Fatalf("duration must parse: %v", c.Service.IdleTimeout)
	}
	// Absent fields keep their tag default.
	if c.Service.HeaderTimeout != Duration(2*time.Minute) {
		t.Fatalf("absent field must take tag default: %v", c.Service.HeaderTimeout)
	}
}

func TestLoadZeroMeansDefault(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":0}}`)); err != nil {
		t.Fatal(err)
	}
	if c.Conversation.MailboxCap != 128 {
		t.Fatalf("explicit zero must fall back to tag default, got %d", c.Conversation.MailboxCap)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	var c Config
	// Unknown keys are rejected — a typo must fail loudly instead of
	// silently tuning nothing; comment-as-field leftovers are file
	// edits, not config.
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":8},"bogus":true}`)); err == nil {
		t.Fatal("top-level unknown key must fail")
	}
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":8,"typo":1}}`)); err == nil {
		t.Fatal("nested unknown key must fail")
	}
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":8}}`)); err != nil {
		t.Fatalf("known keys still load: %v", err)
	}
	if c.Conversation.MailboxCap != 8 {
		t.Fatalf("known key must still apply, got %d", c.Conversation.MailboxCap)
	}
}

func TestLoadRejectsMalformedJSON(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{nope`)); err == nil {
		t.Fatal("malformed JSON must fail")
	}
	if err := c.Load(testStore{}, writeConfig(t, `{"conversation":{"mailbox_cap":8}} {"extra":true}`)); err == nil {
		t.Fatal("trailing garbage must fail")
	}
	// More() only reports inside an open array/object — a stray closer
	// reads as "nothing more" to it, so the EOF check must catch it.
	for _, raw := range []string{`{"conversation":{}}}`, `{"conversation":{}}]`, `{"conversation":{}} extra`, `{"conversation":{}}42`} {
		if err := c.Load(testStore{}, writeConfig(t, raw)); err == nil {
			t.Fatalf("trailing %q must fail", raw)
		}
	}
}

func TestValidateRejectsNonObjectDocument(t *testing.T) {
	for _, raw := range []string{"null", "[]", `"text"`, "42"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := Validate([]byte(raw)); err == nil {
				t.Fatalf("%s must not be a valid config document", raw)
			}
		})
	}
}

func TestNormalizeClampsNegatives(t *testing.T) {
	c := Config{Conversation: ConversationConfig{MailboxCap: -1, MaxTurnStep: -5}}
	c.Normalize()
	if c.Conversation.MailboxCap != 128 || c.Conversation.MaxTurnStep != 512 {
		t.Fatalf("negatives must clamp to tag defaults, got %+v", c.Conversation)
	}
	s := ServiceConfig{IdleTimeout: -1}
	s.Normalize()
	if s.ConnectTimeout != Duration(15*time.Second) {
		t.Fatalf("zero connect timeout must use tag default, got %v", s.ConnectTimeout)
	}
	if s.IdleTimeout != Duration(90_000_000_000) {
		t.Fatalf("negative duration must clamp to tag default, got %v", s.IdleTimeout)
	}
}

func TestDurationMarshalEmitsHumanString(t *testing.T) {
	raw, err := json.Marshal(ServiceConfig{ConnectTimeout: Duration(15 * time.Second), HeaderTimeout: Duration(30 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"connect_timeout":"15s","header_timeout":"30s","idle_timeout":"0s"}` {
		t.Fatalf("marshal must emit the human string, got %s", raw)
	}
}

func TestLoadMissingFile(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Fatal("missing file must fail")
	}
}

func TestLoadRequiresStoreForFile(t *testing.T) {
	var c Config
	if err := c.Load(nil, "config.json"); err == nil {
		t.Fatal("non-empty config path requires a store")
	}
	if err := c.Load(nil, ""); err != nil {
		t.Fatalf("default config must not require a store: %v", err)
	}
}

func TestAppDefaultsOnNormalize(t *testing.T) {
	var c Config
	c.Normalize()
	if c.App.Name != "NusaShell" || c.App.Source != "https://github.com/jahrulnr/NusaShell" {
		t.Fatalf("App defaults not applied: %+v", c.App)
	}
}

func TestLoadEmptyPathYieldsDefaults(t *testing.T) {
	c := NewConfig()
	c.Conversation.MailboxCap = 1 // simulate a caller mutation
	if err := c.Load(testStore{}, ""); err != nil {
		t.Fatal(err)
	}
	if c.Conversation.MailboxCap != 1 {
		t.Fatal("empty path must not clobber set values")
	}
	c.Conversation.MailboxCap = 0
	if err := c.Load(testStore{}, ""); err != nil {
		t.Fatal(err)
	}
	if c.Conversation.MailboxCap != 128 {
		t.Fatal("empty path must still fill zero fields from tags")
	}
}

// Validate shares Load's strictness — a typo'd key fails instead of
// silently loading with defaults that tune nothing.
func TestValidateRejectsTypoKeys(t *testing.T) {
	// "prt" is a typo for "port"; "max_liness" for "max_lines".
	raw := []byte(`{"server":{"prt":1},"log":{"max_liness":5}}`)
	if _, err := Validate(raw); err == nil {
		t.Fatal("typo'd keys must fail validation — silently loading defaults means the setting tunes nothing")
	}
}

// The retired "tools" section released installs still carry in
// config.json must not stop a load — the key is dropped before
// decoding — while every other unknown key stays rejected.
func TestValidateDropsRetiredToolsSection(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{"tools":{"paths":[]}}`)); err != nil {
		t.Fatalf("retired tools section must not fail load: %v", err)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["tools"]; ok {
		t.Fatalf("loaded config still carries tools: %s", raw)
	}
	if _, err := Validate([]byte(`{"tools":{"paths":[]},"bogus":true}`)); err == nil {
		t.Fatal("an unknown key alongside the retired section must still fail")
	}
}

// The retired skills.review.max_iterations leaf — the review pass's own
// step cap, gone now that review rooms run under conversation.max_turn_steps
// — must not stop a load either, while the review section's live keys and
// the shared step cap decode untouched. Load never rewrites the file, so
// the leaf stays on disk until the owner's next `config set` prunes it.
func TestLoadDropsRetiredReviewMaxIterations(t *testing.T) {
	path := writeConfig(t, `{"conversation":{"max_turn_steps":40},"skills":{"review":{"max_iterations":12,"cadence":9,"budget_percent":55}}}`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err := c.Load(testStore{}, path); err != nil {
		t.Fatalf("retired review leaf must not fail load: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("Load rewrote the config file — the retired leaf must be dropped in memory only")
	}
	if c.Conversation.MaxTurnStep != 40 {
		t.Fatalf("shared max_turn_steps = %d, want the file's 40", c.Conversation.MaxTurnStep)
	}
	r := c.Skills.Review
	if r.Cadence == nil || *r.Cadence != 9 || r.BudgetPercent != 55 {
		t.Fatalf("review siblings = %+v, want cadence 9 and budget 55 kept", r)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "max_iterations") {
		t.Fatalf("loaded config still carries max_iterations: %s", raw)
	}
	// Only the exact retired path is dropped: a near-miss leaf or any
	// other unknown key inside review still fails the strict decode.
	for _, body := range []string{
		`{"skills":{"review":{"max_iterations":12,"bogus":1}}}`,
		`{"skills":{"review":{"max_iterations2":12}}}`,
		`{"skills":{"review2":{"max_iterations":12}}}`,
	} {
		if _, err := Validate([]byte(body)); err == nil {
			t.Fatalf("%s must fail — only skills.review.max_iterations is retired", body)
		}
	}
}

// The retired top-level "symbols" section — the symbol_map record's
// tuning, gone with the feature (#184) — must not stop a load: released
// installs' config.json files still carry it. The whole section drops,
// siblings decode untouched, and the file itself is never rewritten.
func TestLoadDropsRetiredSymbolsSection(t *testing.T) {
	path := writeConfig(t, `{"symbols":{"budget_tokens":900,"workers":2,"max_file_bytes":4096,"include_tests":true},"storage":{"dir":"/tmp/ns-retired-symbols"}}`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c Config
	if err := c.Load(testStore{}, path); err != nil {
		t.Fatalf("retired symbols section must not fail load: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("Load rewrote the config file — the retired section must be dropped in memory only")
	}
	if c.Storage.Dir != "/tmp/ns-retired-symbols" {
		t.Fatalf("storage.dir = %q, want the file's value kept", c.Storage.Dir)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"symbols"`) {
		t.Fatalf("loaded config still carries symbols: %s", raw)
	}
	// Only the exact retired key drops: a near-miss or any other unknown
	// top-level key still fails the strict decode.
	for _, body := range []string{
		`{"symbols2":{}}`,
		`{"symbol":{}}`,
		`{"symbolsx":{"budget_tokens":1}}`,
	} {
		if _, err := Validate([]byte(body)); err == nil {
			t.Fatalf("%s must fail — only symbols is retired", body)
		}
	}
}

// storage.dir "~" expands to the user's home — otherwise
// "dir": "~/nusashell" lands in a literal "~" directory under the CWD.
func TestValidateExpandsHomeDir(t *testing.T) {
	c, err := Validate([]byte(`{"storage":{"dir":"~/nusashell"}}`))
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home in test env")
	}
	if c.Storage.Dir != home+"/nusashell" {
		t.Fatalf("dir = %q, want %q", c.Storage.Dir, home+"/nusashell")
	}
}

// The threads, chat, and utility roles may name an agent or a provider,
// not both; the other roles call a model directly and refuse an agent.
// A provider without a model is not assigned.
func TestValidateModelRoles(t *testing.T) {
	c, err := Validate([]byte(`{"models":{"threads":{"agent":"codex"},"chat":{"agent":" claude "},"utility":{"provider":"or","model":"m"},"image":{"provider":"or"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Threads.Agent != "codex" || c.Models.Chat.Agent != "claude" || !c.Models.Chat.Assigned() || !c.Models.Utility.Assigned() || c.Models.Image.Assigned() {
		t.Fatalf("roles = %+v", c.Models)
	}
	for _, raw := range []string{
		`{"models":{"chat":{"agent":"claude","provider":"or"}}}`,
		`{"models":{"threads":{"agent":"claude","provider":"or"}}}`,
		`{"models":{"utility":{"agent":"claude","provider":"or"}}}`,
		`{"models":{"speech":{"agent":"claude"}}}`,
		`{"models":{"rerank":{"agent":"claude"}}}`,
	} {
		if _, err := Validate([]byte(raw)); err == nil {
			t.Fatalf("%s must fail validation", raw)
		}
	}
}

// The music role is a provider and model pair like the other media
// roles: off until assigned, and it takes no agent, effort, or fusion.
func TestValidateModelRoleMusic(t *testing.T) {
	c, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Music.Assigned() {
		t.Fatalf("music role must default off: %+v", c.Models.Music)
	}
	c, err = Validate([]byte(`{"models":{"music":{"provider":" or ","model":" google/lyria-3-pro-preview "}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Music.Provider != "or" || c.Models.Music.Model != "google/lyria-3-pro-preview" || !c.Models.Music.Assigned() {
		t.Fatalf("music role = %+v", c.Models.Music)
	}
	for _, raw := range []string{
		`{"models":{"music":{"agent":"claude"}}}`,
		`{"models":{"music":{"provider":"or","model":"m","effort":"high"}}}`,
		`{"models":{"music":{"fusion":"pair"}}}`,
	} {
		if _, err := Validate([]byte(raw)); err == nil {
			t.Fatalf("%s must fail validation", raw)
		}
	}
}

// Utility is the one app job an agent may serve: the agent alone, or the
// agent with a model pick on the same leaf. Its provider pair stays the
// alternative, and fusion and effort remain threads-only.
func TestValidateModelRoleUtilityAgent(t *testing.T) {
	for _, raw := range []string{
		`{"models":{"utility":{"agent":"claude"}}}`,
		`{"models":{"utility":{"agent":" claude ","model":" sonnet "}}}`,
	} {
		c, err := Validate([]byte(raw))
		if err != nil {
			t.Fatalf("%s must validate: %v", raw, err)
		}
		if c.Models.Utility.Agent == "" || !c.Models.Utility.Assigned() || c.Models.Utility.Kind() != enum.RuntimeAgent {
			t.Fatalf("%s: utility role = %+v", raw, c.Models.Utility)
		}
	}
	c, err := Validate([]byte(`{"models":{"utility":{"agent":"claude","model":"sonnet"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Utility.Model != "sonnet" {
		t.Fatalf("agent model pick lost: %+v", c.Models.Utility)
	}
	for _, raw := range []string{
		`{"models":{"utility":{"agent":"claude","provider":"or","model":"m"}}}`,
		`{"models":{"utility":{"agent":"claude","effort":"high"}}}`,
		`{"models":{"utility":{"fusion":"pair"}}}`,
	} {
		if _, err := Validate([]byte(raw)); err == nil {
			t.Fatalf("%s must fail validation", raw)
		}
	}
}

// A role's effort applies only when the role names a model: an agent
// carries its own effort, the non-text roles never take one, and a level
// outside the enum is rejected.
func TestValidateModelRoleEffort(t *testing.T) {
	c, err := Validate([]byte(`{"models":{"threads":{"provider":"or","model":"m","effort":" max "},"chat":{"provider":"or","model":"m","effort":"medium"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Threads.Effort != enum.EffortMax || c.Models.Chat.Effort != enum.EffortMedium {
		t.Fatalf("efforts = %q/%q", c.Models.Threads.Effort, c.Models.Chat.Effort)
	}
	for _, raw := range []string{
		`{"models":{"threads":{"provider":"or","model":"m","effort":"ultra"}}}`,
		`{"models":{"threads":{"agent":"claude","effort":"high"}}}`,
		`{"models":{"threads":{"effort":"high"}}}`,
		`{"models":{"utility":{"provider":"or","model":"m","effort":"high"}}}`,
		`{"models":{"rerank":{"provider":"or","model":"m","effort":"high"}}}`,
	} {
		if _, err := Validate([]byte(raw)); err == nil {
			t.Fatalf("%s must fail validation", raw)
		}
	}
}

// A fusion is the threads role's third binding: it stands alone — no agent,
// provider, model, or real effort beside it — and no other role names one.
// "default" effort is unset, so it may sit beside a fusion.
func TestValidateModelRoleFusion(t *testing.T) {
	c, err := Validate([]byte(`{"models":{"threads":{"fusion":" pair "}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Threads.Fusion != "pair" || !c.Models.Threads.Assigned() || c.Models.Threads.Kind() != "" {
		t.Fatalf("threads role = %+v", c.Models.Threads)
	}
	if _, err := Validate([]byte(`{"models":{"threads":{"fusion":"pair","effort":"default"}}}`)); err != nil {
		t.Fatalf("fusion with an unset effort must validate: %v", err)
	}
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{`{"models":{"threads":{"fusion":"pair","agent":"claude"}}}`, []string{"models.threads.fusion", "models.threads.agent"}},
		{`{"models":{"threads":{"fusion":"pair","provider":"or"}}}`, []string{"models.threads.fusion", "models.threads.provider"}},
		{`{"models":{"threads":{"fusion":"pair","model":"m"}}}`, []string{"models.threads.fusion", "models.threads.model"}},
		{`{"models":{"threads":{"fusion":"pair","effort":"high"}}}`, []string{"models.threads.fusion", "models.threads.effort"}},
		{`{"models":{"chat":{"fusion":"pair"}}}`, []string{"models.chat.fusion"}},
		{`{"models":{"utility":{"fusion":"pair"}}}`, []string{"models.utility.fusion"}},
	} {
		_, err := Validate([]byte(tc.raw))
		if err == nil {
			t.Fatalf("%s must fail validation", tc.raw)
		}
		for _, want := range tc.want {
			if !strings.Contains(apperror.As(err).Caused(), want) {
				t.Fatalf("%s: error %q does not name %q", tc.raw, apperror.As(err).Caused(), want)
			}
		}
	}
}

// The worker role is what an ephemeral worker spawn resolves to when
// nothing names a runtime: a provider and model with an optional effort —
// never an agent or a fusion, because the read envelope bounds only the
// harness tool surface. Unassigned is the shipped state, so a config that
// predates the role loads with it empty.
func TestValidateModelRoleWorker(t *testing.T) {
	for _, raw := range []string{
		`{"models":{"worker":{"provider":"p","model":"m"}}}`,
		`{"models":{"worker":{"provider":"p","model":"m","effort":"low"}}}`,
		`{"models":{"worker":{"effort":"default"}}}`,
	} {
		if _, err := Validate([]byte(raw)); err != nil {
			t.Fatalf("%s must validate: %v", raw, err)
		}
	}
	c, err := Validate([]byte(`{"models":{"worker":{"provider":" p ","model":" m ","effort":" high "}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Worker.Provider != "p" || c.Models.Worker.Model != "m" || c.Models.Worker.Effort != enum.EffortHigh || !c.Models.Worker.Assigned() {
		t.Fatalf("worker role = %+v", c.Models.Worker)
	}
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{`{"models":{"worker":{"agent":"a"}}}`, "models.worker takes a provider and model, not an agent; a worker runs on a provider runtime"},
		{`{"models":{"worker":{"fusion":"f"}}}`, "models.worker.fusion is only valid for models.threads"},
		{`{"models":{"worker":{"provider":"p","model":"m","effort":"bogus"}}}`, `models.worker.effort "bogus" is not a known effort`},
		{`{"models":{"worker":{"effort":"low"}}}`, "models.worker.effort needs a provider and model"},
	} {
		_, err := Validate([]byte(tc.raw))
		if err == nil {
			t.Fatalf("%s must fail validation", tc.raw)
		}
		if got, want := apperror.As(err).Caused(), "error 500: config load failed (caused by: "+tc.want+")"; got != want {
			t.Fatalf("%s: caused = %q, want %q", tc.raw, got, want)
		}
	}
	// The 0.2.0 shape carries no worker key at all.
	c, err = Validate([]byte(`{"models":{"threads":{"agent":"codex"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Models.Worker.Assigned() {
		t.Fatalf("worker role must default unassigned: %+v", c.Models.Worker)
	}
}

// Compaction starts well short of the window: the estimate counts characters
// and a flat figure per attachment, and a fold begun late has little room.
func TestCompactBudgetDefaultsToEightyPercent(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{}`)); err != nil {
		t.Fatal(err)
	}
	if c.Conversation.CompactBudgetPct != 80 {
		t.Fatalf("compact_budget_pct = %d, want 80", c.Conversation.CompactBudgetPct)
	}
}

func TestAgentIdleTimeoutDefaultsToFiveMinutes(t *testing.T) {
	if got := NewConfig().Agents.IdleTimeout; got != Duration(5*time.Minute) {
		t.Fatalf("default = %v", got)
	}
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{"agents":{"idle_timeout":"20m"}}`)); err != nil {
		t.Fatal(err)
	}
	if c.Agents.IdleTimeout != Duration(20*time.Minute) {
		t.Fatalf("file value lost: %v", c.Agents.IdleTimeout)
	}
	// Zero and negative values are unconfigured, as for every deadline.
	for _, body := range []string{`{"agents":{"idle_timeout":"0s"}}`, `{"agents":{"idle_timeout":"-3m"}}`} {
		var c Config
		if err := c.Load(testStore{}, writeConfig(t, body)); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if c.Agents.IdleTimeout != Duration(5*time.Minute) {
			t.Fatalf("%s: got %v, want the default", body, c.Agents.IdleTimeout)
		}
	}
}

// The server looks for idle processes once a minute, so a shorter timeout
// is refused rather than quietly rounded.
func TestAgentIdleTimeoutHasAFloor(t *testing.T) {
	var c Config
	err := c.Load(testStore{}, writeConfig(t, `{"agents":{"idle_timeout":"30s"}}`))
	if err == nil || !strings.Contains(apperror.As(err).Caused(), "agents.idle_timeout must be at least 1m0s") {
		t.Fatalf("err = %v", err)
	}
	if err := c.Load(testStore{}, writeConfig(t, `{"agents":{"idle_timeout":"1m"}}`)); err != nil {
		t.Fatalf("the floor itself must be allowed: %v", err)
	}
}

// conversation.prompt_cache_ttl admits exactly the contract's vocabulary: the
// zero value (off) and the two tokens. Anything else is a typo the owner would
// never see take effect, so it fails validation instead of being ignored.
func TestPromptCacheTTLIsAClosedVocabulary(t *testing.T) {
	good := []string{"", "5m", "1h", ` 5m `}
	for _, ttl := range good {
		doc := `{"conversation":{"prompt_cache_ttl":"` + ttl + `"}}`
		cfg, err := Validate([]byte(doc))
		if err != nil {
			t.Fatalf("%q must validate: %v", ttl, err)
		}
		if want := strings.TrimSpace(ttl); cfg.Conversation.PromptCacheTTL != want {
			t.Fatalf("%q normalized to %q, want %q", ttl, cfg.Conversation.PromptCacheTTL, want)
		}
	}
	for _, ttl := range []string{"30m", "1d", "5", "1H"} {
		doc := `{"conversation":{"prompt_cache_ttl":"` + ttl + `"}}`
		if _, err := Validate([]byte(doc)); err == nil {
			t.Fatalf("%q must fail validation", ttl)
		} else if cause := apperror.As(err).Caused(); !strings.Contains(cause, "prompt_cache_ttl") {
			t.Fatalf("%q error does not name the key: %v", ttl, err)
		}
	}
}

// conversation.idle_compact* defaults the idle fold on with a one-minute
// lead and a 32k-token floor; the lead has a 30s floor, the switch is a
// closed "on"/"off" vocabulary, and a negative token floor falls back to
// the default rather than disabling the fold.
func TestIdleCompactDefaultsAndValidation(t *testing.T) {
	cfg, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Conversation
	if c.IdleCompact != "on" || c.IdleCompactLead != Duration(60*time.Second) || c.IdleCompactMinTokens != 32000 {
		t.Fatalf("zero config must default to on/60s/32000, got %+v", c)
	}

	cfg, err = Validate([]byte(`{"conversation":{"idle_compact_lead":"10s"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Conversation.IdleCompactLead; got != Duration(30*time.Second) {
		t.Fatalf("a 10s lead must rise to the 30s floor, got %v", got)
	}

	cfg, err = Validate([]byte(`{"conversation":{"idle_compact":"off"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Conversation.IdleCompact; got != "off" {
		t.Fatalf("off must stay off, got %q", got)
	}

	if _, err := Validate([]byte(`{"conversation":{"idle_compact":"maybe"}}`)); err == nil {
		t.Fatal("idle_compact must reject a value outside on/off")
	} else if cause := apperror.As(err).Caused(); !strings.Contains(cause, `conversation.idle_compact "maybe" is not a value — the admitted tokens are "on", "off"`) {
		t.Fatalf("unexpected validation error: %q", cause)
	}

	cfg, err = Validate([]byte(`{"conversation":{"idle_compact_min_tokens":-5}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Conversation.IdleCompactMinTokens; got != 32000 {
		t.Fatalf("a negative floor must take the default, got %d", got)
	}
}

// conversation.cache_keep_alive defaults on and shares idle_compact's
// closed "on"/"off" vocabulary — it pings instead of folding, so it must
// not inherit IdleCompact's switch.
func TestCacheKeepAliveDefaultsAndValidation(t *testing.T) {
	cfg, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Conversation.CacheKeepAlive; got != "on" {
		t.Fatalf("zero config must default cache_keep_alive to on, got %q", got)
	}

	cfg, err = Validate([]byte(`{"conversation":{"cache_keep_alive":"off"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Conversation.CacheKeepAlive; got != "off" {
		t.Fatalf("off must stay off, got %q", got)
	}

	if _, err := Validate([]byte(`{"conversation":{"cache_keep_alive":"maybe"}}`)); err == nil {
		t.Fatal("cache_keep_alive must reject a value outside on/off")
	} else if cause := apperror.As(err).Caused(); !strings.Contains(cause, `conversation.cache_keep_alive "maybe" is not a value — the admitted tokens are "on", "off"`) {
		t.Fatalf("unexpected validation error: %q", cause)
	}
}

// conversation.auto_continue_window shipped in 0.2.0 and was removed when
// the crash-loop budget replaced the window: a released install's file may
// still carry the key, and strict decoding must drop it rather than refuse
// to boot — while a typo'd key still is.
func TestAutoContinueWindowRetired(t *testing.T) {
	cfg, err := Validate([]byte(`{"conversation":{"auto_continue_window":"30m","auto_continue":true}}`))
	if err != nil {
		t.Fatalf("the retired window key must be dropped, not refused: %v", err)
	}
	if !cfg.Conversation.AutoContinue {
		t.Fatal("dropping the retired key must not disturb its neighbours")
	}

	if _, err := Validate([]byte(`{"conversation":{"auto_continue_windoo":"30m"}}`)); err == nil {
		t.Fatal("an unknown key that is not the retired one must still be refused")
	}
}

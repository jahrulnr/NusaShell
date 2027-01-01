package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type Config struct {
	App           App                 `json:"-"`
	Server        ServerConfig        `json:"server"`
	Conversation  ConversationConfig  `json:"conversation"`
	Service       ServiceConfig       `json:"service"`
	Agents        AgentsConfig        `json:"agents"`
	Storage       StorageConfig       `json:"storage"`
	Log           LogConfig           `json:"log"`
	Models        ModelsConfig        `json:"models"`
	Media         MediaConfig         `json:"media"`
	Notifications NotificationsConfig `json:"notifications"`
	Memory        MemoryConfig        `json:"memory"`
	Search        SearchConfig        `json:"search"`
	Skills        SkillsConfig        `json:"skills"`
	WebSearch     WebSearchConfig     `json:"websearch"`
	Browser       BrowserConfig       `json:"browser"`
	Boss          BossConfig          `json:"boss"`
	Chats         ChatsConfig         `json:"chats"`
	Automation    AutomationConfig    `json:"automation"`
	Leaderboard   LeaderboardConfig   `json:"leaderboard"`
	Terminal      TerminalConfig      `json:"terminal"`
	Computer      ComputerConfig      `json:"computer"`
	Llama         LlamaConfig         `json:"llama"`
}

// Normalize runs each section's normalization — invalid values clamp to
// unconfigured, zeros fill from `default` tags.
func (c *Config) Normalize() {
	ApplyDefaults(&c.App)
	c.Server.Normalize()
	c.Conversation.Normalize()
	c.Service.Normalize()
	c.Agents.Normalize()
	c.Storage.Normalize()
	c.Log.Normalize()
	c.Models.Normalize()
	c.Media.Normalize()
	c.Notifications.Normalize()
	c.Memory.Normalize()
	c.Search.Normalize()
	c.Skills.Normalize()
	c.WebSearch.Normalize()
	c.Browser.Normalize()
	c.Boss.Normalize()
	c.Chats.Normalize()
	c.Automation.Normalize()
	c.Leaderboard.Normalize()
	c.Terminal.Normalize()
	c.Computer.Normalize()
	c.Llama.Normalize()
}

// NewConfig returns the defaults — scalar tunables read their `default`
// struct tags, while section normalizers fill compound values such as
// server host lists.
func NewConfig() Config {
	var c Config
	c.Normalize()
	// The schema document carries the effort leaves the model roles accept,
	// so `config set models.threads.effort` resolves: leaves that are only
	// present once set cannot be typed or validated. A file keeps them out
	// until the owner picks one (omitempty) — zero effort means the model's
	// own default, then the provider's.
	c.Models.Threads.Effort = enum.EffortDefault
	c.Models.Chat.Effort = enum.EffortDefault
	// The events leaves are per-category switches that only exist once the
	// owner turns one off; the schema document still carries every category
	// so `config set notifications.events.<category>` resolves. A file
	// written without them keeps the map empty — absent means on.
	c.Notifications.Events = make(map[string]string, len(enum.NotificationCategories()))
	for _, category := range enum.NotificationCategories() {
		c.Notifications.Events[string(category)] = "on"
	}
	return c
}

// Load reads the JSON config file. A non-empty path replaces c entirely:
// file values win, every field left unset — absent or an explicit zero —
// falls back to its `default` tag, and unknown keys or trailing garbage
// are rejected so a typo fails loudly instead of silently tuning
// nothing. An empty path skips the file and only normalizes c in place —
// values already set survive — which keeps the
// Load(os.Getenv("CONFIG_PATH")) pattern safe.
func (c *Config) Load(store Store, path string) error {
	if path == "" {
		c.Normalize()
		return nil
	}
	if store == nil {
		return apperror.NewInternalError("config load failed", fmt.Errorf("config store is required"))
	}
	raw, err := store.Read(path)
	if err != nil {
		return apperror.NewInternalError("config load failed", err)
	}
	fresh, err := Validate(raw)
	if err != nil {
		return err
	}
	*c = fresh
	return nil
}

// Validate decodes one config document — unknown keys are rejected so a
// typo fails loudly instead of silently tuning nothing; malformed JSON,
// wrong types on known keys, and trailing garbage also fail — then
// normalizes. Callers mutating the file validate the candidate before it
// replaces the old one.
func Validate(raw []byte) (Config, error) {
	return validate(raw, true)
}

// ValidateLenient decodes the known subset of a document that may carry
// foreign keys — the editor's post-patch check: `config set`/`unset`
// intentionally operate on files holding leftovers and comment-as-field
// additions (the schema-ordered rewrite prunes them), so they validate
// leniently while Load and `config validate` stay strict.
func ValidateLenient(raw []byte) (Config, error) {
	return validate(raw, false)
}

func validate(raw []byte, strict bool) (Config, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Config{}, apperror.NewInternalError("config load failed", fmt.Errorf("config document must be a JSON object"))
	}
	if strict {
		raw = dropRetiredKeys(raw)
	}
	var fresh Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&fresh); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	// More() only reports inside an open array/object — a trailing `}` or
	// `]` slips through it. A second decode must hit io.EOF or the file
	// carries garbage past the document.
	if _, err := dec.Token(); err != io.EOF {
		return Config{}, apperror.NewInternalError("config load failed",
			fmt.Errorf("trailing data after the JSON document"))
	}
	fresh.Normalize()
	if err := fresh.Server.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Agents.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Memory.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Skills.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.WebSearch.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Notifications.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Models.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Conversation.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Boss.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Chats.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Automation.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Leaderboard.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	if err := fresh.Terminal.validate(); err != nil {
		return Config{}, apperror.NewInternalError("config load failed", err)
	}
	return fresh, nil
}

// retiredKeys names config keys a config.json may still carry after the
// feature that owned them was removed, as dotted paths from the document
// root. "tools" is the released-install case: daemons already wrote
// "tools":{"paths":[]}, the section is gone and nothing reads it, but
// config.json is owner-edited and outside the SQL migration path —
// strict-decoding that dead key would stop those daemons from booting.
// "symbols" is the same story for the
// symbol_map hydration record: released builds wrote the section and
// owners' files still carry it, but the feature is gone and nothing
// reads the key. "skills.improvement", "skills.catalog_max_bytes",
// "skills.review", and "skills.builder" were written by releases up to
// 0.2.1 for the skill review pass and the skill builder, which are gone.
// "terminal.memory.aggregate_fraction" is the same rolling
// development build story: it named the memory pool one workload's cap was
// reserved against. 0.2.0 wrote terminal.memory.per_job_max and
// terminal.memory.max_workloads; the count is gone, and the per-workload
// cap is dropped rather than reused because it is the wrong value for the
// total that terminal.memory.max bounds. "conversation.auto_continue_window"
// shipped in 0.2.0 and bounded how long after the cut an automatic
// continuation could run; the window measured the wrong dimension —
// downtime the harness was dead for is not staleness — and the crash-loop
// budget became the only bound. "models.worker" and "conversation.workers_max_*"
// shipped in 0.2.1 for the read-only workers a thread could spawn; fusions
// replaced them. Dropping the keys before the strict decode keeps every other
// unknown key rejected.
var retiredKeys = []string{"tools", "skills.improvement", "skills.catalog_max_bytes", "skills.review", "skills.builder", "symbols", "terminal.memory.aggregate_fraction", "terminal.memory.per_job_max", "terminal.memory.max_workloads", "conversation.auto_continue_window", "models.worker", "conversation.workers_max_concurrent", "conversation.workers_max_per_turn"}

// dropRetiredKeys removes retired keys from a config document ahead of
// strict decoding. A document that does not unmarshal as a JSON object is
// returned untouched so the decoder's own syntax and trailing-data errors
// still surface.
func dropRetiredKeys(raw []byte) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	changed := false
	for _, key := range retiredKeys {
		changed = dropKeyPath(doc, strings.Split(key, ".")) || changed
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}

// dropKeyPath deletes the leaf at path inside doc, re-marshaling each
// ancestor object it walks through. It reports whether a key was removed;
// a path that cannot be walked — a scalar where a section should be — is
// left alone so the strict decoder rejects it as before.
func dropKeyPath(doc map[string]json.RawMessage, path []string) bool {
	if len(path) == 1 {
		if _, ok := doc[path[0]]; !ok {
			return false
		}
		delete(doc, path[0])
		return true
	}
	raw, ok := doc[path[0]]
	if !ok {
		return false
	}
	var nested map[string]json.RawMessage
	if err := json.Unmarshal(raw, &nested); err != nil {
		return false
	}
	if !dropKeyPath(nested, path[1:]) {
		return false
	}
	out, err := json.Marshal(nested)
	if err != nil {
		return false
	}
	doc[path[0]] = out
	return true
}

// ApplyDefaults fills zero-valued fields from their `default` struct tag,
// recursing into nested sections. Only zero fields are filled — a set
// value is a choice, not a gap. A malformed tag is a programmer error and
// panics at the boundary, where it is caught immediately.
func ApplyDefaults(v any) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		panic("config: ApplyDefaults wants a pointer to a struct")
	}
	elem, rt := rv.Elem(), rv.Elem().Type()
	for i := range elem.NumField() {
		f, sf := elem.Field(i), rt.Field(i)
		if f.Kind() == reflect.Struct {
			ApplyDefaults(f.Addr().Interface())
			continue
		}
		if !f.CanSet() || !f.IsZero() {
			continue
		}
		tag, ok := sf.Tag.Lookup("default")
		if !ok {
			continue
		}
		switch {
		case f.Type() == reflect.TypeFor[Duration]():
			d, err := time.ParseDuration(tag)
			if err != nil {
				panic("config: bad default for " + sf.Name + ": " + tag)
			}
			f.SetInt(int64(d))
		case f.Type() == reflect.TypeFor[Bytes]():
			b, err := ParseBytes(tag)
			if err != nil {
				panic("config: bad default for " + sf.Name + ": " + tag)
			}
			f.SetInt(b)
		case f.Kind() >= reflect.Int && f.Kind() <= reflect.Int64:
			n, err := strconv.ParseInt(tag, 10, 64)
			if err != nil {
				panic("config: bad default for " + sf.Name + ": " + tag)
			}
			f.SetInt(n)
		case f.Kind() == reflect.Float32 || f.Kind() == reflect.Float64:
			f64, err := strconv.ParseFloat(tag, 64)
			if err != nil {
				panic("config: bad default for " + sf.Name + ": " + tag)
			}
			f.SetFloat(f64)
		case f.Kind() == reflect.String:
			f.SetString(tag)
		case f.Kind() == reflect.Bool:
			b, err := strconv.ParseBool(tag)
			if err != nil {
				panic("config: bad default for " + sf.Name + ": " + tag)
			}
			f.SetBool(b)
		}
	}
}

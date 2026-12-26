// Package setting owns the operator-facing view and mutation of the JSON
// config file — goclaw's "config show/set/validate" surface as a use case.
// The file holds tunables only; credentials never live here (they are
// SecretStore material referenced by providers). Changes apply to the file,
// so a running process picks them up on next start.
package setting

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// SettingApp validates and mutates settings through an injected config store.
type SettingApp struct {
	path  string
	store config.Store
	// serverGuard vets a write touching server.* leaves against the
	// candidate config — production wires the owner-password check;
	// nil skips it (file-only tooling, tests).
	serverGuard func(config.ServerConfig) error
	// mu serializes the read-modify-write in Set and Unset. The file is
	// one document, so two writers that both read before either writes
	// would each rewrite it from their own read and the later write
	// would drop the earlier key — atomic replacement prevents a torn
	// file, not a lost update. Reads stay lock-free: Path, Show, and
	// Validate see whichever whole document is current. Like the
	// provider mutex this is process-local; a concurrent `nusashell config
	// set` process writing the same file can still interleave.
	mu sync.Mutex
	// onChange announces a committed write; it fires after mu is released
	// so a listener that reads or writes settings cannot deadlock.
	onChange func()
}

// New binds the app to the resolved config path. An empty path means the
// process runs on tag defaults: Show still works, Set reports it has
// nowhere to write.
func New(store config.Store, path string) *SettingApp {
	return &SettingApp{path: path, store: store}
}

// Path reports the file the app edits — "" when running on defaults.
func (a *SettingApp) Path() string { return a.path }

// UseServerGuard installs the check run on the validated candidate
// config whenever a write touches server.* — under the same lock as the
// write itself, so the decision and the document never interleave.
func (a *SettingApp) UseServerGuard(guard func(config.ServerConfig) error) {
	a.serverGuard = guard
}

// OnChange registers the write notice; a nil fn leaves writes silent.
func (a *SettingApp) OnChange(fn func()) { a.onChange = fn }

func (a *SettingApp) changed() {
	if a.onChange != nil {
		a.onChange()
	}
}

// Show returns the effective config — file values merged over the
// `default` tags — as indented JSON. A missing file shows defaults.
func (a *SettingApp) Show() ([]byte, error) {
	cfg := config.NewConfig()
	if err := cfg.Load(a.store, a.path); err != nil {
		if a.path != "" && errors.Is(err, os.ErrNotExist) {
			return json.MarshalIndent(config.NewConfig(), "", "  ")
		}
		return nil, err
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// Validate reports whether the file decodes as a strict config document.
func (a *SettingApp) Validate() error {
	if a.path == "" {
		return errors.New("no config file configured (CONFIG_PATH unset)")
	}
	raw, err := a.store.Read(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return apperror.New(400, "no config file",
			fmt.Errorf("%s does not exist — run `config set` to create it", a.path))
	}
	if err != nil {
		return apperror.NewInternalError("config load failed", err)
	}
	_, err = config.Validate(raw)
	return err
}

// Set patches one dotted key — "service.idle_timeout" — and rewrites the
// file atomically. The path must resolve to a leaf in the config schema:
// typos fail instead of adding dead keys, and missing leaves are created
// so a sparse file can be filled in. The value decodes as a JSON literal
// (5, true, "2m") with bare text taken as a string; `null` is refused —
// `config unset` is the removal path. The written file carries the full
// document in schema order so what is stored is what Load computes.
func (a *SettingApp) Set(key, rawValue string) ([]byte, error) {
	return a.SetMany(map[string]string{key: rawValue})
}

// SetMany applies several keys as one write, under Set's rules: either
// every key lands or none does, so values that belong together (a
// provider and its model) are never stored half-changed.
//
// The document read, the patch, and the write are one critical section:
// a second writer runs against the first writer's result, never against
// the document it read before.
func (a *SettingApp) SetMany(values map[string]string) ([]byte, error) {
	if len(values) == 0 {
		return nil, apperror.New(400, "nothing to set", errors.New("no keys given"))
	}
	decoded := make(map[string]any, len(values))
	for key, rawValue := range values {
		schemaLeaf, err := schemaLeaf(key)
		if err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal([]byte(rawValue), &value); err != nil {
			value = rawValue // bare text is a string value
		}
		if value == nil {
			return nil, apperror.New(400, "refused null value",
				fmt.Errorf("config key %q: use `config unset` to remove a setting", key))
		}
		if jsonType(value) != jsonType(schemaLeaf) {
			example, _ := json.Marshal(schemaLeaf) // schema values came from JSON
			// The sentence belongs in the public message: the wire sends only
			// that, and "invalid value" alone leaves an API caller guessing
			// which leaf and which type. The cause repeats it for the log.
			detail := fmt.Sprintf("config key %q expects a %s value like %s",
				key, jsonType(schemaLeaf), string(example))
			return nil, apperror.New(400, "invalid value: "+detail, errors.New(detail))
		}
		decoded[key] = value
	}

	a.mu.Lock()
	raw, err := a.setMany(values, decoded)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a.changed()
	return raw, nil
}

// setMany is SetMany's read-modify-write, run under a.mu.
func (a *SettingApp) setMany(values map[string]string, decoded map[string]any) ([]byte, error) {
	doc, err := a.doc(true)
	if err != nil {
		return nil, err
	}
	for key, value := range decoded {
		node := doc
		segments := strings.Split(key, ".")
		for _, seg := range segments[:len(segments)-1] {
			next, ok := node[seg].(map[string]any)
			if !ok {
				if _, present := node[seg]; present {
					return nil, apperror.New(400, "invalid config file",
						fmt.Errorf("config file has a non-section value at %q — fix or remove it", seg))
				}
				next = map[string]any{}
				node[seg] = next
			}
			node = next
		}
		node[segments[len(segments)-1]] = value
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	// The edit tolerates foreign keys — the schema-ordered write prunes
	// them; a strict re-check would deadlock the file's own repair path.
	cfg, err := config.ValidateLenient(out)
	if err != nil {
		// The reason is about the owner's own input, so it goes in the
		// message they see: "config still invalid" alone says nothing.
		reason := causeOf(err)
		return nil, apperror.New(400, "config still invalid: "+reason.Error(),
			fmt.Errorf("after setting %s: %v", quotedKeys(values), reason))
	}
	if a.serverGuard != nil {
		for key := range values {
			if serverKey(key) {
				if err := a.serverGuard(cfg.Server); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	return a.write(cfg)
}

// quotedKeys names the keys of one write for a diagnostic, in order.
func quotedKeys(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, strconv.Quote(k))
	}
	slices.Sort(keys)
	return strings.Join(keys, ", ")
}

// Unset removes one dotted key — including unknown keys, which is the
// cleanup path for leftovers and comment-as-field additions. The result
// is validated before writing; the file keeps schema order. Like Set,
// the read-modify-write is serialized so a concurrent write is never
// dropped.
func (a *SettingApp) Unset(key string) ([]byte, error) {
	a.mu.Lock()
	raw, err := a.unset(key)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a.changed()
	return raw, nil
}

// unset is Unset's read-modify-write, run under a.mu.
func (a *SettingApp) unset(key string) ([]byte, error) {
	doc, err := a.doc(false)
	if err != nil {
		return nil, err
	}
	segments := strings.Split(key, ".")
	node := doc
	for _, seg := range segments[:len(segments)-1] {
		next, ok := node[seg].(map[string]any)
		if !ok {
			if _, present := node[seg]; present {
				return nil, apperror.New(400, "invalid config file",
					fmt.Errorf("config file has a non-section value at %q — use `config unset %s` to remove it", seg, seg))
			}
			return nil, apperror.New(400, "unknown setting",
				fmt.Errorf("config key %q: %q is not a section", key, seg))
		}
		node = next
	}
	leaf := segments[len(segments)-1]
	if _, ok := node[leaf]; !ok {
		return nil, apperror.New(400, "unknown setting",
			fmt.Errorf("config key %q does not exist", key))
	}
	delete(node, leaf)
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	cfg, err := config.ValidateLenient(out)
	if err != nil {
		reason := causeOf(err)
		return nil, apperror.New(400, "config still invalid: "+reason.Error(),
			fmt.Errorf("after removing %q: %v", key, reason))
	}
	if a.serverGuard != nil && serverKey(key) {
		if err := a.serverGuard(cfg.Server); err != nil {
			return nil, err
		}
	}
	return a.write(cfg)
}

// serverKey reports whether a dotted key lands in the server section —
// "server" itself or one of its leaves — whose candidate decides
// whether a login is required.
func serverKey(key string) bool {
	return key == "server" || strings.HasPrefix(key, "server.")
}

// doc returns the file's raw object. With create=true a missing file
// starts from an empty document; either way the result must be a JSON
// object — `null`, `[]`, or a scalar file is rejected.
func (a *SettingApp) doc(create bool) (map[string]any, error) {
	if a.path == "" {
		return nil, apperror.New(409, "this server runs without a config file; restart it with CONFIG_PATH set to save settings", errors.New("CONFIG_PATH unset"))
	}
	raw, err := a.store.Read(a.path)
	if errors.Is(err, os.ErrNotExist) {
		if create {
			return map[string]any{}, nil
		}
		return nil, apperror.New(400, "no config file",
			fmt.Errorf("%s does not exist", a.path))
	}
	if err != nil {
		return nil, apperror.NewInternalError("config load failed", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, apperror.New(400, "invalid config file",
			fmt.Errorf("%s does not decode: %w — fix or replace the file manually", a.path, err))
	}
	if doc == nil {
		return nil, apperror.New(400, "invalid config file",
			errors.New("config file is not a JSON object — fix or delete it"))
	}
	return doc, nil
}

// write serializes the validated config in schema order and persists it
// atomically, returning the pretty document for the caller to echo.
func (a *SettingApp) write(cfg config.Config) ([]byte, error) {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if err := a.store.WriteAtomic(a.path, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// schemaLeaf resolves a dotted key against the schema — the defaults
// document — returning the leaf's schema value. A path that ends at or
// crosses a section is rejected: only leaves are settable.
func schemaLeaf(key string) (any, error) {
	raw, err := json.Marshal(config.NewConfig())
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	segments := strings.Split(key, ".")
	node := doc
	for i, seg := range segments {
		next, ok := node[seg]
		if !ok {
			return nil, apperror.New(400, "unknown setting",
				fmt.Errorf("config key %q does not exist", key))
		}
		if i == len(segments)-1 {
			if _, isSection := next.(map[string]any); isSection {
				return nil, apperror.New(400, "not a leaf",
					fmt.Errorf("config key %q is a section — set a leaf like %s.<field>", key, key))
			}
			return next, nil
		}
		child, ok := next.(map[string]any)
		if !ok {
			return nil, apperror.New(400, "unknown setting",
				fmt.Errorf("config key %q: %q is a leaf, not a section", key, seg))
		}
		node = child
	}
	return nil, apperror.New(400, "unknown setting",
		fmt.Errorf("config key %q does not exist", key))
}

// jsonType classifies a decoded JSON value for type-checking submitted
// values against the schema leaf.
func jsonType(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	default:
		return "object"
	}
}

// causeOf unwraps an AppError to its internal cause for re-wrapping
// under a corrected status code.
func causeOf(err error) error {
	if c := errors.Unwrap(err); c != nil {
		return c
	}
	return err
}

package agent

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// modelOption reads the session config option in the "model" category: its
// config id, current value, and offered models. Options may be flat or
// grouped. id is "" when the agent offers no model choice.
func modelOption(raw json.RawMessage) (id, current string, models []dservice.AgentModel) {
	var opts []struct {
		ID       string          `json:"id"`
		Category string          `json:"category"`
		Current  json.RawMessage `json:"currentValue"`
		Options  json.RawMessage `json:"options"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &opts) != nil {
		return "", "", nil
	}
	type choice struct {
		Value string          `json:"value"`
		Name  string          `json:"name"`
		Meta  json.RawMessage `json:"_meta"`
	}
	declared := declaredOptionIDs(raw)
	for _, o := range opts {
		if o.Category != "model" {
			continue
		}
		_ = json.Unmarshal(o.Current, &current)
		var flat []choice
		_ = json.Unmarshal(o.Options, &flat)
		var groups []struct {
			Options []choice `json:"options"`
		}
		if json.Unmarshal(o.Options, &groups) == nil {
			for _, g := range groups {
				flat = append(flat, g.Options...)
			}
		}
		advertised := make([]advertisedModel, 0, len(flat))
		for _, c := range flat {
			if c.Value == "" {
				continue
			}
			advertised = append(advertised, advertisedModel{id: c.Value, name: c.Name, modalities: choiceModalities(c.Meta)})
		}
		models, current = catalogModelRows(advertised, current, declared)
		return o.ID, current, models
	}
	return "", "", nil
}

// advertisedModel is one model id an agent offers, with the display name it
// gave it and the input modalities its choice declares — nil when the agent
// does not say.
type advertisedModel struct {
	id         string
	name       string
	modalities []enum.Modality
}

// choiceModalities reads a model choice's _meta: cognition.ai/supportsImages
// true gives text and image, false gives text only, and an absent or
// non-boolean value gives nil — the agent did not say.
func choiceModalities(meta json.RawMessage) []enum.Modality {
	if len(meta) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(meta, &fields) != nil {
		return nil
	}
	raw, ok := fields["cognition.ai/supportsImages"]
	if !ok {
		return nil
	}
	var supports bool
	if json.Unmarshal(raw, &supports) != nil {
		return nil
	}
	if supports {
		return []enum.Modality{enum.ModalityText, enum.ModalityImage}
	}
	return []enum.Modality{enum.ModalityText}
}

// declaredOptionIDs is the set of session-option ids an agent's config
// declares, minus the model option itself — the bracket keys
// SplitAgentModelID may treat as picks.
func declaredOptionIDs(raw json.RawMessage) map[string]bool {
	var opts []struct {
		ID       string `json:"id"`
		Category string `json:"category"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &opts) != nil {
		return nil
	}
	declared := map[string]bool{}
	for _, o := range opts {
		if o.Category != "model" && o.ID != "" {
			declared[o.ID] = true
		}
	}
	return declared
}

// catalogModelRows folds the advertised ids into catalog rows in advertised
// order. An id whose bracket keys are all declared session options splits to
// its base, as before; an id carrying an undeclared key stays whole and
// becomes a member of the base's group, so the row the picker shows is the
// group key while the member id remains the sendable carrier (#285 design
// B). A row is created once per id; a later id with the same row id appends
// to its Members only when it is a member — a plain id and a group key with
// the same string resolve to one row, and the group wins: its Members are
// set and the row is named by the base. current is the advertised current
// id; the row matching its group key is marked Current. It returns the rows
// and that group key.
func catalogModelRows(advertised []advertisedModel, current string, declared map[string]bool) ([]dservice.AgentModel, string) {
	currentKey, _, _ := valueobject.SplitAgentModelID(current, declared)
	var models []dservice.AgentModel
	index := map[string]int{}
	memberSeen := map[string]bool{}
	// A row keeps input modalities only when every advertised id folded
	// into it declares the same ones.
	modAgree := map[int]bool{}
	modValue := map[int][]enum.Modality{}
	for _, adv := range advertised {
		raw := adv.id
		if raw == "" {
			continue
		}
		base, picks, member := valueobject.SplitAgentModelID(raw, declared)
		key := raw
		if member || picks != nil {
			key = base
		}
		i, ok := index[key]
		if !ok {
			models = append(models, dservice.AgentModel{ID: key})
			i = len(models) - 1
			index[key] = i
			modAgree[i] = true
			modValue[i] = adv.modalities
			if member || picks != nil {
				models[i].Name = base
			} else {
				name := adv.name
				if name == "" || strings.Contains(raw, "[") {
					name = raw
				}
				models[i].Name = name
			}
		} else if !slices.Equal(modValue[i], adv.modalities) {
			modAgree[i] = false
		}
		if member {
			models[i].Name = base
			if !memberSeen[raw] {
				memberSeen[raw] = true
				// Options carry only the keys the agent does not declare: a
				// declared key is offered as the agent's own option, not as a
				// control of the member.
				_, pp := valueobject.ParseAgentModelID(raw)
				var undeclared valueobject.ConfigSelections
				for _, p := range pp {
					if !declared[p.ID] {
						undeclared = append(undeclared, p)
					}
				}
				models[i].Members = append(models[i].Members, dservice.AgentModelMember{ID: raw, Options: undeclared})
			}
		}
	}
	for i := range models {
		models[i].Current = models[i].ID == currentKey
		if modAgree[i] {
			models[i].InputModalities = modValue[i]
		}
	}
	return models, currentKey
}

// foldConfigResponse applies a set_config_option response to the stored list.
// A response that carries defining fields for two or more options is the
// offered list and replaces the stored list, the same way a
// config_option_update does. A response that names one option, or only
// bare ids, is a patch and absorbConfigResponse merges it.
func foldConfigResponse(stored, update json.RawMessage) json.RawMessage {
	if definingOptionCount(update) >= 2 {
		return update
	}
	return absorbConfigResponse(stored, update)
}

// definingOptionCount counts response entries that name an id and carry a
// definition. Invalid JSON counts as 0.
func definingOptionCount(raw json.RawMessage) int {
	var opts []map[string]json.RawMessage
	if json.Unmarshal(raw, &opts) != nil {
		return 0
	}
	n := 0
	for _, o := range opts {
		var id string
		_ = json.Unmarshal(o["id"], &id)
		if id != "" && carriesOption(o) {
			n++
		}
	}
	return n
}

// absorbConfigResponse folds a set_config_option response into the session's
// catalog. A response is not the offered list — it names what the write changed,
// and an agent may answer with only that entry. An option the response omits
// keeps what the session knew; an entry that carries none of its defining fields
// (name, type, choices, current value) says nothing and keeps the stored one too.
//
// The asymmetry is deliberate: a config_option_update notification carries the
// authoritative offered list and replaces (see the handler in runtime.go), while
// a response absorbs.
func absorbConfigResponse(stored, update json.RawMessage) json.RawMessage {
	var base, next []map[string]json.RawMessage
	if json.Unmarshal(update, &next) != nil {
		return stored
	}
	_ = json.Unmarshal(stored, &base)
	index := map[string]int{}
	for i, o := range base {
		var id string
		_ = json.Unmarshal(o["id"], &id)
		index[id] = i
	}
	for _, o := range next {
		var id string
		_ = json.Unmarshal(o["id"], &id)
		if id == "" {
			continue
		}
		if !carriesOption(o) {
			continue
		}
		if i, ok := index[id]; ok {
			base[i] = o
		} else {
			base = append(base, o)
		}
	}
	out, err := json.Marshal(base)
	if err != nil {
		return stored
	}
	return out
}

// carriesOption reports whether an option entry defines anything — a bare id is
// not a definition, and must not erase what the session already knows.
func carriesOption(o map[string]json.RawMessage) bool {
	for _, key := range []string{"name", "type", "options", "currentValue"} {
		raw, ok := o[key]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" && trimmed != "null" && trimmed != `""` && trimmed != "[]" {
			return true
		}
	}
	return false
}

// legacyModeID is the synthetic option id for agents that offer modes
// through session/set_mode instead of a config option.
const legacyModeID = "mode"

// optionCurrents maps each offered option id to its current value: the
// before-and-after a model set compares to learn what it moved.
func optionCurrents(opts []dservice.AgentOption) map[string]string {
	out := make(map[string]string, len(opts))
	for _, o := range opts {
		out[o.ID] = o.Current
	}
	return out
}

// sessionOptions reads the session's options other than the model: config
// options, plus legacy modes as a "mode" option when no config option
// covers them.
func sessionOptions(raw json.RawMessage, modes *acp.SessionModeState) []dservice.AgentOption {
	var opts []struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Category    string          `json:"category"`
		Type        string          `json:"type"`
		Current     json.RawMessage `json:"currentValue"`
		Options     json.RawMessage `json:"options"`
	}
	_ = json.Unmarshal(raw, &opts)
	out := []dservice.AgentOption{}
	hasMode := false
	for _, o := range opts {
		if o.Category == "model" || o.ID == "" {
			continue
		}
		if o.Category == "mode" {
			hasMode = true
		}
		opt := dservice.AgentOption{ID: o.ID, Name: o.Name, Description: o.Description, Category: o.Category, Type: o.Type}
		if opt.Name == "" {
			opt.Name = o.ID
		}
		var b bool
		var str string
		switch {
		case json.Unmarshal(o.Current, &str) == nil:
			opt.Current = str
		case json.Unmarshal(o.Current, &b) == nil:
			opt.Current = strconv.FormatBool(b)
			opt.Type = "boolean"
		}
		if opt.Type == "" {
			opt.Type = "select"
		}
		type choice struct {
			Value       json.RawMessage `json:"value"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Options     []struct {
				Value       json.RawMessage `json:"value"`
				Name        string          `json:"name"`
				Description string          `json:"description"`
			} `json:"options"`
		}
		var list []choice
		_ = json.Unmarshal(o.Options, &list)
		add := func(v json.RawMessage, name, desc string) {
			var s string
			if json.Unmarshal(v, &s) != nil || s == "" {
				return
			}
			if name == "" {
				name = s
			}
			opt.Choices = append(opt.Choices, dservice.OptionChoice{Value: s, Name: name, Description: desc})
		}
		for _, c := range list {
			if len(c.Options) > 0 {
				for _, g := range c.Options {
					add(g.Value, g.Name, g.Description)
				}
				continue
			}
			add(c.Value, c.Name, c.Description)
		}
		out = append(out, opt)
	}
	if !hasMode && modes != nil && len(modes.AvailableModes) > 0 {
		opt := dservice.AgentOption{ID: legacyModeID, Name: "Mode", Category: "mode", Type: "select", Current: modes.CurrentModeID}
		for _, m := range modes.AvailableModes {
			opt.Choices = append(opt.Choices, dservice.OptionChoice{Value: m.ID, Name: m.Name, Description: m.Description})
		}
		out = append([]dservice.AgentOption{opt}, out...)
	}
	// Modes first: they matter most.
	slices.SortStableFunc(out, func(a, b dservice.AgentOption) int {
		if (a.Category == "mode") == (b.Category == "mode") {
			return 0
		}
		if a.Category == "mode" {
			return -1
		}
		return 1
	})
	return out
}

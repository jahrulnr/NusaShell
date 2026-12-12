// Package appoptions validates custom runtime options against the catalog a
// runtime declares. It normalizes agent session options and provider media
// option descriptors into one report shape while leaving each kind's value
// rule to the domain object that owns it.
package appoptions

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Option is one declared custom option, whatever runtime reported it.
// Current is the value the runtime reports now when it knows one; provider
// media declarations have no current value and leave it empty.
type Option struct {
	ID      string
	Type    string
	Choices []string
	Current string
}

// IssueKind says which validation problem one pick has.
type IssueKind string

const (
	// IssueUndeclared means the runtime's declaration list has no option by
	// this id. For an agent this is free/deferred intent, not an invalid
	// value: a later session or model may materialize the id.
	IssueUndeclared IssueKind = "undeclared"
	// IssueInvalid means the option is declared, but this value is outside
	// the shape the declaration allows.
	IssueInvalid IssueKind = "invalid"
)

// Issue is one pick the declaration does not accept. Detail is the concise
// constraint phrase rendered after id=value. Blocking says whether the
// runtime's own semantics make the pick unusable when strict validation is
// requested; an undeclared agent id is deliberately not blocking because
// ACP defers it as free intent, while a media option outside the selected
// endpoint's declarations cannot be sent at all.
type Issue struct {
	ID       string
	Value    string
	Kind     IssueKind
	Detail   string
	Blocking bool
}

// Report is the uniform validation result every delivery surface renders.
// Applied counts picks the declarations accept; it is not a runtime write —
// storing the pick is the caller's decision.
type Report struct {
	Options []Option
	Applied int
	Issues  []Issue
}

// Declared counts the options in the normalized declaration list.
func (r Report) Declared() int { return len(r.Options) }

// HasBlocking reports whether any issue is unusable under strict validation.
func (r Report) HasBlocking() bool {
	return slices.ContainsFunc(r.Issues, func(i Issue) bool { return i.Blocking })
}

// ValidateAgent checks session-option picks against what an agent offers.
// Deferred entries are stored intent, not declarations, so they never make an
// id valid. AgentOption.Offers remains the single value rule: closed selects
// and booleans reject unoffered values, while a free-form option accepts any
// non-empty value.
func ValidateAgent(offered []dservice.AgentOption, picks valueobject.ConfigSelections) Report {
	declared := make([]dservice.AgentOption, 0, len(offered))
	out := Report{Options: make([]Option, 0, len(offered))}
	for _, o := range offered {
		if o.Deferred != "" {
			continue
		}
		declared = append(declared, o)
		choices := make([]string, 0, len(o.Choices))
		for _, c := range o.Choices {
			choices = append(choices, c.Value)
		}
		out.Options = append(out.Options, Option{ID: o.ID, Type: o.Type, Choices: choices, Current: o.Current})
	}
	for _, pick := range picks {
		i := slices.IndexFunc(declared, func(o dservice.AgentOption) bool { return o.ID == pick.ID })
		if i < 0 {
			out.Issues = append(out.Issues, Issue{ID: pick.ID, Value: pick.Value, Kind: IssueUndeclared, Detail: "is not declared"})
			continue
		}
		o := declared[i]
		if o.Offers(pick.Value) {
			out.Applied++
			continue
		}
		detail := "must not be empty"
		switch o.Type {
		case "select":
			choices := make([]string, 0, len(o.Choices))
			for _, c := range o.Choices {
				choices = append(choices, c.Value)
			}
			if len(choices) > 0 {
				detail = "must be one of " + strings.Join(choices, ", ")
			} else {
				detail = "has no offered values"
			}
		case "boolean":
			detail = "must be true or false"
		}
		out.Issues = append(out.Issues, Issue{ID: pick.ID, Value: pick.Value, Kind: IssueInvalid, Detail: detail, Blocking: true})
	}
	return out
}

// ValidateMedia checks provider media values against the descriptors selected
// for the request scope. MediaOptionDescriptor.Check remains the single type,
// enum, range, and length rule; this use case only collects its verdicts in
// the same report shape agent options use. Unavailable entries mirror
// MediaCapabilities.Apply: the key is still blocking, but its provider-owned
// reason explains why NusaShell cannot send it.
func ValidateMedia(descriptors []valueobject.MediaOptionDescriptor, unavailable []valueobject.UnavailableMediaOption, values map[string]any) Report {
	out := Report{Options: make([]Option, 0, len(descriptors))}
	for _, d := range descriptors {
		out.Options = append(out.Options, Option{ID: d.Key, Type: string(d.Kind), Choices: slices.Clone(d.Values)})
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value := values[key]
		i := slices.IndexFunc(descriptors, func(d valueobject.MediaOptionDescriptor) bool { return d.Key == key })
		text := mediaValueText(value)
		if i < 0 {
			detail := "is not declared"
			if j := slices.IndexFunc(unavailable, func(u valueobject.UnavailableMediaOption) bool { return u.Key == key }); j >= 0 && unavailable[j].Reason != "" {
				detail = unavailable[j].Reason
			}
			out.Issues = append(out.Issues, Issue{ID: key, Value: text, Kind: IssueUndeclared, Detail: detail, Blocking: true})
			continue
		}
		if err := descriptors[i].Check(value); err != nil {
			out.Issues = append(out.Issues, Issue{ID: key, Value: text, Kind: IssueInvalid, Detail: err.Error(), Blocking: true})
			continue
		}
		out.Applied++
	}
	return out
}

func mediaValueText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

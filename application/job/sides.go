package job

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// SideNotes is what a fusion lead is told its sides can take in; "" for
// every room that leads no fusion.
func (d Deps) SideNotes(ctx context.Context, conv *aggregate.Conversation) (string, error) {
	if conv == nil || conv.LedFusion() == "" || d.Fusions == nil {
		return "", nil
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil {
		return "", err
	}
	if f == nil {
		return "", nil
	}
	lines := make([]string, 0, 2)
	lines = append(lines, d.sideNote(ctx, "Sidekick", f.Sidekick()))
	if critic, ok := f.Critic(); ok {
		lines = append(lines, d.sideNote(ctx, "Critic", critic))
	}
	body := strings.TrimSpace(strings.Replace(prompt.SystemPrompt("fusion-sides"), "{{SIDES}}", strings.Join(lines, "\n"), 1))
	return body, nil
}

// sideNote renders one side's line: "- <role>, <name>: <reads><context>".
// A side whose records cannot be read still gets a line — unreadable reads
// as unknown, never as a failed turn.
func (d Deps) sideNote(ctx context.Context, role string, side valueobject.FusionSide) string {
	binding := side.Binding()
	if binding.Combo() != "" {
		facts := d.comboSideFacts(ctx, binding.Combo())
		return "- " + role + ", " + facts.name + ": " + facts.reads()
	}
	if binding.Kind() == enum.RuntimeAgent {
		facts := d.agentSideFacts(ctx, side)
		return "- " + role + ", " + facts.name + ": " + facts.reads() + facts.contextText()
	}
	facts := d.providerSideFacts(ctx, binding)
	return "- " + role + ", " + facts.name + ": " + facts.reads() + facts.contextText()
}

// sideFacts is what one side's line is built from.
type sideFacts struct {
	name      string
	inputs    []enum.Modality
	fromDB    bool // inputs came from the public model database
	match     string
	context   int
	hasWindow bool
}

// comboSideFacts is what a side on a model combo can take in. It sees images
// when one of its models does, because a handoff with an image asks that one
// first.
func (d Deps) comboSideFacts(ctx context.Context, comboID string) sideFacts {
	facts := sideFacts{name: "a model combo"}
	if d.Combos == nil {
		return facts
	}
	facts.name = "the model combo “" + d.Combos.Name(ctx, comboID) + "”"
	_, members, err := d.Combos.Usable(ctx, comboID, dservice.ComboPlace{Agents: true})
	if err != nil {
		return facts
	}
	known := true
	for _, m := range members {
		one := sideFacts{}
		if m.Binding().Kind() == enum.RuntimeAgent {
			one = d.agentSideFacts(ctx, m.FusionSide)
		} else {
			one = d.providerSideFacts(ctx, m.Binding())
		}
		if slices.Contains(one.inputs, enum.ModalityImage) {
			facts.inputs = one.inputs
			return facts
		}
		known = known && len(one.inputs) > 0
	}
	if known {
		facts.inputs = []enum.Modality{enum.ModalityText}
	}
	return facts
}

// providerSideFacts reads an API side's model: the provider's own catalog
// first — input modalities, then the context window — and the public model
// database when the catalog declares no modalities. A provider that is not
// found, or whose record cannot be read, reads as unknown, not as an error.
func (d Deps) providerSideFacts(ctx context.Context, binding valueobject.RuntimeBinding) sideFacts {
	facts := sideFacts{name: "`" + binding.ModelID() + "`"}
	var entry *entity.Model
	if d.Providers != nil {
		snap, err := d.Providers.Inspect(ctx, binding.ProviderID())
		switch {
		case err == nil:
			if snap.Provider != nil {
				if m, ok := snap.Provider.Model(binding.ModelID()); ok {
					entry = &m
				}
			}
		case apperror.As(err).StatusCode() != apperror.StatusNotFound:
			slog.Warn("fusion side inputs: provider unreadable", "provider", binding.ProviderID(), "error", err)
		}
	}
	if entry != nil {
		if inputs := entry.InputModalities(); len(inputs) > 0 {
			facts.inputs = inputs
		}
		if w := entry.ContextWindow(); w > 0 {
			facts.context, facts.hasWindow = w, true
		}
	}
	if facts.inputs == nil && d.ModelInputs != nil {
		match, inputs := d.ModelInputs(ctx, binding.ModelID())
		if inputs != nil {
			facts.inputs = inputs
			facts.fromDB = true
			facts.match = match
		}
	}
	facts.name = facts.displayName(binding.ModelID())
	return facts
}

// agentSideFacts reads an agent side's model: the binding's own model, else
// the model pick its session options carry, else the agent's default —
// which NusaShell cannot name. Inputs come from the stored agent catalog's
// model row when the agent reported them, else the public database. Inspect,
// not Load: a side note never resolves env refs, so an unset one cannot fail
// the turn — an unreadable record reads as unknown, not as an error.
func (d Deps) agentSideFacts(ctx context.Context, side valueobject.FusionSide) sideFacts {
	binding := side.Binding()
	model := binding.AgentModel()
	var catalog drepo.AgentCatalog
	if d.AgentCatalog != nil {
		cat, err := d.AgentCatalog.Catalog(ctx, binding.AgentID())
		if err != nil {
			slog.Warn("fusion side inputs: agent catalog unreadable", "agent", binding.AgentID(), "error", err)
		} else {
			catalog = cat
		}
	}
	if model == "" && d.Agents != nil {
		if agent, err := d.Agents.Inspect(ctx, binding.AgentID()); err == nil {
			model = agentSideModel(agent, side.Options(), catalog)
		} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			slog.Warn("fusion side inputs: agent unreadable", "agent", binding.AgentID(), "error", err)
		}
	}
	if model == "" {
		return sideFacts{name: "the agent's default model"}
	}
	facts := sideFacts{name: "`" + model + "`"}
	for _, row := range catalog.Models {
		if row.ID != model && !slices.ContainsFunc(row.Members, func(m dservice.AgentModelMember) bool { return m.ID == model }) {
			continue
		}
		if row.InputModalities != nil {
			facts.inputs = row.InputModalities
			return facts
		}
		break
	}
	if d.ModelInputs != nil {
		match, inputs := d.ModelInputs(ctx, model)
		if inputs != nil {
			facts.inputs = inputs
			facts.fromDB = true
			facts.match = match
		}
	}
	facts.name = facts.displayName(model)
	return facts
}

// agentSideModel is the model an agent side runs: the value of the session
// pick named "model" or matching the stored catalog's model-category
// option.
func agentSideModel(agent *aggregate.Agent, options valueobject.ConfigSelections, catalog drepo.AgentCatalog) string {
	modelOptionID := ""
	for _, o := range catalog.Options {
		if o.Category == "model" {
			modelOptionID = o.ID
			break
		}
	}
	for _, pick := range agent.SessionOptions(options) {
		if pick.ID == "model" || (modelOptionID != "" && pick.ID == modelOptionID) {
			return pick.Value
		}
	}
	return ""
}

// displayName is the name field: the bare `id`, with the database's own
// spelling appended when the lookup resolved the id to a different model
// name.
func (f sideFacts) displayName(id string) string {
	name := "`" + id + "`"
	if f.fromDB && f.match != "" && !strings.Contains(strings.ToLower(id), strings.ToLower(f.match)) {
		name += " (`" + f.match + "`)"
	}
	return name
}

// reads is the capability clause.
func (f sideFacts) reads() string {
	switch {
	case slices.Contains(f.inputs, enum.ModalityImage):
		return "reads text and images."
	case len(f.inputs) > 0:
		return "reads text only. It cannot see images."
	default:
		return "image input unknown."
	}
}

// contextText is the context-window clause, empty when undeclared.
func (f sideFacts) contextText() string {
	if !f.hasWindow {
		return ""
	}
	return " Context window: " + strconv.Itoa(f.context) + " tokens."
}

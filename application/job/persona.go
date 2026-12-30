package job

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// RoomPersona answers the standing instructions a room runs, as the model
// reads them — its persona, then its part in a fusion — or "" when they add
// nothing. A room whose persona was deleted runs the default one again, and
// a room whose fusion was deleted runs its lead alone; the room says so from
// then on: the next save stores it. Every runtime reads it here, so a
// harness turn, an agent turn, and the context meter agree on what the room
// runs.
func (d Deps) RoomPersona(ctx context.Context, conv *aggregate.Conversation) (string, error) {
	persona := ""
	if d.Personas != nil {
		p, err := d.Personas.Get(ctx, conv.PersonaID())
		if apperror.As(err).StatusCode() == apperror.StatusNotFound && conv.PersonaID() != aggregate.DefaultPersonaID {
			if err := conv.SetPersona(aggregate.DefaultPersonaID); err != nil {
				return "", err
			}
			p, err = d.Personas.Get(ctx, aggregate.DefaultPersonaID)
		}
		if err != nil {
			return "", err
		}
		persona = p.Prompt()
		// The learned style rides only a persona that opted in, and never
		// a confined turn — the same audience the owner record keeps.
		if p.LearnedStyle() && !dservice.ConfinedWorkspace(ctx) && d.LearnedBlocks != nil {
			_, style, err := d.LearnedBlocks(ctx)
			if err != nil {
				return "", err
			}
			if style != "" {
				if persona != "" {
					persona += "\n\n"
				}
				persona += style
			}
		}
	}
	role, err := d.fusionRole(ctx, conv)
	if err != nil {
		return "", err
	}
	standing := ""
	switch {
	case persona == "":
		standing = role
	case role == "":
		standing = persona
	default:
		standing = persona + "\n\n" + role
	}
	// The latest detached side rooms are standing lead context, never a
	// transcript copy and never contact-scoped context. A deadline comes
	// from the detach commit itself, so the notice disappears when
	// retention ends even if the sweep has not removed the files yet.
	if _, scoped := dservice.ContactAccessFrom(ctx); !scoped {
		for _, role := range enum.SideRoles() {
			retained := conv.RetainedSide(role)
			if retained.IsZero() || !time.Now().UTC().Before(retained.ExpiresAt()) {
				continue
			}
			notice := fmt.Sprintf("Previous %s %s is detached; retained until %s. Use conversation_read or conversation_export with this conversationId.",
				role, retained.ID(), retained.ExpiresAt().UTC().Format(time.RFC3339))
			if standing != "" {
				standing += "\n\n"
			}
			standing += notice
		}
	}
	return standing, nil
}

// fusionRole is the doctrine of the room's part in a fusion: the lead's,
// naming its sidekick, or the sidekick's, naming its lead. "" for a room
// that runs alone.
func (d Deps) fusionRole(ctx context.Context, conv *aggregate.Conversation) (string, error) {
	if name := conv.Role().SidePrompt(); name != "" {
		lead := conv.Marks().Parent()
		title, who := "the lead thread", "another runtime"
		if info, err := d.Convs.Info(ctx, lead); err == nil {
			if info.Title != "" {
				title = info.Title
			}
			who = runtimeName(info.Kind(), info.AgentID, info.ProviderID, info.ModelID)
		}
		return strings.NewReplacer("{{LEAD_TITLE}}", title, "{{LEAD}}", who).Replace(prompt.SystemPrompt(name)), nil
	}
	if conv.LedFusion() == "" || d.Fusions == nil {
		return "", nil
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil {
		return "", err
	}
	if f == nil {
		// A missing fusion is reconciled on the job path before rendering;
		// the renderer itself stays read-only so context estimates never
		// detach a sidekick or rewrite the lead.
		return "", nil
	}
	return fusionLeadPrompt(f), nil
}

// fusionLeadPrompt is the lead's doctrine: the lead part naming its sidekick,
// and — only when the fusion has a critic — the critic part appended after a
// blank line, naming it. A fusion without a critic sends the same bytes it
// sent before the critic existed.
func fusionLeadPrompt(f *aggregate.Fusion) string {
	lead := strings.NewReplacer("{{FUSION}}", f.Name(), "{{SIDEKICK}}", bindingName(f.Sidekick().Binding())).Replace(prompt.SystemPrompt("fusion-lead"))
	if critic, ok := f.Critic(); ok {
		lead += "\n" + strings.NewReplacer("{{CRITIC}}", bindingName(critic.Binding())).Replace(prompt.SystemPrompt("fusion-lead-critic"))
	}
	return lead
}

// bindingName describes a runtime to the model on the other side of a pair.
func bindingName(b valueobject.RuntimeBinding) string {
	if b.Kind() == enum.RuntimeAgent {
		return runtimeName(b.Kind(), b.AgentID(), "", b.AgentModel())
	}
	return runtimeName(b.Kind(), "", b.ProviderID(), b.ModelID())
}

func runtimeName(kind enum.Runtime, agentID, providerID, modelID string) string {
	if kind == enum.RuntimeAgent {
		if modelID != "" {
			return "the agent `" + agentID + "` on model `" + modelID + "`"
		}
		return "the agent `" + agentID + "`"
	}
	return "the model `" + modelID + "` from provider `" + providerID + "`"
}

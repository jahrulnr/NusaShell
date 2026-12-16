package appagent

import (
	"context"
	"fmt"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Catalogs is the negotiated agent catalog the offered-model rule reads —
// the surface a room's spawn gate and a persona's suggested model are both
// held to.
type Catalogs interface {
	Catalog(ctx context.Context, agentID string) (drepo.AgentCatalog, error)
}

// OfferedModel accepts an empty model — the agent keeps its own default —
// and a model id the catalog the server negotiated offers: a row id, plain
// or group, a member id inside a group row's Members, or a split form whose
// base is a listed row id and whose bracket keys are all options the agent
// declares (#285 design B — a group key resolves to a member at send time,
// a member id is sent verbatim, a split id's picks ride the session
// options). Anything else is refused before a room or persona exists, and
// the refusal names the ids that catalog actually offers.
func OfferedModel(ctx context.Context, catalogs Catalogs, agent, model string) error {
	model = strings.TrimSpace(model)
	if agent == "" || model == "" {
		return nil
	}
	if catalogs == nil {
		return apperror.New(503, "agent model catalog is unavailable", nil)
	}
	cat, err := catalogs.Catalog(ctx, agent)
	if err != nil {
		return err
	}
	declared := map[string]bool{}
	for _, o := range cat.Options {
		if o.ID != "" && o.Category != "model" {
			declared[o.ID] = true
		}
	}
	base, picks, member := valueobject.SplitAgentModelID(model, declared)
	ids := make([]string, 0, len(cat.Models))
	for _, m := range cat.Models {
		if m.ID == "" {
			continue
		}
		if m.ID == model {
			return nil
		}
		for _, mm := range m.Members {
			if mm.ID == model {
				return nil
			}
		}
		// A split form names its base row; the runtime applies the picks at
		// send. An id with an undeclared bracket key is an opaque member and
		// must match one verbatim — the checks above already covered that.
		if picks != nil && !member && base == m.ID {
			return nil
		}
		ids = append(ids, m.ID)
		for _, mm := range m.Members {
			ids = append(ids, mm.ID)
		}
	}
	if len(ids) == 0 {
		return apperror.New(400, "this agent's model catalog has not been negotiated; omit model to use its default", nil)
	}
	return apperror.New(400, fmt.Sprintf("the agent does not offer model %q; it offers %s", model, strings.Join(ids, ", ")), nil)
}

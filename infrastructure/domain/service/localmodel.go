package service

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// LocalModelReason is why a (provider, model) pair may not serve content a
// project marked local-models-only (ADR-0021). The empty reason admits.
type LocalModelReason string

const (
	// LocalModelOK admits the pair.
	LocalModelOK LocalModelReason = ""
	// LocalModelCloudProvider: the provider's endpoint is not this machine.
	LocalModelCloudProvider LocalModelReason = "cloud_provider"
	// LocalModelForwards: an aggregator, or a server that said it passes the
	// model on to another host.
	LocalModelForwards LocalModelReason = "forwards"
	// LocalModelCloudModel: the model's own tag marks it as a cloud model.
	LocalModelCloudModel LocalModelReason = "cloud_model"
	// LocalModelAgent: an ACP agent — its destination is not visible.
	LocalModelAgent LocalModelReason = "agent"
)

// ModelLocalVerdict answers whether (prov, model) may carry content a
// local-models-only project owns. forwards is the caller's answer from the
// ModelForwarding probe; pass false when the pair was not probed (a
// non-local provider never reaches the probe). The web pickers and the
// admission gate both read this one verdict, so a model the picker shows
// as unavailable is the one the gate refuses.
func ModelLocalVerdict(prov *aggregate.Provider, model entity.Model, forwards bool) LocalModelReason {
	return LocalModelVerdictParts(prov.OnThisMachine(), prov.Aggregator(), model.ID(), forwards)
}

// LocalModelVerdictParts is ModelLocalVerdict over the raw facts — for
// readers that hold an endpoint and aggregator but not the aggregate,
// like the pickers' DTOs. onThisMachine is the bare endpoint locality
// (aggregate.EndpointOnThisMachine); the aggregator check lives here.
func LocalModelVerdictParts(onThisMachine bool, aggregator enum.Aggregator, modelID string, forwards bool) LocalModelReason {
	if aggregator != enum.AggregatorNone {
		return LocalModelForwards
	}
	if !onThisMachine {
		return LocalModelCloudProvider
	}
	if cloudModelTag(modelID) {
		return LocalModelCloudModel
	}
	if forwards {
		return LocalModelForwards
	}
	return LocalModelOK
}

// ModelFree reports whether calls to the model cost nothing, given its
// local verdict: Model.IsFree, or no declared card on a model that runs
// on this machine. A declared card always decides.
func ModelFree(model entity.Model, verdict LocalModelReason) bool {
	return model.IsFree() || (verdict == LocalModelOK && !model.Pricing().Declared())
}

// cloudModelTag reports whether the model id's tag — the part after its
// last colon — is "cloud" or ends in "-cloud", case-insensitive. Ollama
// serves cloud models from the same loopback address under such names.
func cloudModelTag(modelID string) bool {
	tag := modelID
	if i := strings.LastIndex(tag, ":"); i >= 0 {
		tag = tag[i+1:]
	}
	tag = strings.ToLower(tag)
	return tag == "cloud" || strings.HasSuffix(tag, "-cloud")
}

// Away is the picker's wire word for a LocalModelReason: "" admits,
// the reason's own spelling marks the entry the web disables inside a
// local-models-only project. The server computes it; the web never does.
func (r LocalModelReason) Away() string { return string(r) }

// contentProjectsCtxKey carries the projects a call declares its content
// belongs to; contentDeclaredCtxKey records that the caller declared at
// all — with projects, or explicitly none.
type contentProjectsCtxKey struct{}
type contentDeclaredCtxKey struct{}

// WithContentOf declares that the call carries content of the named
// projects, in addition to the room's own project when the context also
// carries a conversation id. Repeated calls accumulate.
func WithContentOf(ctx context.Context, projectIDs ...string) context.Context {
	if len(projectIDs) == 0 {
		return ctx
	}
	// Copy, never append onto the parent's slice: two children of one
	// context would share the backing array and overwrite each other.
	ids := append([]string(nil), ContentProjects(ctx)...)
	ids = append(ids, projectIDs...)
	ctx = context.WithValue(ctx, contentDeclaredCtxKey{}, true)
	return context.WithValue(ctx, contentProjectsCtxKey{}, ids)
}

// WithoutProjectContent declares that the call carries no project content —
// owner-typed text with no room and no project behind it. It counts as a
// declaration only when no room and no project is otherwise known.
func WithoutProjectContent(ctx context.Context) context.Context {
	return context.WithValue(ctx, contentDeclaredCtxKey{}, true)
}

// ProjectsHolding returns the ids of the projects whose folders share files
// with any of roots: the same folder, or one inside the other. A call that
// carries a folder's words declares these as its content.
func ProjectsHolding(list []aggregate.Project, roots ...string) []string {
	within := func(inner, outer string) bool {
		rel, err := filepath.Rel(outer, inner)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	var ids []string
	for _, p := range list {
		holds := slices.ContainsFunc(p.Folders(), func(folder string) bool {
			return slices.ContainsFunc(roots, func(root string) bool {
				return within(root, folder) || within(folder, root)
			})
		})
		if holds {
			ids = append(ids, p.ID())
		}
	}
	return ids
}

// ContentProjects returns the projects the caller declared, nil when it
// declared none or did not declare at all.
func ContentProjects(ctx context.Context) []string {
	ids, _ := ctx.Value(contentProjectsCtxKey{}).([]string)
	return ids
}

// ContentDeclared reports whether the caller declared whose content the
// call carries — projects, or explicitly none.
func ContentDeclared(ctx context.Context) bool {
	declared, _ := ctx.Value(contentDeclaredCtxKey{}).(bool)
	return declared
}

// roomProjectCtxKey carries the project the room's aggregate names, bound
// by a caller that holds the room itself. The first turn resolves its
// model before the send job persists the room, so the gate's stored read
// cannot answer yet; the binding gives it the aggregate's own answer.
type roomProjectCtxKey struct{}

// WithRoomProject records the project convID's room belongs to. The empty
// string is a real answer — the room is in no project.
func WithRoomProject(ctx context.Context, projectID string) context.Context {
	return context.WithValue(ctx, roomProjectCtxKey{}, projectID)
}

// RoomProject returns the bound project and whether a caller bound one.
func RoomProject(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(roomProjectCtxKey{}).(string)
	return id, ok
}

// ModelForwarding asks whether the server behind prov passes model on to
// another host — Ollama answers /api/show with remote_host or remote_model
// for models it proxies to a cloud backend, under any local name. An error
// means the server could not be asked at all; the gate refuses on it.
type ModelForwarding interface {
	Forwards(ctx context.Context, prov *aggregate.Provider, model entity.Model) (bool, error)
	// ForwardsEndpoint is Forwards over the raw endpoint and model id, for
	// callers that hold a provider identity but not the aggregate — the
	// provider-native web search path carries exactly that.
	ForwardsEndpoint(ctx context.Context, endpoint, modelID string) (bool, error)
}

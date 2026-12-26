package appmemory

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ResetResult answers what a reset removed. Scope is "all" or the
// "project:<id>" text form that was cleared.
type ResetResult struct {
	Scope              string `json:"scope"`
	MemoriesRemoved    int64  `json:"memoriesRemoved"`
	SuggestionsCleared int64  `json:"suggestionsCleared"`
}

// Reset clears memories for the owner: one project's scope, or every
// scope at once, whatever machine they are about. Memory being off does not block it — clearing is how the
// owner empties what the feature stored. scope is "all" or "project";
// project then names the project id, which must be a live project.
func (a *App) Reset(ctx context.Context, scope, projectID string) (ResetResult, error) {
	var target *valueobject.MemoryScope
	switch scope {
	case "all":
		if strings.TrimSpace(projectID) != "" {
			return ResetResult{}, apperror.New(400, `scope "all" takes no project`, nil)
		}
	case "project":
		id := strings.TrimSpace(projectID)
		s, err := valueobject.ProjectMemoryScope(id)
		if err != nil {
			return ResetResult{}, apperror.New(400, err.Error(), nil)
		}
		if a.projects == nil {
			return ResetResult{}, apperror.New(500, "project storage is not wired", nil)
		}
		if _, err := a.projects.Get(ctx, id); err != nil {
			return ResetResult{}, err
		}
		target = &s
	default:
		return ResetResult{}, apperror.New(400, `scope must be "all" or "project"`, nil)
	}
	if a.resets == nil {
		return ResetResult{}, apperror.New(500, "memory reset is not wired", nil)
	}
	counts, err := a.resets.Reset(ctx, target)
	if err != nil {
		return ResetResult{}, err
	}
	label := "all"
	if target != nil {
		label = target.String()
	}
	return ResetResult{Scope: label, MemoriesRemoved: counts.Memories, SuggestionsCleared: counts.Suggestions}, nil
}

// ResetProjectCount is one project's share of a reset: its scope's memory
// and suggestion counts, live and archived, pending and decided.
type ResetProjectCount struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Memories    int64  `json:"memories"`
	Suggestions int64  `json:"suggestions"`
}

// ResetSummary answers what a reset would remove, for the confirm
// dialog: the totals over every scope, and each existing project that
// holds memories or suggestions — a project with only suggestions still
// lists. Counts cover every status, whatever the list filters show.
type ResetSummary struct {
	Memories    int64               `json:"memories"`
	Suggestions int64               `json:"suggestions"`
	Projects    []ResetProjectCount `json:"projects"`
}

func (a *App) ResetSummary(ctx context.Context) (ResetSummary, error) {
	if a.resets == nil {
		return ResetSummary{}, apperror.New(500, "memory reset is not wired", nil)
	}
	byScope, err := a.resets.ResetCounts(ctx)
	if err != nil {
		return ResetSummary{}, err
	}
	sum := ResetSummary{Projects: []ResetProjectCount{}}
	projectData := map[string]*ResetProjectCount{}
	for scope, c := range byScope {
		sum.Memories += c.Memories
		sum.Suggestions += c.Suggestions
		if scope.Kind() == enum.MemoryScopeProject && (c.Memories > 0 || c.Suggestions > 0) {
			projectData[scope.ID()] = &ResetProjectCount{ID: scope.ID(), Memories: c.Memories, Suggestions: c.Suggestions}
		}
	}
	if len(projectData) == 0 {
		return sum, nil
	}
	if a.projects == nil {
		return ResetSummary{}, apperror.New(500, "project storage is not wired", nil)
	}
	projects, err := a.projects.List(ctx)
	if err != nil {
		return ResetSummary{}, err
	}
	for _, p := range projects {
		if c, ok := projectData[p.ID()]; ok {
			c.Name = p.Name()
			sum.Projects = append(sum.Projects, *c)
		}
	}
	slices.SortFunc(sum.Projects, func(x, y ResetProjectCount) int {
		return cmp.Or(strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), strings.Compare(x.ID, y.ID))
	})
	return sum, nil
}

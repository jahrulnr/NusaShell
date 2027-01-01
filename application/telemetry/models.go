package apptelemetry

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// modelGroupCap bounds the model breakdown a usage report carries: the
// groups with the most total tokens stay, the rest fold into
// ModelsOther. The models page reads past the cap through ModelsPage.
const modelGroupCap = 50

// modelTokens is the total a model group sorts and caps by: the four
// token counters summed — the same sum the repository's ORDER BY uses.
func modelTokens(t valueobject.UsageTotals) int64 {
	return t.Input + t.CacheRead + t.CacheWrite + t.Output
}

// capModelGroups keeps the first limit groups in report order — total
// tokens descending, the repository's own tie order preserved by the
// stable sort — and folds the rest into one value carrying their summed
// totals and how many groups folded. other is nil when nothing folded.
func capModelGroups(groups []valueobject.UsageGroup, limit int) ([]valueobject.UsageGroup, *valueobject.UsageModelsOther) {
	sort.SliceStable(groups, func(i, j int) bool {
		return modelTokens(groups[i].UsageTotals) > modelTokens(groups[j].UsageTotals)
	})
	if len(groups) <= limit {
		return groups, nil
	}
	other := &valueobject.UsageModelsOther{Count: int64(len(groups) - limit)}
	for _, g := range groups[limit:] {
		other.Requests += g.Requests
		other.Failed += g.Failed
		other.Input += g.Input
		other.CacheRead += g.CacheRead
		other.CacheWrite += g.CacheWrite
		other.Output += g.Output
		other.CostUSD += g.CostUSD
		other.Priced += g.Priced
		other.Estimated += g.Estimated
		other.DurationMS += g.DurationMS
		other.TTFTMS += g.TTFTMS
		other.TTFTCount += g.TTFTCount
	}
	return groups[:limit], other
}

// modelWords splits a models-filter query into lowercase terms; an
// empty or blank query yields none.
func modelWords(q string) []string {
	return strings.Fields(strings.ToLower(strings.TrimSpace(q)))
}

// modelGroupMatchQ is the models page's word rule: every word must
// appear in the group's model id or its runtime id (the provider or
// agent the calls ran on), case-insensitively. No words matches
// everything.
func modelGroupMatchQ(g valueobject.UsageGroup, words []string) bool {
	if len(words) == 0 {
		return true
	}
	id := strings.ToLower(g.Model)
	rid := strings.ToLower(g.RuntimeID)
	for _, w := range words {
		if !strings.Contains(id, w) && !strings.Contains(rid, w) {
			return false
		}
	}
	return true
}

// sortModelGroups orders groups by total tokens descending, model id
// ascending on ties — the order the models page answers in. The sort is
// stable, so equal keys keep the repository's runtime/runtimeId order.
func sortModelGroups(groups []valueobject.UsageGroup) {
	sort.SliceStable(groups, func(i, j int) bool {
		ti, tj := modelTokens(groups[i].UsageTotals), modelTokens(groups[j].UsageTotals)
		if ti != tj {
			return ti > tj
		}
		return groups[i].Model < groups[j].Model
	})
}

// seriesKey identifies one model group across the models breakdown and
// the series: the same (runtime, runtime id, model, service) tuple the
// repository groups by — service keeps a provider's ChatGPT-plan rows
// apart from its OpenAI-API ones.
func seriesKey(runtime enum.Runtime, runtimeID, model string, service enum.ProviderService) string {
	return string(runtime) + "\x00" + runtimeID + "\x00" + model + "\x00" + service.String()
}

// capUsageSeries applies the report's model cap to the time series:
// only the groups that survived capModelGroups keep their per-bucket
// entries — the same 50 models in every bucket — and every other entry
// in a bucket folds into one "other" row appended after the kept ones,
// present only when something folded there. Bucket order and the kept
// entries' order are the repository's. The fold row carries no runtime
// or runtime id: it sums across them.
func capUsageSeries(series []valueobject.UsageBucket, kept []valueobject.UsageGroup) []valueobject.UsageBucket {
	if len(series) == 0 {
		return series
	}
	top := make(map[string]bool, len(kept))
	for _, g := range kept {
		top[seriesKey(g.Runtime, g.RuntimeID, g.Model, g.Service)] = true
	}
	out := make([]valueobject.UsageBucket, 0, len(series))
	var start time.Time
	var folded valueobject.UsageBucket
	hasFolded := false
	flush := func() {
		if hasFolded {
			out = append(out, folded)
		}
		folded = valueobject.UsageBucket{}
		hasFolded = false
	}
	for _, b := range series {
		if !start.Equal(b.Start) {
			flush()
			start = b.Start
		}
		if top[seriesKey(b.Runtime, b.RuntimeID, b.Model, b.Service)] {
			out = append(out, b)
			continue
		}
		if !hasFolded {
			folded.Start = b.Start
			folded.Model = "other"
			hasFolded = true
		}
		folded.Requests += b.Requests
		folded.Failed += b.Failed
		folded.Input += b.Input
		folded.CacheRead += b.CacheRead
		folded.CacheWrite += b.CacheWrite
		folded.Output += b.Output
		folded.CostUSD += b.CostUSD
		folded.Priced += b.Priced
		folded.Estimated += b.Estimated
		folded.DurationMS += b.DurationMS
		folded.TTFTMS += b.TTFTMS
		folded.TTFTCount += b.TTFTCount
	}
	flush()
	return out
}

// ModelsPageView is one page of model groups plus the match total.
type ModelsPageView struct {
	Models []valueobject.UsageGroup
	Total  int
	Offset int
	Limit  int
}

// ModelsPage answers one page of the model groups with calls in the
// named range — the bounded read behind the usage page's models filter,
// which the capped report cannot serve. q's words must all appear in a
// group's model id or runtime id; groups sort by total tokens
// descending, model id ascending. offset pages the matches; limit is
// the shared page bound (default 50, at most 200).
func (a *App) ModelsPage(ctx context.Context, rangeName, q string, offset, limit int) (ModelsPageView, error) {
	from, to, _, _, err := a.window(rangeName)
	if err != nil {
		return ModelsPageView{}, err
	}
	a.estimateCosts(ctx)
	report, err := a.calls.Usage(ctx, drepo.UsageQuery{From: from, To: to})
	if err != nil {
		return ModelsPageView{}, err
	}
	words := modelWords(q)
	matched := []valueobject.UsageGroup{}
	for _, g := range report.Models {
		if modelGroupMatchQ(g, words) {
			matched = append(matched, g)
		}
	}
	sortModelGroups(matched)
	limit = clampLimit(limit)
	if offset < 0 {
		offset = 0
	}
	if offset > len(matched) {
		offset = len(matched)
	}
	end := min(offset+limit, len(matched))
	return ModelsPageView{
		Models: matched[offset:end],
		Total:  len(matched),
		Offset: offset,
		Limit:  limit,
	}, nil
}

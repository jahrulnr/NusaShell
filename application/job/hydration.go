package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// appendToolContexts is the discovery phase before a provider call. The
// selected driver owns discovery and hands the turn the records it
// rendered; the application persists them verbatim, never importing a
// concrete tool adapter.
//
// The application owns the cadence, because it is the only layer that
// sees the room's announced baselines. A schema the turn's contact access
// denies never renders context: its name joins the driver's skip set
// before any probe or build runs for it. Each kept record lands as one
// harness reminder — never a fabricated tool call — keyed by
// name+"\x00"+input in the announced map, the same dedup key the retired
// injection records used. A record whose producer declares a delta
// compares the announced baseline: a comparable, changed diff delivers
// the tool's own notice under its delta name while the announced
// baseline advances to the full render; nothing changed writes nothing;
// a missing or incomparable baseline re-announces the full render as the
// new baseline. Every other record keeps Dedup-normalized value dedup
// against its announced output, so volatile churn writes nothing.
func (d Deps) appendToolContexts(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver) error {
	// A schema the turn's contact access denies never renders context:
	// its name joins the skip set before the driver probes or builds
	// anything for it.
	skip := map[string]bool{}
	for _, schema := range driver.ToolSchemas() {
		if !restrictedToolAllowed(ctx, schema) {
			skip[schema.Name()] = true
		}
	}
	// The skills catalog rides the committed system head now — its
	// per-step record is gone; the tool itself stays callable.
	skip[headSkills] = true
	contexts, err := driver.ToolContexts(ctx, skip)
	if err != nil {
		return err
	}

	announced := conv.Announced()
	seen := map[string]bool{}
	for _, record := range contexts {
		key := record.Name + "\x00" + record.Input
		if seen[key] {
			continue
		}
		seen[key] = true
		baseline, ok := announced[key]

		name, body := record.Name, record.Output
		deliver := true
		switch {
		case !ok:
			// First need: the full render is the baseline the model
			// keeps for every later diff.
		case record.Delta != nil:
			notice, changed, comparable := record.Delta(baseline, record.Output)
			if comparable {
				if !changed {
					deliver = false
				} else {
					name, body = record.DeltaName, notice
				}
			}
			// Incomparable falls through: the full render becomes the
			// new baseline.
		default:
			dedup := record.Dedup
			if dedup == nil {
				dedup = func(s string) string { return s }
			}
			if dedup(baseline) == dedup(record.Output) {
				deliver = false
			}
		}
		if !deliver {
			continue
		}
		if err := d.announceContext(ctx, convID, conv, key, record.Output, entity.RecordReminder(name, body)); err != nil {
			return err
		}
	}
	return nil
}

// appendCompletionReminder delivers the room's pending finishes as one
// harness reminder at the step boundary — events, not state, so the
// announced map never tracks them: each finish is delivered once by its
// key, and ClearCompletions drops exactly what rendered, leaving a
// finish reported mid-step pending for the next pass. The wake turn
// stays the trigger that spends a turn on them.
func (d Deps) appendCompletionReminder(ctx context.Context, convID string, conv *aggregate.Conversation) error {
	if d.Completions == nil {
		return nil
	}
	pending := d.Completions.PendingCompletions(convID)
	if len(pending) == 0 {
		return nil
	}
	keys := make([]string, 0, len(pending))
	for _, c := range pending {
		keys = append(keys, c.Key())
	}
	if err := d.appendHeadReminder(ctx, convID, conv, entity.RecordReminder(CompletionRecord, RenderCompletions(pending))); err != nil {
		return err
	}
	d.Completions.ClearCompletions(convID, keys)
	return nil
}

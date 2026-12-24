package repoautomation

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// mergePlaceholders is one ? per automations column — columns spans a
// line break, so count commas, not fields.
var mergePlaceholders = strings.TrimSuffix(strings.Repeat("?,", strings.Count(columns, ",")+1), ",")

// mergeSets replaces every stored column but the id on conflict — the
// stored version is taken as-is, never bumped: the merged row is the
// source's record, not an owner edit.
const mergeSets = `name = excluded.name, prompt = excluded.prompt, agent_id = excluded.agent_id,
	provider_id = excluded.provider_id, model_id = excluded.model_id, fusion_id = excluded.fusion_id,
	schedule_kind = excluded.schedule_kind, cron = excluded.cron, run_at = excluded.run_at,
	timezone = excluded.timezone, events = excluded.events, thread = excluded.thread,
	conversation_id = excluded.conversation_id, project_id = excluded.project_id,
	notify_channel = excluded.notify_channel, notify_chat = excluded.notify_chat,
	notify_thread = excluded.notify_thread, next_id = excluded.next_id, gate_when = excluded.gate_when,
	quiet = excluded.quiet, expires_at = excluded.expires_at, enabled = excluded.enabled,
	next_run_at = excluded.next_run_at, created_at = excluded.created_at,
	updated_at = excluded.updated_at, check_kind = excluded.check_kind,
	check_target = excluded.check_target, check_when = excluded.check_when,
	check_pattern = excluded.check_pattern, sandboxed = excluded.sandboxed, version = excluded.version`

// Merge upserts a by id, replacing the whole definition row in place —
// the restore-merge write. automation_runs is a separate table and is
// never touched, so the target's run history survives an overwrite.
func (r *Repository) Merge(ctx context.Context, a *aggregate.Automation) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO automations (`+columns+`) VALUES (`+mergePlaceholders+`)
		ON CONFLICT(id) DO UPDATE SET `+mergeSets, values(a)...)
	return err
}

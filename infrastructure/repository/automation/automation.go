// Package repoautomation implements the Automation repository port on the
// application database (see infrastructure/repository/store).
package repoautomation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite Automation store.
type Repository struct {
	db       *sql.DB
	onChange func(id string, deleted bool)
}

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// OnChange registers the write notice; it is set before serve starts work.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

var _ drepo.Automation = (*Repository)(nil)

const columns = `id, name, prompt, agent_id, provider_id, model_id, fusion_id, schedule_kind, cron, run_at, timezone, events, thread,
	conversation_id, project_id, notify_channel, notify_chat, notify_thread, next_id, gate_when, quiet, expires_at, enabled, next_run_at, created_at, updated_at,
	check_kind, check_target, check_when, check_pattern, sandboxed, version`

// nanos stores a time as Unix nanoseconds; zero stays 0.
func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromNanos(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

func values(a *aggregate.Automation) []any {
	s := a.Schedule()
	var ch, chat, thread string
	if n := a.Notify(); n != nil {
		ch, chat, thread = n.Channel(), n.ChatID(), n.Thread()
	}
	eventsJSON := ""
	if events := a.Events(); len(events) > 0 {
		raw, _ := json.Marshal(events)
		eventsJSON = string(raw)
	}
	c := a.Check()
	return []any{a.ID(), a.Name(), a.Prompt(), a.AgentID(), a.ProviderID(), a.ModelID(), a.FusionID(), string(s.Kind()), s.Cron(), nanos(s.At()), s.Zone(), eventsJSON,
		a.Thread().String(), a.ConversationID(), a.ProjectID(), ch, chat, thread, a.Next(), string(a.Gate().When()), a.Quiet(), nanos(a.ExpiresAt()), a.Enabled(), nanos(a.NextRunAt()),
		nanos(a.CreatedAt()), nanos(a.UpdatedAt()), string(c.Kind), c.Target, string(c.When), c.Pattern, a.Sandboxed(), a.Version()}
}

func (r *Repository) Create(ctx context.Context, a *aggregate.Automation) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO automations (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, values(a)...)
	if err != nil {
		if _, getErr := r.Get(ctx, a.ID()); getErr == nil {
			return apperror.New(409, "automation already exists", err)
		}
		return err
	}
	r.changed(a.ID(), false)
	return nil
}

func (r *Repository) Update(ctx context.Context, a *aggregate.Automation, readAt time.Time) error {
	// The owner-facing token is the updated_at the edit was based on; the
	// version read with it keeps any write in between from being lost.
	v := values(a)
	args := append(v[1:len(v)-1], a.ID(), nanos(readAt), a.Version())
	res, err := r.db.ExecContext(ctx, `UPDATE automations SET name = ?, prompt = ?, agent_id = ?, provider_id = ?, model_id = ?, fusion_id = ?, schedule_kind = ?, cron = ?,
		run_at = ?, timezone = ?, events = ?, thread = ?, conversation_id = ?, project_id = ?, notify_channel = ?, notify_chat = ?, notify_thread = ?,
		next_id = ?, gate_when = ?, quiet = ?, expires_at = ?, enabled = ?, next_run_at = ?, created_at = ?, updated_at = ?,
		check_kind = ?, check_target = ?, check_when = ?, check_pattern = ?, sandboxed = ?, version = version + 1
		WHERE id = ? AND updated_at = ? AND version = ?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		a.BumpVersion()
		r.changed(a.ID(), false)
		return nil
	}
	if _, err := r.Get(ctx, a.ID()); err != nil {
		return err
	}
	return apperror.New(409, "the automation was changed elsewhere — reload it and try again", aggregate.ErrAutomationChanged)
}

func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Automation, error) {
	a, err := scan(r.db.QueryRowContext(ctx, `SELECT `+columns+` FROM automations WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("automation "+id, err)
	}
	return a, err
}

func (r *Repository) List(ctx context.Context) ([]aggregate.Automation, error) {
	return r.query(ctx, `SELECT `+columns+` FROM automations ORDER BY created_at DESC, id`)
}

// Search answers the automations whose name holds query as a
// case-insensitive substring — SQLite LIKE folds ASCII case on its own.
// The pattern escapes LIKE's wildcards so a query is literal text.
func (r *Repository) Search(ctx context.Context, query string, limit int) ([]aggregate.Automation, error) {
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
	return r.query(ctx, `SELECT `+columns+` FROM automations WHERE name LIKE ? ESCAPE '\' ORDER BY name LIMIT ?`, pattern, limit)
}

// Due leaves out automations past their expiry and ones with a run still
// going — that firing is claimed once the run ends, the same collapse a
// missed firing gets after downtime.
func (r *Repository) Due(ctx context.Context, now time.Time) ([]aggregate.Automation, error) {
	return r.query(ctx, `SELECT `+columns+` FROM automations WHERE enabled = 1 AND next_run_at > 0 AND next_run_at <= ?
		AND (expires_at = 0 OR expires_at > ?)
		AND NOT EXISTS (SELECT 1 FROM automation_runs r WHERE r.automation_id = automations.id AND r.status = ?)
		ORDER BY next_run_at`, now.UnixNano(), now.UnixNano(), enum.RunRunning.String())
}

func (r *Repository) query(ctx context.Context, q string, args ...any) ([]aggregate.Automation, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aggregate.Automation
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM automations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("automation "+id, sql.ErrNoRows)
	}
	r.changed(id, true)
	return nil
}

// Claim moves the claimed firing to the next one and records its run in
// one transaction. The version guard refuses a row changed since it was
// read; the running-run check makes "one run at a time" atomic — a firing
// it refuses stays due and runs once after the current run ends.
func (r *Repository) Claim(ctx context.Context, a *aggregate.Automation, run *entity.AutomationRun) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE automations SET next_run_at = ?, version = version + 1
		WHERE id = ? AND version = ?
		AND NOT EXISTS (SELECT 1 FROM automation_runs WHERE automation_id = ? AND status = ?)`,
		nanos(a.NextRunAt()), a.ID(), a.Version(), a.ID(), enum.RunRunning.String())
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	if err := saveRun(ctx, tx, run); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	a.BumpVersion()
	r.changed(a.ID(), false)
	return true, nil
}

// Skip spends a due firing without opening a run — the pre-run check found
// nothing to do. It carries Claim's guards: the version read with the
// automation and no run still going; a refused firing stays due.
func (r *Repository) Skip(ctx context.Context, a *aggregate.Automation) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE automations SET next_run_at = ?, version = version + 1
		WHERE id = ? AND version = ?
		AND NOT EXISTS (SELECT 1 FROM automation_runs WHERE automation_id = ? AND status = ?)`,
		nanos(a.NextRunAt()), a.ID(), a.Version(), a.ID(), enum.RunRunning.String())
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	a.BumpVersion()
	r.changed(a.ID(), false)
	return true, nil
}

// CheckState reads the state row belonging to key. A row recorded under
// another definition — or none at all — answers new.
func (r *Repository) CheckState(ctx context.Context, automationID, key string) (aggregate.AutomationCheckState, error) {
	var st aggregate.AutomationCheckState
	var status, detail, baseline string
	var at int64
	err := r.db.QueryRowContext(ctx, `SELECT status, detail, baseline, checked_at FROM automation_check_state
		WHERE automation_id = ? AND check_key = ?`, automationID, key).Scan(&status, &detail, &baseline, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return aggregate.AutomationCheckState{Status: enum.AutomationCheckNew}, nil
	}
	if err != nil {
		return st, err
	}
	st.Status, st.Detail, st.Baseline, st.CheckedAt = enum.AutomationCheckStatus(status), detail, baseline, fromNanos(at)
	return st, nil
}

// SaveCheck records one look. A state row of another definition is replaced
// wholesale — its baseline included; the same definition keeps its baseline,
// which only a completed run advances through KeepCheckBaseline.
func (r *Repository) SaveCheck(ctx context.Context, automationID, key string, status enum.AutomationCheckStatus, detail string, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO automation_check_state (automation_id, check_key, status, detail, baseline, checked_at)
		VALUES (?, ?, ?, ?, '', ?)
		ON CONFLICT (automation_id) DO UPDATE SET check_key = excluded.check_key, status = excluded.status,
		detail = excluded.detail, checked_at = excluded.checked_at,
		baseline = CASE WHEN automation_check_state.check_key = excluded.check_key
			THEN automation_check_state.baseline ELSE '' END`,
		automationID, key, status.String(), detail, nanos(at))
	if err != nil {
		return err
	}
	r.changed(automationID, false)
	return nil
}

// KeepCheckBaseline stores the digest a completed run handled, only while the
// state still belongs to key — a look at a changed definition writes nothing.
func (r *Repository) KeepCheckBaseline(ctx context.Context, automationID, key, digest string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE automation_check_state SET baseline = ?
		WHERE automation_id = ? AND check_key = ?`, digest, automationID, key)
	return err
}

func (r *Repository) KeepConversation(ctx context.Context, id, conversationID string, version int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE automations SET conversation_id = ?, version = version + 1 WHERE id = ? AND version = ?`,
		conversationID, id, version)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		r.changed(id, false)
	}
	return n == 1, nil
}

const runColumns = `id, automation_id, scheduled_at, started_at, ended_at, conversation_id, event, status, note,
	quiet, skipped, final_hash, cause_run_id, next_run_id`

func runValues(run *entity.AutomationRun) []any {
	return []any{run.ID(), run.AutomationID(), nanos(run.ScheduledAt()), nanos(run.StartedAt()), nanos(run.EndedAt()), run.ConversationID(), run.Event(),
		run.Status().String(), run.Note(), run.Quiet(), run.Skipped(), run.FinalHash(), run.CauseRunID(), run.NextRunID()}
}

// StartRun inserts run only when fewer than limit runs of the automation are
// still going — the concurrency bound enforced in the insert itself.
func (r *Repository) StartRun(ctx context.Context, run *entity.AutomationRun, limit int) (bool, error) {
	res, err := r.db.ExecContext(ctx, `INSERT INTO automation_runs (`+runColumns+`)
		SELECT `+runPlaceholders+`
		WHERE (SELECT COUNT(*) FROM automation_runs WHERE automation_id = ? AND status = ?) < ?`,
		append(runValues(run), run.AutomationID(), enum.RunRunning.String(), limit)...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		r.changed(run.AutomationID(), false)
	}
	return n == 1, nil
}

const runPlaceholders = `?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?`

func saveRun(ctx context.Context, ex interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, run *entity.AutomationRun) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO automation_runs (`+runColumns+`)
		VALUES (`+runPlaceholders+`)
		ON CONFLICT (id) DO UPDATE SET ended_at = excluded.ended_at, conversation_id = excluded.conversation_id, event = excluded.event,
		status = excluded.status, note = excluded.note, quiet = excluded.quiet, skipped = excluded.skipped, final_hash = excluded.final_hash,
		cause_run_id = excluded.cause_run_id, next_run_id = excluded.next_run_id`,
		runValues(run)...)
	return err
}

func (r *Repository) SaveRun(ctx context.Context, run *entity.AutomationRun) error {
	if err := saveRun(ctx, r.db, run); err != nil {
		return err
	}
	r.changed(run.AutomationID(), false)
	return nil
}

func (r *Repository) Runs(ctx context.Context, automationID string, limit int) ([]entity.AutomationRun, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+`
		FROM automation_runs WHERE automation_id = ? ORDER BY started_at DESC, id LIMIT ?`, automationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entity.AutomationRun
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

func scanRun(s scanner) (*entity.AutomationRun, error) {
	var id, aid, conv, event, status, note, finalHash, cause, next string
	var sched, start, end int64
	var quiet, skipped bool
	if err := s.Scan(&id, &aid, &sched, &start, &end, &conv, &event, &status, &note, &quiet, &skipped, &finalHash, &cause, &next); err != nil {
		return nil, err
	}
	st, ok := enum.ParseRunStatus(status)
	if !ok {
		return nil, fmt.Errorf("run %q has unknown status %q", id, status)
	}
	return entity.RestoreAutomationRun(id, aid, fromNanos(sched), fromNanos(start), fromNanos(end), conv, event, st, note,
		quiet, skipped, finalHash, cause, next), nil
}

// LastOutcomeHash reads the fingerprint the most recent completed run
// stored — the changed gate's baseline. A run still going or one that
// failed carries no hash and never answers.
func (r *Repository) LastOutcomeHash(ctx context.Context, automationID string) (string, bool, error) {
	var hash string
	err := r.db.QueryRowContext(ctx, `SELECT final_hash FROM automation_runs
		WHERE automation_id = ? AND status = ? AND final_hash != ''
		ORDER BY ended_at DESC, id DESC LIMIT 1`, automationID, enum.RunCompleted.String()).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return hash, true, nil
}

func (r *Repository) PruneRuns(ctx context.Context, automationID string, keep int) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM automation_runs WHERE automation_id = ? AND id NOT IN (
		SELECT id FROM automation_runs WHERE automation_id = ? ORDER BY started_at DESC, id LIMIT ?)`, automationID, automationID, keep)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed(automationID, false)
	}
	return nil
}

func (r *Repository) InterruptRuns(ctx context.Context, at time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE automation_runs SET status = ?, ended_at = ?, note = 'The server stopped while this run was going; check its thread.' WHERE status = ?`,
		enum.RunInterrupted.String(), at.UnixNano(), enum.RunRunning.String())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed("", false)
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Automation, error) {
	var id, name, prompt, agent, provider, model, fusion, kind, cronExpr, zone, eventsJSON, thread, conv, project, nch, nchat, nthread string
	var nextID, gateWhen, checkKind, checkTarget, checkWhen, checkPattern string
	var runAt, expires, next, created, updated, version int64
	var enabled, quiet, sandboxed bool
	if err := s.Scan(&id, &name, &prompt, &agent, &provider, &model, &fusion, &kind, &cronExpr, &runAt, &zone, &eventsJSON, &thread,
		&conv, &project, &nch, &nchat, &nthread, &nextID, &gateWhen, &quiet, &expires, &enabled, &next, &created, &updated,
		&checkKind, &checkTarget, &checkWhen, &checkPattern, &sandboxed, &version); err != nil {
		return nil, err
	}
	corrupt := func(err error) error { return fmt.Errorf("automation %q corrupt: %w", id, err) }
	a, err := aggregate.NewAutomation(id, name, prompt, fromNanos(created))
	if err != nil {
		return nil, corrupt(err)
	}
	if err := a.SetRuntime(agent, provider, model, fusion); err != nil {
		return nil, corrupt(err)
	}
	var sched valueobject.Schedule
	switch valueobject.ScheduleKind(kind) {
	case valueobject.ScheduleOnce:
		sched, err = valueobject.NewOnceSchedule(fromNanos(runAt), zone)
	case valueobject.ScheduleCron:
		sched, err = valueobject.NewCronSchedule(cronExpr, zone)
	case valueobject.ScheduleWebhook:
		sched, err = valueobject.NewWebhookSchedule(zone)
	default:
		err = fmt.Errorf("unknown schedule kind %q", kind)
	}
	if err != nil {
		return nil, corrupt(err)
	}
	t, ok := enum.ParseAutomationThread(thread)
	if !ok {
		return nil, corrupt(fmt.Errorf("unknown thread mode %q", thread))
	}
	a.SetThread(t)
	a.SetProject(project)
	if nch != "" {
		chat, err := valueobject.NewChatRef(nch, nchat, nthread)
		if err != nil {
			return nil, corrupt(err)
		}
		a.SetNotify(&chat)
	}
	var events []string
	if eventsJSON != "" {
		if err := json.Unmarshal([]byte(eventsJSON), &events); err != nil {
			return nil, corrupt(err)
		}
	}
	gate, err := valueobject.NewAutomationGate(gateWhen)
	if err != nil {
		return nil, corrupt(err)
	}
	var check aggregate.AutomationCheck
	if checkKind != "" {
		check = aggregate.AutomationCheck{Kind: enum.WatchCheck(checkKind), Target: checkTarget, When: enum.WatchFire(checkWhen), Pattern: checkPattern}
	}
	// Stored state is trusted as-is — an expiry already passed must
	// hydrate, not re-validate.
	a.Restore(sched, enabled, fromNanos(next), conv, events, nextID, gate, quiet, check, sandboxed, fromNanos(expires), fromNanos(created), fromNanos(updated), version)
	return a, nil
}

package repoautomation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Import inserts an automation built outside the repository with exactly the
// state the aggregate carries — created_at/updated_at/next_run_at included.
// A conflicting id is a storage conflict; an identical row is a no-op.
func (r *Repository) Import(ctx context.Context, a *aggregate.Automation) error {
	if _, err := r.Get(ctx, a.ID()); err == nil {
		digest, derr := r.ImportDigest(ctx, a.ID())
		if derr != nil {
			return derr
		}
		if digest == automationDigest(a) {
			return nil
		}
		return apperror.New(409, "migration target object conflict: automation "+a.ID(), fmt.Errorf("existing row differs"))
	}
	return r.Create(ctx, a)
}

func automationDigest(a *aggregate.Automation) string {
	s := a.Schedule()
	var ch, chat, thread string
	if n := a.Notify(); n != nil {
		ch, chat, thread = n.Channel(), n.ChatID(), n.Thread()
	}
	eventsJSON, _ := json.Marshal(a.Events())
	parts := []string{
		a.ID(), a.Name(), a.Prompt(), a.AgentID(), a.ProviderID(), a.ModelID(), string(s.Kind()), s.Cron(),
		fmt.Sprint(nanos(s.At())), s.Zone(), string(eventsJSON), a.Thread().String(), a.ConversationID(), a.ProjectID(), ch, chat, thread,
		a.Next(), string(a.Gate().When()), fmt.Sprint(a.Quiet()),
		fmt.Sprint(nanos(a.ExpiresAt())), fmt.Sprint(a.Enabled()), fmt.Sprint(nanos(a.NextRunAt())),
		fmt.Sprint(nanos(a.CreatedAt())), fmt.Sprint(nanos(a.UpdatedAt())),
	}
	// A checked automation appends its definition behind a fixed word, so a
	// row without a check keeps the digest it always had and the marker can
	// never be mistaken for a fusion id.
	if c := a.Check(); !c.IsZero() {
		parts = append(parts, "check", string(c.Kind), c.Target, string(c.When), c.Pattern)
	}
	// A sandboxed automation appends its mark the same way: an unconfined
	// row keeps the digest it always had.
	if a.Sandboxed() {
		parts = append(parts, "sandboxed", "true")
	}
	// A fusion-bound automation appends its id so it never collides with the
	// pre-fusion digest of an otherwise identical row; a non-fusion row keeps
	// the digest it always had.
	if a.FusionID() != "" {
		parts = append(parts, a.FusionID())
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// ImportDigest hashes the stored row's canonical column values.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	a, err := r.Get(ctx, id)
	if err != nil {
		return "", err
	}
	return automationDigest(a), nil
}

// ImportRun inserts a historical automation run with exact ids and
// timestamps. Identical rows are a no-op; a conflicting id is an error.
func (r *Repository) ImportRun(ctx context.Context, run *entity.AutomationRun) error {
	var existing int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM automation_runs WHERE id = ?`, run.ID()).Scan(&existing)
	if err != nil {
		return err
	}
	if existing > 0 {
		digest, derr := r.RunDigest(ctx, run.ID())
		if derr != nil {
			return derr
		}
		if digest == runDigest(run) {
			return nil
		}
		return apperror.New(409, "migration target object conflict: automation run "+run.ID(), fmt.Errorf("existing row differs"))
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO automation_runs (id, automation_id, scheduled_at, started_at, ended_at, conversation_id, event, status, note,
			quiet, skipped, final_hash, cause_run_id, next_run_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID(), run.AutomationID(), nanos(run.ScheduledAt()), nanos(run.StartedAt()), nanos(run.EndedAt()),
		run.ConversationID(), run.Event(), string(run.Status()), run.Note(),
		run.Quiet(), run.Skipped(), run.FinalHash(), run.CauseRunID(), run.NextRunID())
	return err
}

func runDigest(run *entity.AutomationRun) string {
	parts := []string{
		run.ID(), run.AutomationID(), fmt.Sprint(nanos(run.ScheduledAt())), fmt.Sprint(nanos(run.StartedAt())),
		fmt.Sprint(nanos(run.EndedAt())), run.ConversationID(), run.Event(), string(run.Status()), run.Note(),
		fmt.Sprint(run.Quiet()), fmt.Sprint(run.Skipped()), run.FinalHash(), run.CauseRunID(), run.NextRunID(),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// RunDigest hashes the stored run row's canonical column values.
func (r *Repository) RunDigest(ctx context.Context, id string) (string, error) {
	var run struct {
		automationID, convID, event, status, note, finalHash, cause, next string
		scheduledAt, startedAt, endedAt                                   int64
		quiet, skipped                                                    bool
	}
	err := r.db.QueryRowContext(ctx, `SELECT automation_id, scheduled_at, started_at, ended_at, conversation_id, event, status, note,
		quiet, skipped, final_hash, cause_run_id, next_run_id
		FROM automation_runs WHERE id = ?`, id).Scan(&run.automationID, &run.scheduledAt, &run.startedAt, &run.endedAt,
		&run.convID, &run.event, &run.status, &run.note, &run.quiet, &run.skipped, &run.finalHash, &run.cause, &run.next)
	if err != nil {
		return "", err
	}
	parts := []string{id, run.automationID, fmt.Sprint(run.scheduledAt), fmt.Sprint(run.startedAt), fmt.Sprint(run.endedAt),
		run.convID, run.event, run.status, run.note,
		fmt.Sprint(run.quiet), fmt.Sprint(run.skipped), run.finalHash, run.cause, run.next}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:]), nil
}

var _ = sort.Strings
var _ = sql.ErrNoRows

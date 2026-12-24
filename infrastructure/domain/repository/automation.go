package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Automation stores automations and their run history. A missing id is
// not found, reported with a stable error identity.
//
// Concurrency: every automation row carries a version the store bumps on
// each write. A write built on a stale read fails rather than overwriting,
// reported as aggregate.ErrAutomationChanged or a false flag per
// method. updated_at moves only on owner edits, never on claims or kept
// threads, so an open edit form is not invalidated by a run firing.
//
// At most Automation.MaxRunsGoing() runs of an automation are running at a
// time — one for a clock schedule, whether the run is a scheduled firing or
// a manual one. A firing that finds a run still going is not consumed: it
// fires once after that run ends, the same collapse a missed firing gets
// after downtime.
type Automation interface {
	// Create inserts a new automation; a conflict when the id exists.
	Create(ctx context.Context, a *aggregate.Automation) error
	// Update replaces a stored automation. readAt is the updatedAt the
	// change was based on and the version is the one read with it; when
	// either stored value differs the write is refused with
	// aggregate.ErrAutomationChanged.
	Update(ctx context.Context, a *aggregate.Automation, readAt time.Time) error
	// Get loads one automation.
	Get(ctx context.Context, id string) (*aggregate.Automation, error)
	// List returns every automation, newest first.
	List(ctx context.Context) ([]aggregate.Automation, error)
	// Search returns the automations whose name contains query,
	// case-insensitively, ordered by name, at most limit — the composer's
	// reference lookup, not the scheduler's read.
	Search(ctx context.Context, query string, limit int) ([]aggregate.Automation, error)
	// Due returns the enabled automations whose next run is at or before
	// now — expired automations and ones with a run still going are left.
	Due(ctx context.Context, now time.Time) ([]aggregate.Automation, error)
	// Delete removes an automation and its runs; not found when absent.
	Delete(ctx context.Context, id string) error

	// Claim stores a claimed automation (see aggregate.Automation.Claim)
	// and inserts its new run in one transaction. It reports false, with
	// nothing written, when the stored version is not the one the
	// automation was read with — a claim or an edit won — or when a run of
	// the automation is still going. On success the aggregate's version
	// is bumped.
	Claim(ctx context.Context, a *aggregate.Automation, run *entity.AutomationRun) (bool, error)
	// Skip spends a due firing without opening a run: it stores the next
	// firing under the same guards as Claim. false means the row changed or a
	// run is going, and the firing stays due.
	Skip(ctx context.Context, a *aggregate.Automation) (bool, error)
	// CheckState reads where the check named by key stood; status new when it
	// never looked or the stored state belongs to another definition.
	CheckState(ctx context.Context, automationID, key string) (aggregate.AutomationCheckState, error)
	// SaveCheck records one look. State of another definition is replaced, its
	// baseline included; the same definition keeps its baseline.
	SaveCheck(ctx context.Context, automationID, key string, status enum.AutomationCheckStatus, detail string, at time.Time) error
	// KeepCheckBaseline stores the digest a completed run handled, only while
	// the state still belongs to key.
	KeepCheckBaseline(ctx context.Context, automationID, key, digest string) error
	// KeepConversation records the thread a "same" automation keeps,
	// touching nothing else. It reports false when the stored version is
	// not version — an edit won, and the next run opens its own thread.
	KeepConversation(ctx context.Context, id, conversationID string, version int64) (bool, error)
	// StartRun inserts run only when fewer than limit runs of the automation
	// are still going; it reports false otherwise.
	StartRun(ctx context.Context, run *entity.AutomationRun, limit int) (bool, error)
	// SaveRun inserts or updates a run.
	SaveRun(ctx context.Context, run *entity.AutomationRun) error
	// Runs lists an automation's runs, newest first, at most limit.
	Runs(ctx context.Context, automationID string, limit int) ([]entity.AutomationRun, error)
	// LastOutcomeHash returns the final-text fingerprint of the
	// automation's most recent completed run — the changed gate's
	// baseline. ok is false when no run has completed yet.
	LastOutcomeHash(ctx context.Context, automationID string) (hash string, ok bool, err error)
	// PruneRuns drops all but the keep newest runs of an automation.
	PruneRuns(ctx context.Context, automationID string, keep int) error
	// InterruptRuns ends every run still marked running as interrupted at
	// at — called at start, when no run can still be going.
	InterruptRuns(ctx context.Context, at time.Time) error
}

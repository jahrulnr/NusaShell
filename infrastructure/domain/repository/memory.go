package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// MemoryFilter narrows Memories.List. Nil Scopes means every scope, while
// a non-nil empty scope list matches none; empty Machines means every
// machine; empty Statuses means the live
// ones (active and stale). A Query ranks
// the result by full-text relevance (best first) and drops what does not
// match; without one the newest change comes first. ID narrows to the one
// memory — a change notice's targeted re-read. Offset and Limit
// pick one page of the matches; Limit is the page size, 1–200.
type MemoryFilter struct {
	Scopes   []valueobject.MemoryScope
	Machines []valueobject.MemoryMachine
	Types    []enum.MemoryType
	Statuses []enum.MemoryStatus
	Query    string
	ID       string
	Offset   int
	Limit    int
}

// MemoryHit is one listed memory; Score is its full-text relevance in
// (0, 1] when the filter had a query, else 0.
type MemoryHit struct {
	Memory *aggregate.Memory
	Score  float64
}

// Memories keeps memories. A name is unique among the live memories of
// one scope on one machine: saving a second live one under it is a conflict. A missing
// memory is not found, reported with a stable error identity.
type Memories interface {
	// Save upserts by id. Changing a memory's text drops its embedding.
	Save(ctx context.Context, m *aggregate.Memory) error
	// Update rewrites a row that exists; a gone row is not found, so a
	// stale in-memory copy cannot resurrect it. Same write rules as Save.
	Update(ctx context.Context, m *aggregate.Memory) error
	Get(ctx context.Context, id string) (*aggregate.Memory, error)
	// ListAll returns every memory the store holds — live, stale, and
	// archived — with no listing cap. An export that must not silently
	// drop rows uses this.
	ListAll(ctx context.Context) ([]*aggregate.Memory, error)
	// FindByName answers the live memory of that name in the scope that is
	// about the machine.
	FindByName(ctx context.Context, scope valueobject.MemoryScope, machine valueobject.MemoryMachine, name string) (*aggregate.Memory, error)
	// List answers one page of the memories the filter matches and the
	// total number of matches, so a caller can page to the end.
	List(ctx context.Context, f MemoryFilter) ([]MemoryHit, int, error)
	Delete(ctx context.Context, id string) error
	// DeleteScope removes every memory of a scope — its project or thread
	// is gone.
	DeleteScope(ctx context.Context, scope valueobject.MemoryScope) (int64, error)
	// PurgeArchived removes memories forgotten before the time.
	PurgeArchived(ctx context.Context, before time.Time) (int64, error)
	// SetEmbedding stores a memory's vector, made by model from its
	// current text.
	SetEmbedding(ctx context.Context, id, model string, vector []float32) error
	// Embeddings answers the vectors model made for the live memories of
	// the scopes, by memory id; memories without one are absent. Nil scopes
	// means every scope, while a non-nil empty list matches none; empty
	// machines means every machine.
	Embeddings(ctx context.Context, model string, scopes []valueobject.MemoryScope, machines []valueobject.MemoryMachine) (map[string][]float32, error)
}

// MemoryResetCounts is what one scope's reset removes: every memory row —
// live, stale, or archived — and every suggestion in it, pending or
// decided.
type MemoryResetCounts struct {
	Memories    int64
	Suggestions int64
}

// MemoryResets clears memories and the suggestions that point at them.
// Storage deletes rows directly; which scopes a caller may reset, and
// whether a named project exists, is application policy.
type MemoryResets interface {
	// Reset deletes every memory and suggestion of the scope; a nil scope
	// is everything. The answer counts what the reset removed.
	Reset(ctx context.Context, scope *valueobject.MemoryScope) (MemoryResetCounts, error)
	// ResetCounts counts what each scope's reset would remove, keyed by
	// scope — every scope holding a row, without a cap.
	ResetCounts(ctx context.Context) (map[valueobject.MemoryScope]MemoryResetCounts, error)
}

// MemoryProposalKey is what makes two suggestions the same suggestion.
type MemoryProposalKey struct {
	Op      enum.MemoryProposalOp
	Scope   valueobject.MemoryScope
	Machine valueobject.MemoryMachine
	Name    string
}

// MemoryProposals keeps memory suggestions. A missing suggestion is not
// found, reported with a stable error identity.
type MemoryProposals interface {
	// Add stores a new pending suggestion.
	Add(ctx context.Context, p *aggregate.MemoryProposal) error
	Get(ctx context.Context, id string) (*aggregate.MemoryProposal, error)
	// List answers one page of suggestions with any of the statuses, newest
	// first, and how many match in all.
	List(ctx context.Context, statuses []enum.MemoryProposalStatus, offset, limit int) ([]*aggregate.MemoryProposal, int, error)
	CountPending(ctx context.Context) (int, error)
	// Decide stores the decision on a suggestion that is still pending;
	// one decided meanwhile is a conflict, so a decision is made once.
	Decide(ctx context.Context, p *aggregate.MemoryProposal) error
	// Seen reports whether the suggestion is pending already, or was
	// decided since the time for the same thread — the owner said no, and
	// the thread should not ask again at once.
	Seen(ctx context.Context, key MemoryProposalKey, convID string, since time.Time) (bool, error)
	// DismissFrom dismisses the pending suggestions read from a thread.
	DismissFrom(ctx context.Context, convID string, now time.Time) (int64, error)
	// DismissIn dismisses the pending suggestions for a scope.
	DismissIn(ctx context.Context, scope valueobject.MemoryScope, now time.Time) (int64, error)
	// DismissAbout dismisses the pending suggestions about a machine.
	DismissAbout(ctx context.Context, machine valueobject.MemoryMachine, now time.Time) (int64, error)
	// PurgeDecided removes suggestions decided before the time.
	PurgeDecided(ctx context.Context, before time.Time) (int64, error)
}

package repomemory

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var _ repository.MemoryResets = (*Repository)(nil)

// Reset deletes a scope's memories and suggestions in one transaction, so
// a failure leaves both tables as they were. The memories_fts triggers
// keep the index in step; embeddings go with their rows. Suggestions are
// cleared by their own scope — consolidation never points one scope's
// suggestion at another scope's memory — and the target_id foreign key's
// ON DELETE CASCADE still removes any stray row that does.
func (r *Repository) Reset(ctx context.Context, scope *valueobject.MemoryScope) (repository.MemoryResetCounts, error) {
	var counts repository.MemoryResetCounts
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return counts, err
	}
	defer tx.Rollback()

	deleteProposals := `DELETE FROM memory_proposals`
	deleteMemories := `DELETE FROM memories`
	var args []any
	if scope != nil {
		deleteProposals += ` WHERE scope = ?`
		deleteMemories += ` WHERE scope = ?`
		args = []any{scope.String()}
	}
	res, err := tx.ExecContext(ctx, deleteProposals, args...)
	if err != nil {
		return counts, err
	}
	if counts.Suggestions, err = res.RowsAffected(); err != nil {
		return counts, err
	}
	res, err = tx.ExecContext(ctx, deleteMemories, args...)
	if err != nil {
		return counts, err
	}
	if counts.Memories, err = res.RowsAffected(); err != nil {
		return counts, err
	}
	if err := tx.Commit(); err != nil {
		return counts, err
	}
	// One broad notice covers both tables: a reset can empty memories and
	// suggestions together, and the client re-reads both on it.
	if counts.Memories+counts.Suggestions > 0 {
		r.changed("", false)
	}
	return counts, nil
}

// ResetCounts groups both tables by scope — every scope holding a row,
// live or archived, pending or decided, without a cap. One statement, so
// the two totals are a single snapshot.
func (r *Repository) ResetCounts(ctx context.Context) (map[valueobject.MemoryScope]repository.MemoryResetCounts, error) {
	out := map[valueobject.MemoryScope]repository.MemoryResetCounts{}
	rows, err := r.db.QueryContext(ctx, `SELECT scope, kind, COUNT(*) FROM (
		SELECT scope, 'memories' AS kind FROM memories
		UNION ALL
		SELECT scope, 'proposals' AS kind FROM memory_proposals
	) GROUP BY scope, kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var text, kind string
		var n int64
		if err := rows.Scan(&text, &kind, &n); err != nil {
			return nil, err
		}
		scope, err := valueobject.ParseMemoryScope(text)
		if err != nil {
			return nil, err
		}
		c := out[scope]
		if kind == "proposals" {
			c.Suggestions = n
		} else {
			c.Memories = n
		}
		out[scope] = c
	}
	return out, rows.Err()
}

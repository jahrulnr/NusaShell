package repoapprovalrule

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Import inserts a rule preserving its created_at exactly. An identical
// existing row is a no-op; a conflicting id is a storage conflict.
func (r *Repository) Import(ctx context.Context, rule *aggregate.ApprovalRule) error {
	digest, err := r.ImportDigest(ctx, rule.ID())
	if err == nil {
		if digest == ruleDigest(rule.ID(), rule.ConversationID(), rule.AgentID(), string(rule.Action()), rule.CreatedAt().UnixNano()) {
			return nil
		}
		return apperror.New(409, "migration target object conflict: approval rule "+rule.ID(), fmt.Errorf("existing row differs"))
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO approval_rules (id, conversation_id, agent_id, action, created_at) VALUES (?, ?, ?, ?, ?)`,
		rule.ID(), rule.ConversationID(), rule.AgentID(), string(rule.Action()), rule.CreatedAt().UnixNano())
	return err
}

func ruleDigest(id, conv, agent, action string, created int64) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{id, conv, agent, action, fmt.Sprint(created)}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// ImportDigest hashes the stored row's canonical column values; missing rows
// report sql.ErrNoRows.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	var conv, agent, action string
	var created int64
	err := r.db.QueryRowContext(ctx, `SELECT conversation_id, agent_id, action, created_at FROM approval_rules WHERE id = ?`, id).
		Scan(&conv, &agent, &action, &created)
	if err != nil {
		return "", err
	}
	return ruleDigest(id, conv, agent, action, created), nil
}

var _ = sql.ErrNoRows

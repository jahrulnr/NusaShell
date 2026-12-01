package nusamation

import (
	"context"
	"encoding/base64"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func ref(kind, id string) domain.SourceRef {
	return domain.SourceRef{Kind: kind, IDParts: []string{id}}
}

func optRef(kind, id string) *domain.SourceRef {
	if id == "" {
		return nil
	}
	r := ref(kind, id)
	return &r
}

// Settings reads the key/value settings table; the writer decides which keys
// are portable. The Telegram bot token is stored sealed by NusaMation, so it
// is opened with the source key here — the writer must receive a usable token,
// never source ciphertext.
func (Reader) Settings(ctx context.Context, root string) ([]domain.SettingRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceSettings})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	sourceKey, _, err := loadSourceKey(root)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value, COALESCE(updated_at, 0) FROM settings ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "settings rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.SettingRecord{}
	for rows.Next() {
		var rec domain.SettingRecord
		if err := rows.Scan(&rec.Key, &rec.Value, &rec.UpdatedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "settings rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("setting", rec.Key)
		if rec.Key == "channel.telegram.token" && rec.Value != "" {
			token, ok := openStandaloneSecret(rec.Value, sourceKey)
			if !ok {
				clearBytes(sourceKey)
				return nil, nil, fail("SOURCE_SECRET_UNREADABLE", "the Telegram bot token cannot be opened with the supplied source key. No target data was changed.")
			}
			rec.Value = string(token)
			clearBytes(token)
		}
		records = append(records, rec)
	}
	clearBytes(sourceKey)
	return records, nil, rows.Err()
}

// openStandaloneSecret opens one NusaMation sealed value (base64 RawStd AES-GCM
// with a 12-byte nonce prefix, optionally carrying a legacy "sealed:" prefix).
// A value that does not open is returned as plaintext only when it was never
// sealed: with a valid key, an unopenable prefixed value is a refusal.
func openStandaloneSecret(value string, key []byte) ([]byte, bool) {
	prefixed := strings.HasPrefix(value, "sealed:")
	ciphertext := value
	if prefixed {
		ciphertext = strings.TrimPrefix(value, "sealed:")
	}
	if len(key) == 32 {
		if plaintext, ok := openGCM(ciphertext, key); ok {
			return plaintext, true
		}
		// A ciphertext that does not open is a refusal, never a silent
		// plaintext fallback: a real legacy token is not base64 of a
		// nonce-prefixed GCM blob, so a decodable body of that shape can
		// only be sealed data under the wrong key.
		if raw, err := base64.RawStdEncoding.DecodeString(ciphertext); err == nil && len(raw) > 12 {
			return nil, false
		}
	}
	if prefixed {
		return nil, false
	}
	return []byte(value), true
}

// Automations reads the automation rows verbatim; mapping decisions (schedule
// validity, agent resolution, prompt bounds) belong to the target writer.
func (Reader) Automations(ctx context.Context, root string) ([]domain.AutomationRecord, []domain.Issue, error) {
	db, version, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceAutomations})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	notify := "'' AS notify_channel, '' AS notify_target"
	if version >= 13 {
		notify = "notify_channel, notify_target"
	}
	rows, err := db.QueryContext(ctx, `SELECT id, name, prompt, agent_id, conversation_id, schedule, cron, run_at,
		timezone, session_mode, expires_at, enabled, next_run_at, created_at, updated_at, `+notify+` FROM automations ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "automation rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.AutomationRecord{}
	for rows.Next() {
		var rec domain.AutomationRecord
		var id, agent, conversation string
		var enabled int
		if err := rows.Scan(&id, &rec.Name, &rec.Prompt, &agent, &conversation, &rec.Schedule, &rec.Cron, &rec.RunAtMs,
			&rec.Timezone, &rec.SessionMode, &rec.ExpiresAtMs, &enabled, &rec.SourceNextRunAtMs, &rec.CreatedAtMs, &rec.UpdatedAtMs,
			&rec.NotifyChannel, &rec.NotifyTarget); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "automation rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("automation", id)
		rec.Agent = ref("agent", agent)
		rec.Conversation = optRef("conversation", conversation)
		rec.Enabled = enabled != 0
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// AutomationRuns reads run rows verbatim; status mapping happens at write time.
func (Reader) AutomationRuns(ctx context.Context, root string) ([]domain.AutomationRunRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceAutomationRuns})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, automation_id, scheduled_at, started_at, ended_at,
		conversation_id, turn_id, status, error FROM automation_runs ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "automation run rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.AutomationRunRecord{}
	for rows.Next() {
		var rec domain.AutomationRunRecord
		var id, automation, conversation, turn string
		if err := rows.Scan(&id, &automation, &rec.ScheduledAtMs, &rec.StartedAtMs, &rec.EndedAtMs,
			&conversation, &turn, &rec.Status, &rec.Error); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "automation run rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("automation-run", id)
		rec.Automation = ref("automation", automation)
		rec.Conversation = optRef("conversation", conversation)
		rec.SourceTurn = turn
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// ApprovalRules reads approval_rules verbatim.
func (Reader) ApprovalRules(ctx context.Context, root string) ([]domain.ApprovalRuleRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceApprovalRules})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, scope, agent_id, conversation_id, tool_name, tool_kind, action, created_at
		FROM approval_rules ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "approval rule rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.ApprovalRuleRecord{}
	for rows.Next() {
		var rec domain.ApprovalRuleRecord
		var id, agent, conversation string
		if err := rows.Scan(&id, &rec.Scope, &agent, &conversation, &rec.ToolName, &rec.ToolKind, &rec.Action, &rec.CreatedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "approval rule rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("approval-rule", id)
		rec.Agent = optRef("agent", agent)
		rec.Conversation = optRef("conversation", conversation)
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// ChannelLinks reads channel_links verbatim.
func (Reader) ChannelLinks(ctx context.Context, root string) ([]domain.ChannelLinkRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceChannelLinks})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, conversation_id, channel, external_id, thread_id, display_name, is_group, created_at
		FROM channel_links ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "channel link rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.ChannelLinkRecord{}
	for rows.Next() {
		var rec domain.ChannelLinkRecord
		var id, conversation string
		var group int
		if err := rows.Scan(&id, &conversation, &rec.Channel, &rec.ExternalID, &rec.ThreadID, &rec.DisplayName, &group, &rec.CreatedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "channel link rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("channel-link", id)
		rec.Conversation = ref("conversation", conversation)
		rec.IsGroup = group != 0
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// ChatHistory reads whatsapp_messages verbatim; payloads stay opaque.
func (Reader) ChatHistory(ctx context.Context, root string) ([]domain.ChannelHistoryRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceChannelHistory})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT chat_jid, message_id, sender_jid, sender_name, chat_name,
		timestamp_ms, from_me, is_group, text, raw_json, is_live, receipt FROM whatsapp_messages ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp history rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.ChannelHistoryRecord{}
	for rows.Next() {
		var rec domain.ChannelHistoryRecord
		var messageID, raw, receipt string
		var fromMe, group, live int
		if err := rows.Scan(&rec.ChatID, &messageID, &rec.Sender, &rec.SenderName, &rec.ChatName,
			&rec.AtMs, &fromMe, &group, &rec.Text, &raw, &live, &receipt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp history rows cannot be read. No target data was changed.")
		}
		rec.Source = ref("channel-message", rec.ChatID+"/"+messageID)
		rec.Channel = "whatsapp"
		rec.FromMe = fromMe != 0
		rec.Group = group != 0
		rec.Raw = []byte(raw)
		rec.Live = live != 0
		rec.Receipt = receipt
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

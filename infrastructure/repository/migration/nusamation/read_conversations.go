package nusamation

import (
	"context"
	"encoding/json"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// Conversations extracts importable conversation rows in source row order,
// folding in the label column. Session/channel state has no target equivalent
// and is reported once per row as FIELD_NOT_PORTABLE rather than dropped
// silently; whether the owning agent was imported is decided at target write
// time, where the ID map is available.
func (Reader) Conversations(ctx context.Context, root string) ([]domain.ConversationRecord, []domain.Issue, error) {
	db, version, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceConversations})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	labelColumn := "''"
	if version >= 14 {
		labelColumn = "label"
	}
	projectColumn := "''"
	if version >= 9 {
		projectColumn = "COALESCE(project_id, '')"
	}
	rows, err := db.QueryContext(ctx, `SELECT id, title, agent_id, cwd, model, config_options_json, routing_json,
		plan_json, usage_json, metadata_json, pinned, archived, created_at, updated_at, last_message_at, `+labelColumn+`, `+projectColumn+`
		FROM conversations ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "conversation rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.ConversationRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, title, agentID, cwd, model, configJSON, routingJSON, planJSON, usageJSON, metadataJSON, label string
		var pinned, archived int64
		var createdAt, updatedAt, lastMessageAt int64
		var projectID string
		if err := rows.Scan(&id, &title, &agentID, &cwd, &model, &configJSON, &routingJSON, &planJSON, &usageJSON,
			&metadataJSON, &pinned, &archived, &createdAt, &updatedAt, &lastMessageAt, &label, &projectID); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "conversation rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "conversation", IDParts: []string{id}}
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &ref, Field: "acp_session_id,status,origin_channel,origin_ref",
			Message: "live session and channel state have no target representation and were not imported", Retryable: false})
		records = append(records, domain.ConversationRecord{
			Source: ref, Title: title, Label: label, Agent: agentID, Project: projectID, Cwd: cwd, Model: model,
			ConfigOptions: json.RawMessage(configJSON), Routing: json.RawMessage(routingJSON),
			Plan: json.RawMessage(planJSON), Usage: json.RawMessage(usageJSON), Metadata: json.RawMessage(metadataJSON),
			Pinned: pinned != 0, Archived: archived != 0,
			CreatedAtMs: createdAt, UpdatedAtMs: updatedAt, LastMessageAtMs: lastMessageAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "conversation rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

// ConversationMessages extracts one conversation's messages in seq order.
// The content payload stays opaque here; role/kind interpretation belongs to
// the target writer. An unknown role is an item issue and the row is not
// imported.
func (Reader) ConversationMessages(ctx context.Context, root string, conversation domain.SourceRef) ([]domain.MessageRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceMessages})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	if len(conversation.IDParts) == 0 {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "conversation reference is empty. No target data was changed.")
	}
	rows, err := db.QueryContext(ctx, `SELECT id, seq, role, kind, text, content_json, metadata_json, status, channel,
		external_id, acp_message_id, tool_call_id, created_at, updated_at
		FROM messages WHERE conversation_id=? ORDER BY seq`, conversation.IDParts[0])
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "message rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.MessageRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, role, kind, text, contentJSON, metadataJSON, status, channel, externalID, acpMessageID, toolCallID string
		var seq, createdAt, updatedAt int64
		if err := rows.Scan(&id, &seq, &role, &kind, &text, &contentJSON, &metadataJSON, &status, &channel,
			&externalID, &acpMessageID, &toolCallID, &createdAt, &updatedAt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "message rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "message", IDParts: []string{conversation.IDParts[0], id}}
		switch role {
		case "user", "assistant", "system":
		default:
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "role",
				Message: "message role has no exact target equivalent", Retryable: false})
			continue
		}
		records = append(records, domain.MessageRecord{
			Source: ref, Conversation: conversation, Seq: seq, Role: role, Kind: kind, Text: text,
			Content: json.RawMessage(contentJSON), Metadata: json.RawMessage(metadataJSON), Status: status,
			Channel: channel, ExternalID: externalID, ACPMessageID: acpMessageID, ToolCallID: toolCallID,
			CreatedAtMs: createdAt, UpdatedAtMs: updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "message rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

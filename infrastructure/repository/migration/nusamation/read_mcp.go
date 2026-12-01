package nusamation

import (
	"context"
	"encoding/json"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// MCPServers extracts importable global MCP server rows in source row order.
// Env and header values are opened with the source key; transports outside
// stdio/http/sse are item issues.
func (Reader) MCPServers(ctx context.Context, root string) ([]domain.MCPServerRecord, []domain.Issue, error) {
	db, schemaVersion, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceMCP})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	key, _, err := loadSourceKey(root)
	if err != nil {
		return nil, nil, err
	}
	if key != nil {
		defer clearBytes(key)
	}
	if schemaVersion < 3 {
		return []domain.MCPServerRecord{}, []domain.Issue{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT id, name, transport, command, args_json, env_enc, url, headers_enc, enabled, created_at, updated_at FROM mcp_servers ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "MCP server rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.MCPServerRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, name, transport, command, argsJSON, envEnc, url, headersEnc string
		var enabled, createdAt, updatedAt int64
		if err := rows.Scan(&id, &name, &transport, &command, &argsJSON, &envEnc, &url, &headersEnc, &enabled, &createdAt, &updatedAt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "MCP server rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "mcp", IDParts: []string{id}}
		if transport != "stdio" && transport != "http" && transport != "sse" {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "transport",
				Message: "MCP transport has no exact target equivalent", Retryable: false})
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "args_json",
				Message: "MCP server args are not a JSON string array", Retryable: false})
			continue
		}
		var env, headers []domain.NamedSecret
		for _, column := range []struct {
			encoded string
			field   string
			out     *[]domain.NamedSecret
		}{
			{envEnc, "env_enc", &env},
			{headersEnc, "headers_enc", &headers},
		} {
			entries, unknown, err := decodeSecretList(column.encoded, key)
			if err != nil {
				clearSecretEntries(entries)
				return nil, nil, err
			}
			named := make([]domain.NamedSecret, 0, len(entries))
			for _, entry := range entries {
				named = append(named, domain.NamedSecret{Name: entry.Name, Value: domain.NewSecretPayload([]byte(entry.Value)), HasValue: entry.Value != ""})
			}
			clearSecretEntries(entries)
			*column.out = named
			if unknown {
				issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: column.field,
					Message: "secret entry contains an unknown field", Retryable: false})
			}
		}
		records = append(records, domain.MCPServerRecord{
			Source: ref, Name: name, Transport: transport, Command: command, Args: args,
			Env: env, URL: url, Headers: headers, Enabled: enabled != 0,
			CreatedAtMs: createdAt, UpdatedAtMs: updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "MCP server rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

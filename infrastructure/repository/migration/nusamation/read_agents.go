package nusamation

import (
	"context"
	"encoding/json"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// Agents extracts importable agent rows in source row order. Environment
// values are opened with the source key and carried as opaque payloads; a row
// whose encrypted environment cannot be opened is a fatal error because its
// secrets cannot be migrated.
func (Reader) Agents(ctx context.Context, root string) ([]domain.AgentRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceAgents})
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
	rows, err := db.QueryContext(ctx, `SELECT id, name, slug, description, command, args_json, env_enc, cwd, icon, color,
		enabled, auto_start, approval_policy, default_model, models_json, config_options_json, capabilities_json,
		auth_methods_json, status, last_error, last_probe_at, created_at, updated_at FROM agents ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "agent rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.AgentRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, name, slug, description, command, argsJSON, envEnc, cwd, icon, color string
		var enabled, autoStart int64
		var policy, defaultModel, modelsJSON, configJSON, capsJSON, authJSON, status, lastError string
		var lastProbeAt, createdAt, updatedAt int64
		if err := rows.Scan(&id, &name, &slug, &description, &command, &argsJSON, &envEnc, &cwd, &icon, &color,
			&enabled, &autoStart, &policy, &defaultModel, &modelsJSON, &configJSON, &capsJSON, &authJSON,
			&status, &lastError, &lastProbeAt, &createdAt, &updatedAt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "agent rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "agent", IDParts: []string{id}}
		entries, unknown, err := decodeSecretList(envEnc, key)
		if err != nil {
			clearSecretEntries(entries)
			return nil, nil, err
		}
		env := make([]domain.NamedSecret, 0, len(entries))
		for _, entry := range entries {
			env = append(env, domain.NamedSecret{Name: entry.Name, Value: domain.NewSecretPayload([]byte(entry.Value)), HasValue: entry.Value != ""})
		}
		clearSecretEntries(entries)
		if unknown {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "env_enc",
				Message: "secret entry contains an unknown field", Retryable: false})
		}
		var args []string
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "args_json",
				Message: "agent args are not a JSON string array", Retryable: false})
			continue
		}
		if command == "" {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "command",
				Message: "agent command is empty", Retryable: false})
			continue
		}
		if _, ok := enum.ParseApprovalPolicy(policy); !ok {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "approval_policy",
				Message: "approval policy has no exact target equivalent", Retryable: false})
			continue
		}
		records = append(records, domain.AgentRecord{
			Source: ref, Name: name, Slug: slug, Description: description, Command: command, Args: args,
			Env: env, Cwd: cwd, Icon: icon, Color: color, Enabled: enabled != 0, AutoStart: autoStart != 0,
			ApprovalPolicy: policy, DefaultModel: defaultModel,
			ConfigOptions: json.RawMessage(configJSON), Models: json.RawMessage(modelsJSON),
			Capabilities: json.RawMessage(capsJSON), AuthMethods: json.RawMessage(authJSON),
			Status: status, LastError: lastError, LastProbeAtMs: lastProbeAt,
			CreatedAtMs: createdAt, UpdatedAtMs: updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "agent rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

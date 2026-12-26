package repoplugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ListAccounts pages one plugin's accounts ordered by id. A non-empty query
// matches the account id or its address setting, case-insensitively; a
// positive limit bounds the page, zero answers every row.
func (r *Repository) ListAccounts(ctx context.Context, id valueobject.PluginID, query string, limit, offset int) ([]valueobject.PluginAccount, error) {
	limitArg := limit
	if limitArg <= 0 {
		limitArg = -1
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, config, password_ref FROM plugin_accounts
		WHERE plugin_id = ?
		  AND (instr(lower(id), lower(?)) > 0
		       OR instr(lower(COALESCE(json_extract(config, '$.address'), '')), lower(?)) > 0)
		ORDER BY id
		LIMIT ? OFFSET ?`, id.String(), query, query, limitArg, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []valueobject.PluginAccount
	for rows.Next() {
		account, err := r.scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

// ListReadyAccounts answers the rows that reference a vault key, ordered by
// id — pending accounts never reach the runtime projection.
func (r *Repository) ListReadyAccounts(ctx context.Context, id valueobject.PluginID) ([]valueobject.PluginAccount, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, config, password_ref FROM plugin_accounts
		WHERE plugin_id = ? AND password_ref <> ''
		ORDER BY id`, id.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []valueobject.PluginAccount
	for rows.Next() {
		account, err := r.scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

func (r *Repository) GetAccount(ctx context.Context, id valueobject.PluginID, account string) (valueobject.PluginAccount, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, config, password_ref FROM plugin_accounts WHERE plugin_id = ? AND id = ?`, id.String(), account)
	got, err := r.scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return valueobject.PluginAccount{}, apperror.New(apperror.StatusNotFound, "plugin account not found", err)
	}
	return got, err
}

// SaveAccount inserts on create and updates otherwise — never an upsert, so
// a duplicate create and a missing update answer 409 and 404.
func (r *Repository) SaveAccount(ctx context.Context, id valueobject.PluginID, account valueobject.PluginAccount, create bool) error {
	config := account.Config
	if config == nil {
		config = valueobject.PluginConfigValues{}
	}
	configRaw, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if create {
		_, err = r.db.ExecContext(ctx, `INSERT INTO plugin_accounts (plugin_id, id, config, password_ref) VALUES (?, ?, ?, ?)`,
			id.String(), account.ID, string(configRaw), account.PasswordRef)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return apperror.New(apperror.StatusConflict, "plugin account already exists", err)
			}
			if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				return apperror.New(apperror.StatusNotFound, "plugin not found", err)
			}
			return err
		}
		r.changed(id.String(), false)
		return nil
	}
	res, err := r.db.ExecContext(ctx, `UPDATE plugin_accounts SET config = ?, password_ref = ? WHERE plugin_id = ? AND id = ?`,
		string(configRaw), account.PasswordRef, id.String(), account.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin account not found", nil)
	}
	r.changed(id.String(), false)
	return nil
}

func (r *Repository) DeleteAccount(ctx context.Context, id valueobject.PluginID, account string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plugin_accounts WHERE plugin_id = ? AND id = ?`, id.String(), account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin account not found", nil)
	}
	r.changed(id.String(), false)
	return nil
}

// HasReadyAccount answers whether any row points at a vault key — the cheap
// existence check the plugin view uses for hasReadyAccount.
func (r *Repository) HasReadyAccount(ctx context.Context, id valueobject.PluginID) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plugin_accounts WHERE plugin_id = ? AND password_ref <> '')`, id.String()).Scan(&exists)
	return exists, err
}

type accountScanner interface{ Scan(dest ...any) error }

func (r *Repository) scanAccount(row accountScanner) (valueobject.PluginAccount, error) {
	var id, configRaw, passwordRef string
	if err := row.Scan(&id, &configRaw, &passwordRef); err != nil {
		return valueobject.PluginAccount{}, err
	}
	config := valueobject.PluginConfigValues{}
	if configRaw != "" {
		if err := json.Unmarshal([]byte(configRaw), &config); err != nil {
			return valueobject.PluginAccount{}, err
		}
	}
	return valueobject.PluginAccount{ID: id, Config: config, PasswordRef: passwordRef}, nil
}

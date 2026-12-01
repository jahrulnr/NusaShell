// Package nusamation reads an explicit offline NusaMation snapshot. It opens
// SQLite immutable/read-only, validates selected secrets in memory, and emits
// only counts, issues, fingerprints, and confined path plans.
package nusamation

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
	_ "modernc.org/sqlite"
)

const sourceKeyDomain = "nusashell/bl34/source-key/v1"

type Snapshot = domain.SourceSnapshot

type snapshotState struct {
	domain.SourceSnapshot
	missingUploads     map[string]bool
	uploadSizeMismatch map[string]bool
	blockedItems       map[domain.SurfaceID]map[string]bool
}

type Reader struct{}

func NewReader() Reader { return Reader{} }

var _ domain.MigrationSourceReader = Reader{}

func newSnapshot() *snapshotState {
	counts := make(map[domain.SurfaceID]domain.Counts, len(domain.AllSurfaces()))
	issues := make(map[domain.SurfaceID][]domain.Issue, len(domain.AllSurfaces()))
	for _, surface := range domain.AllSurfaces() {
		counts[surface] = domain.Counts{}
		issues[surface] = []domain.Issue{}
	}
	return &snapshotState{
		Counts: counts, Issues: issues,
		missingUploads: map[string]bool{}, uploadSizeMismatch: map[string]bool{},
		blockedItems: map[domain.SurfaceID]map[string]bool{},
	}
}

// Read performs one complete read-only source phase. The DB, selected file
// manifest, and key HMAC are checked again before the snapshot is returned.
func (Reader) Read(ctx context.Context, root string, effective []domain.SurfaceID) (Snapshot, error) {
	if !filepath.IsAbs(root) {
		return Snapshot{}, fail("SOURCE_PATH_INVALID", "--from must be an OS-native absolute path. No target data was changed.")
	}
	canonical, err := pathutil.Canonical(root)
	if err != nil {
		return Snapshot{}, fail("SOURCE_PATH_INVALID", "source path cannot be canonicalized; provide a readable offline snapshot directory. No target data was changed.")
	}
	if pathutil.IsRoot(canonical) {
		return Snapshot{}, fail("SOURCE_PATH_INVALID", "source path must not be a filesystem root. No target data was changed.")
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return Snapshot{}, fail("SOURCE_PATH_INVALID", "source path must be an existing directory. No target data was changed.")
	}
	dbPath := filepath.Join(canonical, "nusamation.db")
	dbInfo, err := os.Lstat(dbPath)
	if err != nil || dbInfo.Mode()&os.ModeSymlink != 0 || !dbInfo.Mode().IsRegular() {
		return Snapshot{}, fail("SOURCE_PATH_INVALID", "source nusamation.db must be a regular file, not a symlink. No target data was changed.")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + suffix); err == nil {
			return Snapshot{}, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source has WAL/SHM state; stop NusaMation, checkpoint, and supply a clean offline copy. No target data was changed.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return Snapshot{}, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source WAL/SHM state cannot be inspected; supply a clean offline copy. No target data was changed.")
		}
	}
	initialDBHash, err := hashFile(dbPath)
	if err != nil {
		return Snapshot{}, fail("SOURCE_FINGERPRINT_MISMATCH", "source database changed while it was being fingerprinted. No target data was changed.")
	}
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return Snapshot{}, fail("SOURCE_SCHEMA_UNSUPPORTED", "source database cannot be opened immutable/read-only. No target data was changed.")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()
	if _, err := db.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return Snapshot{}, fail("SOURCE_SCHEMA_UNSUPPORTED", "source database cannot be placed in query-only mode. No target data was changed.")
	}
	var schemaVersion int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schemaVersion); err != nil {
		return Snapshot{}, fail("SOURCE_SCHEMA_UNSUPPORTED", "source user_version cannot be read. No target data was changed.")
	}
	if schemaVersion < 1 || schemaVersion > 14 {
		return Snapshot{}, fail("SOURCE_SCHEMA_UNSUPPORTED", fmt.Sprintf("source schema version %d is outside 1..14; use a supported offline snapshot. No target data was changed.", schemaVersion))
	}
	tables, err := readTables(ctx, db)
	if err != nil {
		return Snapshot{}, fail("SOURCE_SCHEMA_UNSUPPORTED", "source schema cannot be inspected. No target data was changed.")
	}
	if err := validateSchema(ctx, db, tables, schemaVersion, effective); err != nil {
		return Snapshot{}, err
	}

	snapshot := newSnapshot()
	snapshot.Root = canonical
	snapshot.SchemaVersion = schemaVersion
	initialEntries, err := collectInventory(ctx, db, canonical, effective, snapshot)
	if err != nil {
		return Snapshot{}, err
	}
	key, initialKeyHMAC, err := loadSourceKey(canonical)
	if err != nil {
		return Snapshot{}, err
	}
	defer clearBytes(key)
	initialFingerprint := domain.SourceFingerprint{
		DBSHA256: initialDBHash, ManifestSHA256: digestManifest(initialEntries),
		SecretKeyHMAC: initialKeyHMAC, SecretKeyPresent: key != nil, SchemaVersion: schemaVersion,
	}
	planHash := sha256.New()
	writePlanHeader(planHash, schemaVersion, effective)
	if err := scanSelected(ctx, db, tables, schemaVersion, effective, key, snapshot, planHash); err != nil {
		return Snapshot{}, err
	}
	scanExcluded(ctx, db, tables, snapshot)
	if err := validateReferences(ctx, db, tables, schemaVersion, effective, snapshot); err != nil {
		return Snapshot{}, err
	}
	writePlanIssues(planHash, snapshot)

	finalInventorySnapshot := newSnapshot()
	finalEntries, inventoryErr := collectInventory(ctx, db, canonical, effective, finalInventorySnapshot)
	finalKey, finalKeyHMAC, finalKeyErr := loadSourceKey(canonical)
	clearBytes(finalKey)
	finalDBHash, finalDBErr := hashFile(dbPath)
	if inventoryErr != nil || finalKeyErr != nil || finalDBErr != nil || !sameManifest(initialEntries, finalEntries) {
		return Snapshot{}, fail("SOURCE_FINGERPRINT_MISMATCH", "source database, selected files, or secret key changed during preflight; retry with a frozen offline copy. No target data was changed.")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + suffix); err == nil {
			return Snapshot{}, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source WAL/SHM state appeared during preflight; retry with a frozen offline copy. No target data was changed.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return Snapshot{}, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source WAL/SHM state cannot be rechecked. No target data was changed.")
		}
	}
	if err := db.Close(); err != nil {
		return Snapshot{}, fail("SOURCE_FINGERPRINT_MISMATCH", "source read handle could not close cleanly; no target data was changed.")
	}
	finalFingerprint := domain.SourceFingerprint{
		DBSHA256: finalDBHash, ManifestSHA256: digestManifest(finalEntries),
		SecretKeyHMAC: finalKeyHMAC, SecretKeyPresent: finalKey != nil, SchemaVersion: schemaVersion,
	}
	if initialFingerprint != finalFingerprint {
		return Snapshot{}, fail("SOURCE_FINGERPRINT_MISMATCH", "source fingerprint changed during preflight; retry with a frozen offline copy. No target data was changed.")
	}
	snapshot.Fingerprint = finalFingerprint
	snapshot.PlanDigest = hex.EncodeToString(planHash.Sum(nil))
	return snapshot.SourceSnapshot, nil
}

func sqliteReadOnlyURI(path string) string {
	slashPath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	return (&url.URL{Scheme: "file", Path: slashPath, RawQuery: "mode=ro&immutable=1"}).String()
}

func readTables(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables[name] = true
	}
	return tables, rows.Err()
}

type surfaceSpec struct {
	surface       domain.SurfaceID
	table         string
	minVersion    int
	columns       []string
	secretColumns []string
	where         string
}

var surfaceSpecs = []surfaceSpec{
	{domain.SurfaceSettings, "settings", 1, []string{"key", "value", "updated_at"}, []string{"value"}, ""},
	{domain.SurfaceAgents, "agents", 1, []string{"id", "env_enc", "approval_policy", "enabled"}, []string{"env_enc"}, ""},
	{domain.SurfaceMCP, "mcp_servers", 1, []string{"id", "transport", "env_enc", "headers_enc"}, []string{"env_enc", "headers_enc"}, ""},
	{domain.SurfaceProjects, "projects", 9, []string{"id", "name", "root_paths", "pinned", "created_at", "updated_at"}, nil, ""},
	{domain.SurfaceConversations, "conversations", 1, []string{"id", "agent_id"}, nil, ""},
	{domain.SurfaceMessages, "messages", 1, []string{"id", "conversation_id", "seq", "role", "kind"}, nil, ""},
	{domain.SurfaceLabels, "conversations", 14, []string{"id", "label"}, nil, `WHERE label <> ''`},
	{domain.SurfaceUploads, "uploads", 1, []string{"id", "conversation_id", "message_id", "path", "size"}, nil, ""},
	{domain.SurfaceAutomations, "automations", 4, []string{"id", "agent_id", "conversation_id", "schedule", "timezone"}, nil, ""},
	{domain.SurfaceAutomationRuns, "automation_runs", 4, []string{"id", "automation_id", "conversation_id", "status"}, nil, ""},
	{domain.SurfaceApprovalRules, "approval_rules", 1, []string{"id", "scope", "agent_id", "conversation_id", "tool_name", "tool_kind", "action"}, nil, ""},
	{domain.SurfaceChannelLinks, "channel_links", 1, []string{"id", "conversation_id", "channel"}, nil, ""},
	{domain.SurfaceChannelHistory, "whatsapp_messages", 6, []string{"chat_jid", "message_id"}, nil, ""},
	{domain.SurfaceBrowserHistory, "browser_history", 11, []string{"profile", "url", "visits"}, nil, ""},
	{domain.SurfaceBrowserLogins, "browser_credentials", 11, []string{"id", "password_enc"}, []string{"password_enc"}, ""},
}

func validateSchema(ctx context.Context, db *sql.DB, tables map[string]bool, version int, effective []domain.SurfaceID) error {
	for _, required := range []string{"settings", "agents", "conversations", "messages", "uploads"} {
		if !tables[required] {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", fmt.Sprintf("source schema is missing required table %q. No target data was changed.", required))
		}
	}
	selected := surfaceSet(effective)
	for _, spec := range surfaceSpecs {
		if !selected[spec.surface] || version < spec.minVersion {
			continue
		}
		if !tables[spec.table] {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", fmt.Sprintf("source schema version %d is missing selected table %q. No target data was changed.", version, spec.table))
		}
		columns, err := readColumns(ctx, db, spec.table)
		if err != nil {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "selected source columns cannot be inspected. No target data was changed.")
		}
		for _, column := range spec.columns {
			if !columns[column] {
				return fail("SOURCE_SCHEMA_UNSUPPORTED", fmt.Sprintf("selected source table %q is missing required column %q. No target data was changed.", spec.table, column))
			}
		}
	}
	return nil
}

func readColumns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

func surfaceSet(surfaces []domain.SurfaceID) map[domain.SurfaceID]bool {
	set := make(map[domain.SurfaceID]bool, len(surfaces))
	for _, surface := range surfaces {
		set[surface] = true
	}
	return set
}

func scanSelected(ctx context.Context, db *sql.DB, tables map[string]bool, version int, effective []domain.SurfaceID, key []byte, snapshot *snapshotState, planHash hash.Hash) error {
	selected := surfaceSet(effective)
	for _, spec := range surfaceSpecs {
		if !selected[spec.surface] || version < spec.minVersion || !tables[spec.table] {
			continue
		}
		err := scanTable(ctx, db, spec.table, spec.where, spec.secretColumns, planHash, func(columns map[string]any) error {
			return classifyRow(spec.surface, columns, key, snapshot)
		})
		if err != nil {
			if errors.Is(err, domain.ErrSourceSecretUnreadable) {
				return err
			}
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "selected source rows cannot be read safely. No target data was changed.")
		}
	}
	if selected[domain.SurfaceBrowserRecordings] {
		// Inventory already counted recording directories and their files.
	}
	if selected[domain.SurfaceWhatsAppDevice] {
		path := filepath.Join(snapshot.Root, "whatsapp.db")
		if info, err := os.Lstat(path); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return fail("SOURCE_PATH_ESCAPE", "whatsapp.db must be a regular confined source file. No target data was changed.")
			}
			counts := snapshot.Counts[domain.SurfaceWhatsAppDevice]
			counts.Source++
			counts.Imported++
			snapshot.Counts[domain.SurfaceWhatsAppDevice] = counts
		} else if !errors.Is(err, os.ErrNotExist) {
			return fail("SOURCE_PATH_INVALID", "whatsapp.db cannot be inspected. No target data was changed.")
		}
	}
	return nil
}

func scanTable(ctx context.Context, db *sql.DB, table, where string, secretColumns []string, planHash hash.Hash, classify func(map[string]any) error) error {
	query := `SELECT * FROM "` + table + `" ` + where + ` ORDER BY rowid`
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	secrets := make(map[string]bool, len(secretColumns))
	for _, column := range secretColumns {
		secrets[column] = true
	}
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		row := make(map[string]any, len(columns))
		planRow := make(map[string]any, len(columns))
		for i, column := range columns {
			value := values[i]
			row[column] = value
			if secrets[column] {
				value = opaqueValueDigest(value)
			}
			planRow[column] = value
		}
		raw, err := json.Marshal(planRow)
		if err != nil {
			return err
		}
		writePlanBytes(planHash, []byte(table))
		writePlanBytes(planHash, raw)
		if err := classify(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

func classifyRow(surface domain.SurfaceID, row map[string]any, key []byte, snapshot *snapshotState) error {
	counts := snapshot.Counts[surface]
	counts.Source++
	counts.Imported++
	id := sourceRowID(surface, row)
	field := ""
	code := ""
	message := ""
	unsupported := false
	blocked := false
	switch surface {
	case domain.SurfaceSettings:
		keyName, _ := row["key"].(string)
		value, _ := row["value"].(string)
		switch {
		case keyName == "channel.whatsapp.settings", keyName == "channel.telegram.settings", keyName == "agent.defaults":
		case keyName == "channel.telegram.token":
			if err := validateStandaloneSecret(value, key); err != nil {
				return err
			}
			if value != "" {
				addSecretCount(snapshot, 1)
			}
		case keyName == "channel.telegram.offset", keyName == "routing.defaults", keyName == "notify.enabled", keyName == "app.installed_at", keyName == "update.notified", keyName == "update.status", keyName == "orchestration.enabled", strings.HasPrefix(keyName, "auth."):
			counts.Imported--
			counts.Skipped++
		default:
			counts.Imported--
			counts.Unsupported++
			unsupported = true
			field, code, message = "key", "UNSUPPORTED_FIELD", "setting key is outside the migration allowlist"
		}
	case domain.SurfaceAgents:
		policy, _ := row["approval_policy"].(string)
		if _, ok := enum.ParseApprovalPolicy(policy); !ok {
			counts.Imported--
			counts.Blocked++
			blocked = true
			field, code, message = "approval_policy", "UNSUPPORTED_FIELD", "approval policy has no exact target equivalent"
		}
		if enabled, ok := row["enabled"].(int64); ok && enabled == 0 {
			counts.Unsupported++
			unsupported = true
			field, code, message = "enabled", "AGENT_ENABLED_UNSUPPORTED", "disabled agent state has no exact target equivalent"
		}
		secretCount, unknown, err := openSecretList(stringValue(row["env_enc"]), key)
		if err != nil {
			return err
		}
		addSecretCount(snapshot, secretCount)
		if unknown {
			counts.Unsupported++
			unsupported = true
			field, code, message = "env_enc", "UNSUPPORTED_FIELD", "secret entry contains an unknown field"
		}
	case domain.SurfaceMCP:
		transport, _ := row["transport"].(string)
		if transport != "stdio" && transport != "http" && transport != "sse" {
			counts.Imported--
			counts.Blocked++
			blocked = true
			field, code, message = "transport", "UNSUPPORTED_FIELD", "MCP transport has no exact target equivalent"
		}
		for _, column := range []string{"env_enc", "headers_enc"} {
			secretCount, unknown, err := openSecretList(stringValue(row[column]), key)
			if err != nil {
				return err
			}
			addSecretCount(snapshot, secretCount)
			if unknown {
				counts.Unsupported++
				unsupported = true
				field, code, message = column, "UNSUPPORTED_FIELD", "secret entry contains an unknown field"
			}
		}
	case domain.SurfaceProjects:
		if _, ok := parseProjectRootPaths(stringValue(row["root_paths"])); !ok {
			counts.Imported--
			counts.Unsupported++
			unsupported = true
			field, code, message = "root_paths", "UNSUPPORTED_FIELD", "project root paths are not a JSON array of absolute paths"
		}
	case domain.SurfaceMessages:
		role, _ := row["role"].(string)
		kind, _ := row["kind"].(string)
		if !knownRole(role) || !knownMessageKind(kind) {
			counts.Imported--
			counts.Blocked++
			blocked = true
			field, code, message = "role/kind", "UNSUPPORTED_FIELD", "message role or kind has no exact target equivalent"
		}
	case domain.SurfaceUploads:
		uploadID, _ := row["id"].(string)
		if snapshot.missingUploads[uploadID] || snapshot.uploadSizeMismatch[uploadID] {
			counts.Imported--
			counts.Blocked++
			blocked = true
			field, code, message = "path", "SOURCE_FILE_MISSING", "referenced upload is missing or does not match its declared size"
		}
	case domain.SurfaceApprovalRules:
		if !exactApprovalRule(row) {
			counts.Imported--
			counts.Skipped++
			counts.Unsupported++
			unsupported = true
			field, code, message = "scope/tool_kind/action", "NON_EQUIVALENT_APPROVAL", "approval rule cannot map without broadening its scope"
		}
	case domain.SurfaceBrowserLogins:
		if stringValue(row["password_enc"]) != "" {
			if err := validateBrowserPassword(stringValue(row["password_enc"]), key); err != nil {
				return err
			}
			addSecretCount(snapshot, 1)
		}
	}
	if blocked || unsupported {
		ref := &domain.SourceRef{Kind: sourceKind(surface), IDParts: []string{id}}
		snapshot.Issues[surface] = append(snapshot.Issues[surface], domain.Issue{Code: code, Source: ref, Field: field, Message: message, Retryable: false})
	}
	if blocked {
		if snapshot.blockedItems[surface] == nil {
			snapshot.blockedItems[surface] = map[string]bool{}
		}
		snapshot.blockedItems[surface][id] = true
	}
	snapshot.Counts[surface] = counts
	return nil
}

func sourceKind(surface domain.SurfaceID) string {
	switch surface {
	case domain.SurfaceChannelHistory:
		return "channel-message"
	case domain.SurfaceBrowserHistory:
		return "browser-history"
	case domain.SurfaceBrowserRecordings:
		return "browser-recording"
	case domain.SurfaceWhatsAppDevice:
		return "whatsapp-device"
	default:
		return string(surface)
	}
}

func sourceRowID(surface domain.SurfaceID, row map[string]any) string {
	if id := stringValue(row["id"]); id != "" {
		return id
	}
	if surface == domain.SurfaceChannelHistory {
		return stringValue(row["chat_jid"]) + "/" + stringValue(row["message_id"])
	}
	if surface == domain.SurfaceBrowserHistory {
		return stringValue(row["profile"]) + "/" + stringValue(row["url"])
	}
	if surface == domain.SurfaceSettings {
		return stringValue(row["key"])
	}
	return "unknown"
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func knownRole(role string) bool {
	switch role {
	case "user", "assistant", "system", "tool", "developer":
		return true
	default:
		return false
	}
}

func knownMessageKind(kind string) bool {
	switch kind {
	case "text", "thought", "tool", "error", "notice", "system":
		return true
	default:
		return false
	}
}

func exactApprovalRule(row map[string]any) bool {
	scope, _ := row["scope"].(string)
	agent, _ := row["agent_id"].(string)
	conversation, _ := row["conversation_id"].(string)
	toolName, _ := row["tool_name"].(string)
	kind, _ := row["tool_kind"].(string)
	action, _ := row["action"].(string)
	if scope != "conversation" || conversation == "" || agent != "" || toolName != "" || action != "allow" {
		return false
	}
	switch enum.ToolAction(kind) {
	case enum.ToolActionRead, enum.ToolActionEdit, enum.ToolActionDelete, enum.ToolActionMove,
		enum.ToolActionSearch, enum.ToolActionExecute, enum.ToolActionThink, enum.ToolActionFetch,
		enum.ToolActionSwitchMode, enum.ToolActionOther:
		return true
	default:
		return false
	}
}

func addSecretCount(snapshot *snapshotState, count int) {
	if count == 0 {
		return
	}
	secretCounts := snapshot.Counts[domain.SurfaceSecrets]
	secretCounts.Source += int64(count)
	secretCounts.Imported += int64(count)
	snapshot.Counts[domain.SurfaceSecrets] = secretCounts
}

func opaqueValueDigest(value any) any {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func writePlanHeader(planHash hash.Hash, schemaVersion int, effective []domain.SurfaceID) {
	writePlanBytes(planHash, []byte("nusashell/bl34/plan/v1"))
	writePlanBytes(planHash, []byte(domain.SourceKind))
	writePlanBytes(planHash, fmt.Appendf(nil, "%d", schemaVersion))
	for _, surface := range effective {
		writePlanBytes(planHash, []byte(surface))
	}
	writePlanBytes(planHash, []byte("whatsapp-excluded-unless-selected;exact-approval;no-external-effects;source-named-workspace"))
}

func writePlanIssues(planHash hash.Hash, snapshot *snapshotState) {
	for _, surface := range domain.AllSurfaces() {
		issues := snapshot.Issues[surface]
		if len(issues) == 0 {
			continue
		}
		raw, _ := json.Marshal(struct {
			Surface domain.SurfaceID `json:"surface"`
			Issues  []domain.Issue   `json:"issues"`
		}{surface, issues})
		writePlanBytes(planHash, raw)
	}
}

func writePlanBytes(planHash hash.Hash, value []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	planHash.Write(size[:])
	planHash.Write(value)
}

func clearBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func hashFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", fmt.Errorf("file is not a regular confined object")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return "", fmt.Errorf("file identity changed while opening")
	}
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sameManifest(a, b []fileEntry) bool {
	if len(a) != len(b) {
		return false
	}
	byPath := make(map[string]fileEntry, len(a))
	for _, entry := range a {
		byPath[entry.Relative] = entry
	}
	for _, entry := range b {
		if prior, ok := byPath[entry.Relative]; !ok || prior != entry {
			return false
		}
	}
	return true
}

func digestManifest(entries []fileEntry) string {
	ordered := append([]fileEntry(nil), entries...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Relative < ordered[j].Relative })
	h := sha256.New()
	for _, entry := range ordered {
		writePlanBytes(h, []byte(filepath.ToSlash(entry.Relative)))
		writePlanBytes(h, fmt.Appendf(nil, "%d", entry.Size))
		writePlanBytes(h, []byte(entry.SHA256))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *snapshotState) addIssue(surface domain.SurfaceID, code, field, message string, source *domain.SourceRef) {
	s.Issues[surface] = append(s.Issues[surface], domain.Issue{Code: code, Source: source, Field: field, Message: message, Retryable: false})
}

func keyedSourceHMAC(key []byte) string {
	if key == nil {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte(sourceKeyDomain))
	return hex.EncodeToString(h.Sum(nil))
}

package nusamation

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
)

type fileEntry struct {
	Relative string
	Size     int64
	SHA256   string
}

func collectInventory(ctx context.Context, db *sql.DB, root string, effective []domain.SurfaceID, snapshot *snapshotState) ([]fileEntry, error) {
	selected := surfaceSet(effective)
	entriesByPath := map[string]fileEntry{}
	addFile := func(path, relative string) error {
		relative = filepath.Clean(relative)
		if _, exists := entriesByPath[relative]; exists {
			return nil
		}
		if err := rejectSymlinkComponents(root, relative); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fail("SOURCE_PATH_ESCAPE", "selected source file is a symlink or non-regular object; symlinks are not followed. No target data was changed.")
		}
		digest, err := hashFile(path)
		if err != nil {
			return fail("SOURCE_FINGERPRINT_MISMATCH", "selected source file changed while it was being fingerprinted. No target data was changed.")
		}
		entriesByPath[relative] = fileEntry{Relative: relative, Size: info.Size(), SHA256: digest}
		return nil
	}

	if selected[domain.SurfaceSecrets] {
		path := filepath.Join(root, "secret.key")
		if _, err := os.Lstat(path); err == nil {
			if err := addFile(path, "secret.key"); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fail("SOURCE_SECRET_UNREADABLE", "source secret key cannot be inspected. No target data was changed.")
		}
	}

	if selected[domain.SurfaceWorkspace] {
		workspaceRoot := filepath.Join(root, "workspace")
		if info, err := os.Lstat(workspaceRoot); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return nil, fail("SOURCE_PATH_ESCAPE", "workspace root must be a real directory, not a symlink/junction. No target data was changed.")
			}
			err := filepath.WalkDir(workspaceRoot, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return fail("SOURCE_PATH_ESCAPE", "workspace tree cannot be inspected safely. No target data was changed.")
				}
				relative, err := filepath.Rel(workspaceRoot, path)
				if err != nil || relative == "." {
					return err
				}
				if entry.Type()&os.ModeSymlink != 0 {
					return fail("SOURCE_PATH_ESCAPE", "workspace contains a symlink/junction; symlinks are not followed. No target data was changed.")
				}
				if entry.IsDir() {
					if relative != "." && !strings.ContainsRune(relative, filepath.Separator) && excludedWorkspaceDir(entry.Name()) {
						counts := snapshot.Counts[domain.SurfaceWorkspace]
						counts.Source++
						counts.Skipped++
						snapshot.Counts[domain.SurfaceWorkspace] = counts
						return filepath.SkipDir
					}
					return nil
				}
				if !entry.Type().IsRegular() {
					return fail("SOURCE_PATH_ESCAPE", "workspace contains a non-regular object. No target data was changed.")
				}
				if err := addFile(path, filepath.Join("workspace", relative)); err != nil {
					return err
				}
				snapshot.WorkspacePaths = append(snapshot.WorkspacePaths, relative)
				counts := snapshot.Counts[domain.SurfaceWorkspace]
				counts.Source++
				counts.Imported++
				snapshot.Counts[domain.SurfaceWorkspace] = counts
				return nil
			})
			if err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fail("SOURCE_PATH_ESCAPE", "workspace root cannot be inspected. No target data was changed.")
		}
	}

	if selected[domain.SurfaceUploads] {
		rows, err := db.QueryContext(ctx, `SELECT id,path,size FROM uploads ORDER BY rowid`)
		if err != nil {
			return nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload references cannot be read. No target data was changed.")
		}
		for rows.Next() {
			var id, declaredPath string
			var declaredSize int64
			if err := rows.Scan(&id, &declaredPath, &declaredSize); err != nil {
				rows.Close()
				return nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload references cannot be decoded. No target data was changed.")
			}
			sourcePath := declaredPath
			if !filepath.IsAbs(sourcePath) {
				sourcePath = filepath.Join(root, sourcePath)
			}
			lexical := filepath.Clean(sourcePath)
			lexicalRelative, relErr := filepath.Rel(root, lexical)
			if relErr != nil || !pathutil.IsWithin(root, lexical) {
				rows.Close()
				return nil, outsideRootUploadError()
			}
			if err := rejectSymlinkComponents(root, lexicalRelative); err != nil {
				rows.Close()
				return nil, err
			}
			canonical, err := pathutil.Canonical(sourcePath)
			if err != nil || !pathutil.IsWithin(root, canonical) {
				rows.Close()
				return nil, outsideRootUploadError()
			}
			relative, _ := filepath.Rel(root, canonical)
			if err := rejectSymlinkComponents(root, relative); err != nil {
				rows.Close()
				return nil, err
			}
			info, err := os.Lstat(canonical)
			if errors.Is(err, os.ErrNotExist) {
				snapshot.missingUploads[id] = true
				snapshot.addIssue(domain.SurfaceUploads, "SOURCE_FILE_MISSING", "path", "referenced upload file is absent from the offline snapshot", &domain.SourceRef{Kind: "upload", IDParts: []string{id}})
				continue
			}
			if err != nil {
				rows.Close()
				return nil, fail("SOURCE_PATH_INVALID", "upload file cannot be inspected. No target data was changed.")
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				rows.Close()
				return nil, fail("SOURCE_PATH_ESCAPE", "upload must be a regular confined file. No target data was changed.")
			}
			if info.Size() != declaredSize {
				snapshot.uploadSizeMismatch[id] = true
				snapshot.addIssue(domain.SurfaceUploads, "UNSUPPORTED_FIELD", "size", "upload size does not match its declared source metadata", &domain.SourceRef{Kind: "upload", IDParts: []string{id}})
			}
			if err := addFile(canonical, relative); err != nil {
				rows.Close()
				return nil, err
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload references cannot be read completely. No target data was changed.")
		}
		rows.Close()
	}

	if selected[domain.SurfaceBrowserRecordings] {
		recordingsRoot := filepath.Join(root, "browser-recordings")
		if info, err := os.Lstat(recordingsRoot); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return nil, fail("SOURCE_PATH_ESCAPE", "browser recording root must be a real directory, not a symlink/junction. No target data was changed.")
			}
			entries, err := os.ReadDir(recordingsRoot)
			if err != nil {
				return nil, fail("SOURCE_PATH_ESCAPE", "browser recordings cannot be inspected. No target data was changed.")
			}
			for _, entry := range entries {
				if entry.Type()&os.ModeSymlink != 0 {
					return nil, fail("SOURCE_PATH_ESCAPE", "browser recording is a symlink/junction; symlinks are not followed. No target data was changed.")
				}
				if !entry.IsDir() {
					return nil, fail("SOURCE_PATH_ESCAPE", "browser recording root contains a non-directory object. No target data was changed.")
				}
				recordingRoot := filepath.Join(recordingsRoot, entry.Name())
				counts := snapshot.Counts[domain.SurfaceBrowserRecordings]
				counts.Source++
				metaPath := filepath.Join(recordingRoot, "meta.json")
				metaInfo, err := os.Lstat(metaPath)
				if err != nil || metaInfo.Mode()&os.ModeSymlink != 0 || !metaInfo.Mode().IsRegular() {
					counts.Blocked++
					snapshot.addIssue(domain.SurfaceBrowserRecordings, "SOURCE_FILE_MISSING", "meta.json", "browser recording metadata is absent or not a regular file", &domain.SourceRef{Kind: "browser-recording", IDParts: []string{entry.Name()}})
				} else {
					counts.Imported++
				}
				snapshot.Counts[domain.SurfaceBrowserRecordings] = counts
				err = filepath.WalkDir(recordingRoot, func(path string, item fs.DirEntry, walkErr error) error {
					if walkErr != nil {
						return fail("SOURCE_PATH_ESCAPE", "browser recording files cannot be inspected. No target data was changed.")
					}
					if item.Type()&os.ModeSymlink != 0 {
						return fail("SOURCE_PATH_ESCAPE", "browser recording contains a symlink/junction. No target data was changed.")
					}
					if item.IsDir() {
						return nil
					}
					if !item.Type().IsRegular() {
						return fail("SOURCE_PATH_ESCAPE", "browser recording contains a non-regular object. No target data was changed.")
					}
					relative, err := filepath.Rel(root, path)
					if err != nil {
						return err
					}
					return addFile(path, relative)
				})
				if err != nil {
					return nil, err
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fail("SOURCE_PATH_ESCAPE", "browser recording root cannot be inspected. No target data was changed.")
		}
	}

	if selected[domain.SurfaceWhatsAppDevice] {
		path := filepath.Join(root, "whatsapp.db")
		if _, err := os.Lstat(path); err == nil {
			if err := addFile(path, "whatsapp.db"); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fail("SOURCE_PATH_INVALID", "whatsapp.db cannot be inspected. No target data was changed.")
		}
	}

	entries := make([]fileEntry, 0, len(entriesByPath))
	for _, entry := range entriesByPath {
		entries = append(entries, entry)
	}
	return entries, nil
}

func outsideRootUploadError() error {
	message := "upload path leaves the declared source root; import from the original NusaMation data directory instead of a copy. No target data was changed."
	return &publicMessageError{err: fail("SOURCE_PATH_ESCAPE", message), message: message}
}

func excludedWorkspaceDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", "node_modules", ".cache", "cache", "logs", "docs", "browser", "browser-profile", "dist", "build":
		return true
	default:
		return false
	}
}

func rejectSymlinkComponents(root, relative string) error {
	current := root
	clean := filepath.Clean(relative)
	if clean == "." || filepath.IsAbs(clean) || !pathutil.IsWithin(root, filepath.Join(root, clean)) {
		return fail("SOURCE_PATH_ESCAPE", "selected source path escapes its declared root. No target data was changed.")
	}
	for part := range strings.SplitSeq(clean, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fail("SOURCE_PATH_ESCAPE", "selected source path cannot be inspected safely. No target data was changed.")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fail("SOURCE_PATH_ESCAPE", "selected source path traverses a symlink/junction. No target data was changed.")
		}
	}
	return nil
}

func scanExcluded(ctx context.Context, db *sql.DB, tables map[string]bool, snapshot *snapshotState) {
	countTable := func(surface domain.SurfaceID, table, where string) {
		if !tables[table] {
			return
		}
		query := `SELECT COUNT(*) FROM "` + table + `" ` + where
		var count int64
		if err := db.QueryRowContext(ctx, query).Scan(&count); err == nil {
			counts := snapshot.Counts[surface]
			counts.Source = count
			counts.Skipped = count
			snapshot.Counts[surface] = counts
		}
	}
	countTable(domain.SurfaceWebSessions, "sessions", "")
	countTable(domain.SurfacePendingApprovals, "approvals", `WHERE status='pending'`)
	countTable(domain.SurfaceLiveRuntime, "turns", `WHERE status IN ('queued','running','waiting_approval')`)
	if entries, err := os.ReadDir(filepath.Join(snapshot.Root, "picks")); err == nil {
		counts := snapshot.Counts[domain.SurfacePicks]
		for _, entry := range entries {
			if !entry.IsDir() {
				counts.Source++
				counts.Skipped++
			}
		}
		snapshot.Counts[domain.SurfacePicks] = counts
	}
	if entries, err := os.ReadDir(filepath.Join(snapshot.Root, "browser-profiles")); err == nil {
		counts := snapshot.Counts[domain.SurfaceBrowserProfiles]
		for _, entry := range entries {
			if entry.IsDir() {
				counts.Source++
				counts.Skipped++
			}
		}
		snapshot.Counts[domain.SurfaceBrowserProfiles] = counts
	}
}

type referenceCheck struct {
	surface     domain.SurfaceID
	childTable  string
	childID     string
	parentTable string
	parentID    string
	minVersion  int
}

var referenceChecks = []referenceCheck{
	{domain.SurfaceConversations, "conversations", "id", "agents", "agent_id", 1},
	{domain.SurfaceConversations, "conversations", "id", "projects", "project_id", 9},
	{domain.SurfaceMessages, "messages", "id", "conversations", "conversation_id", 1},
	{domain.SurfaceUploads, "uploads", "id", "conversations", "conversation_id", 1},
	{domain.SurfaceUploads, "uploads", "id", "messages", "message_id", 1},
	{domain.SurfaceAutomations, "automations", "id", "agents", "agent_id", 4},
	{domain.SurfaceAutomations, "automations", "id", "conversations", "conversation_id", 4},
	{domain.SurfaceAutomationRuns, "automation_runs", "id", "automations", "automation_id", 4},
	{domain.SurfaceAutomationRuns, "automation_runs", "id", "conversations", "conversation_id", 4},
	{domain.SurfaceApprovalRules, "approval_rules", "id", "conversations", "conversation_id", 1},
	{domain.SurfaceApprovalRules, "approval_rules", "id", "agents", "agent_id", 1},
	{domain.SurfaceChannelLinks, "channel_links", "id", "conversations", "conversation_id", 1},
}

func validateReferences(ctx context.Context, db *sql.DB, tables map[string]bool, version int, effective []domain.SurfaceID, snapshot *snapshotState) error {
	selected := surfaceSet(effective)
	for _, check := range referenceChecks {
		if !selected[check.surface] || version < check.minVersion || !tables[check.childTable] || !tables[check.parentTable] {
			continue
		}
		query := `SELECT c."` + check.childID + `" FROM "` + check.childTable + `" c LEFT JOIN "` + check.parentTable + `" p ON p.id=c."` + check.parentID + `" WHERE c."` + check.parentID + `" <> '' AND p.id IS NULL ORDER BY c.rowid`
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "required-parent schema cannot be queried safely. No target data was changed.")
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return fail("SOURCE_SCHEMA_UNSUPPORTED", "required-parent rows cannot be decoded safely. No target data was changed.")
			}
			if snapshot.blockedItems[check.surface] == nil {
				snapshot.blockedItems[check.surface] = map[string]bool{}
			}
			if snapshot.blockedItems[check.surface][id] {
				continue
			}
			snapshot.blockedItems[check.surface][id] = true
			counts := snapshot.Counts[check.surface]
			if counts.Imported > 0 {
				counts.Imported--
			}
			counts.Blocked++
			snapshot.Counts[check.surface] = counts
			snapshot.addIssue(check.surface, "DEPENDENCY_MISSING", check.parentID, "required source parent cannot be resolved", &domain.SourceRef{Kind: sourceKind(check.surface), IDParts: []string{id}})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "required-parent rows cannot be read completely. No target data was changed.")
		}
		rows.Close()
	}
	return nil
}

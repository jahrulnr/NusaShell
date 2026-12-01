package nusamation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
)

// Uploads extracts upload rows with their files resolved and hashed under the
// same confinement rules the admission inventory applies: the path must stay
// inside the source root, symlinks are never followed, and a missing or
// unreadable file is an item issue rather than a fatal error.
func (Reader) Uploads(ctx context.Context, root string) ([]domain.UploadRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceUploads})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, conversation_id, message_id, name, mime, size, path, created_at FROM uploads ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.UploadRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, conversationID, messageID, name, mime, declaredPath string
		var size, createdAt int64
		if err := rows.Scan(&id, &conversationID, &messageID, &name, &mime, &size, &declaredPath, &createdAt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "upload", IDParts: []string{id}}
		sourcePath := declaredPath
		if !filepath.IsAbs(sourcePath) {
			sourcePath = filepath.Join(root, sourcePath)
		}
		lexical := filepath.Clean(sourcePath)
		lexicalRelative, relErr := filepath.Rel(root, lexical)
		if relErr != nil || !pathutil.IsWithin(root, lexical) {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "path",
				Message: "upload path leaves the declared source root", Retryable: false})
			continue
		}
		if err := rejectSymlinkComponents(root, lexicalRelative); err != nil {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "path",
				Message: "upload path crosses a symlink component", Retryable: false})
			continue
		}
		canonical, err := pathutil.Canonical(sourcePath)
		if err != nil || !pathutil.IsWithin(root, canonical) {
			issues = append(issues, domain.Issue{Code: "SOURCE_FILE_MISSING", Source: &ref, Field: "path",
				Message: "referenced upload file cannot be resolved inside the source root", Retryable: false})
			continue
		}
		relative, _ := filepath.Rel(root, canonical)
		info, err := os.Lstat(canonical)
		if errors.Is(err, os.ErrNotExist) {
			issues = append(issues, domain.Issue{Code: "SOURCE_FILE_MISSING", Source: &ref, Field: "path",
				Message: "referenced upload file is absent from the offline snapshot", Retryable: false})
			continue
		}
		if err != nil {
			return nil, nil, fail("SOURCE_PATH_INVALID", "upload file cannot be inspected. No target data was changed.")
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "path",
				Message: "upload is not a regular confined file", Retryable: false})
			continue
		}
		digest, err := hashFile(canonical)
		if err != nil {
			issues = append(issues, domain.Issue{Code: "SOURCE_FILE_MISSING", Source: &ref, Field: "path",
				Message: "referenced upload file cannot be read", Retryable: false})
			continue
		}
		if info.Size() != size {
			issues = append(issues, domain.Issue{Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "size",
				Message: "upload size does not match its declared source metadata", Retryable: false})
		}
		record := domain.UploadRecord{
			Source: ref, Name: name, MediaType: mime, Size: size,
			RelativePath: relative, SHA256: digest, CreatedAtMs: createdAt,
		}
		if conversationID != "" {
			convRef := domain.SourceRef{Kind: "conversation", IDParts: []string{conversationID}}
			record.Conversation = &convRef
		}
		if messageID != "" {
			msgRef := domain.SourceRef{Kind: "message", IDParts: []string{conversationID, messageID}}
			record.Message = &msgRef
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "upload rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

// WorkspaceFiles enumerates regular files under the source workspace root with
// the inventory's exclusions and symlink refusal, hashing each file so the
// target writer can verify the copy.
func (Reader) WorkspaceFiles(ctx context.Context, root string) ([]domain.WorkspaceRecord, []domain.Issue, error) {
	workspaceRoot := filepath.Join(root, "workspace")
	records := []domain.WorkspaceRecord{}
	issues := []domain.Issue{}
	info, err := os.Lstat(workspaceRoot)
	if errors.Is(err, os.ErrNotExist) {
		return records, issues, nil
	}
	if err != nil {
		return nil, nil, fail("SOURCE_PATH_ESCAPE", "workspace root cannot be inspected. No target data was changed.")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, fail("SOURCE_PATH_ESCAPE", "workspace root must be a real directory, not a symlink/junction. No target data was changed.")
	}
	err = filepath.WalkDir(workspaceRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fail("SOURCE_PATH_ESCAPE", "workspace tree cannot be inspected safely. No target data was changed.")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(workspaceRoot, path)
		if err != nil || relative == "." {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fail("SOURCE_PATH_ESCAPE", "workspace contains a symlink/junction; symlinks are not followed. No target data was changed.")
		}
		if entry.IsDir() {
			if !strings.ContainsRune(relative, filepath.Separator) && excludedWorkspaceDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return fail("SOURCE_PATH_ESCAPE", "workspace contains a non-regular object. No target data was changed.")
		}
		digest, err := hashFile(path)
		if err != nil {
			issues = append(issues, domain.Issue{Code: "SOURCE_FILE_MISSING", Source: &domain.SourceRef{Kind: "workspace", IDParts: []string{relative}},
				Field: "path", Message: "workspace file cannot be read", Retryable: false})
			return nil
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return fail("SOURCE_PATH_ESCAPE", "workspace file metadata cannot be inspected. No target data was changed.")
		}
		records = append(records, domain.WorkspaceRecord{
			Source:       domain.SourceRef{Kind: "workspace", IDParts: []string{relative}},
			RelativePath: relative, Size: fileInfo.Size(), SHA256: digest,
		})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return records, issues, nil
}

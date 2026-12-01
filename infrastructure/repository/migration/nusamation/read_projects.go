package nusamation

import (
	"context"
	"encoding/json"
	"path/filepath"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// Projects extracts importable project rows in source row order. Rows that
// can be read but not represented exactly are returned as item issues, never
// silently dropped.
func (Reader) Projects(ctx context.Context, root string) ([]domain.ProjectRecord, []domain.Issue, error) {
	db, schemaVersion, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceProjects})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	if schemaVersion < 9 {
		return []domain.ProjectRecord{}, []domain.Issue{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT id, name, root_paths, pinned, created_at, updated_at FROM projects ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "project rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.ProjectRecord{}
	issues := []domain.Issue{}
	for rows.Next() {
		var id, name, rootPathsJSON string
		var pinned int64
		var createdAt, updatedAt int64
		if err := rows.Scan(&id, &name, &rootPathsJSON, &pinned, &createdAt, &updatedAt); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "project rows cannot be decoded. No target data was changed.")
		}
		ref := domain.SourceRef{Kind: "project", IDParts: []string{id}}
		rootPaths, ok := parseProjectRootPaths(rootPathsJSON)
		if !ok {
			issues = append(issues, domain.Issue{
				Code: "UNSUPPORTED_FIELD", Source: &ref, Field: "root_paths",
				Message: "project root paths are not a JSON array of absolute paths", Retryable: false,
			})
			continue
		}
		records = append(records, domain.ProjectRecord{
			Source: ref,
			Name:   name, RootPaths: rootPaths, Pinned: pinned != 0,
			CreatedAtMs: createdAt, UpdatedAtMs: updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "project rows cannot be read completely. No target data was changed.")
	}
	return records, issues, nil
}

func parseProjectRootPaths(raw string) ([]string, bool) {
	var paths []string
	if err := json.Unmarshal([]byte(raw), &paths); err != nil || len(paths) == 0 {
		return nil, false
	}
	for _, path := range paths {
		if path == "" || !filepath.IsAbs(path) {
			return nil, false
		}
	}
	return paths, true
}

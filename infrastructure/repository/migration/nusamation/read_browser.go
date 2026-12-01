package nusamation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// BrowserHistory reads the visit rows verbatim in rowid order.
func (Reader) BrowserHistory(ctx context.Context, root string) ([]domain.BrowserHistoryRecord, []domain.Issue, error) {
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceBrowserHistory})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT profile, url, title, visits, visited_at FROM browser_history ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser history rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.BrowserHistoryRecord{}
	for rows.Next() {
		var rec domain.BrowserHistoryRecord
		if err := rows.Scan(&rec.Profile, &rec.URL, &rec.Title, &rec.Visits, &rec.VisitedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser history rows cannot be read. No target data was changed.")
		}
		rec.Source = domain.SourceRef{Kind: "browser_history", IDParts: []string{rec.Profile + "|" + rec.URL}}
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// BrowserLogins reads credential rows and opens each password with the
// source key. password_enc is Sealer output — base64 AES-256-GCM with a
// nonce prefix, never prefixed, never plaintext — so a value that does not
// open means the key is wrong or the row is corrupt, and secrets that
// cannot be migrated are a fatal refusal, never a partial.
func (Reader) BrowserLogins(ctx context.Context, root string) ([]domain.BrowserLoginRecord, []domain.Issue, error) {
	key, _, err := loadSourceKey(root)
	if err != nil {
		return nil, nil, err
	}
	db, _, err := openSource(ctx, root, []domain.SurfaceID{domain.SurfaceBrowserLogins})
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, profile, origin, username, password_enc, created_at, updated_at FROM browser_credentials ORDER BY rowid`)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser credential rows cannot be read. No target data was changed.")
	}
	defer rows.Close()
	records := []domain.BrowserLoginRecord{}
	for rows.Next() {
		var rec domain.BrowserLoginRecord
		var id, encrypted string
		if err := rows.Scan(&id, &rec.Profile, &rec.Origin, &rec.Username, &encrypted, &rec.CreatedAtMs, &rec.UpdatedAtMs); err != nil {
			return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser credential rows cannot be read. No target data was changed.")
		}
		plaintext, ok := openGCM(encrypted, key)
		if !ok {
			return nil, nil, fail("SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be opened with the supplied key. No target data was changed.")
		}
		rec.Source = domain.SourceRef{Kind: "browser_credential", IDParts: []string{id}}
		rec.Password = domain.NewSecretPayload(plaintext)
		clearBytes(plaintext)
		records = append(records, rec)
	}
	return records, nil, rows.Err()
}

// BrowserRecordings walks <source>/browser-recordings/<id>/: every recording
// with a parseable meta.json becomes a record carrying the decoded fields
// the writer rewrites plus the manifest of every file the copy carries.
// Contents stay on disk — the writer streams them. A corrupt meta is an
// item issue; a symlink or non-regular file is a fatal escape, exactly the
// inventory's rule for the same tree.
//
// Note: the target sweeps recordings past its retention at startup. An old
// imported recording keeps its exact timestamps and may be swept by that
// normal target rule — retention is the target's policy, not the migration's.
func (Reader) BrowserRecordings(ctx context.Context, root string) ([]domain.BrowserRecordingRecord, []domain.Issue, error) {
	base := filepath.Join(root, "browser-recordings")
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return []domain.BrowserRecordingRecord{}, nil, nil
		}
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "browser recordings cannot be read. No target data was changed.")
	}
	records := []domain.BrowserRecordingRecord{}
	issues := []domain.Issue{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		dir := filepath.Join(base, id)
		source := domain.SourceRef{Kind: "browser_recording", IDParts: []string{id}}
		metaRaw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			issues = append(issues, domain.Issue{Code: "SOURCE_FILE_MISSING", Source: &source, Field: "meta.json",
				Message: "recording has no readable meta.json"})
			continue
		}
		var meta struct {
			SessionID      string `json:"sessionId"`
			ConversationID string `json:"conversationId"`
			Profile        string `json:"profile"`
			Status         string `json:"status"`
			Env            string `json:"env"`
		}
		if err := json.Unmarshal(metaRaw, &meta); err != nil {
			issues = append(issues, domain.Issue{Code: "SOURCE_SCHEMA_UNSUPPORTED", Source: &source, Field: "meta.json",
				Message: "recording meta.json is corrupt"})
			continue
		}
		manifest, err := recordingManifest(dir)
		if err != nil {
			return nil, nil, err
		}
		rec := domain.BrowserRecordingRecord{
			Source: source, SourceDir: dir, SessionID: meta.SessionID,
			Profile: meta.Profile, Status: meta.Status, Env: meta.Env, Manifest: manifest,
		}
		if meta.ConversationID != "" {
			conv := domain.SourceRef{Kind: "conversation", IDParts: []string{meta.ConversationID}}
			rec.Conversation = &conv
		}
		records = append(records, rec)
	}
	return records, issues, nil
}

// recordingManifest lists meta.json, events.jsonl, network.jsonl,
// summary.txt, and every file under artifacts/ with size and content hash.
// Any symlink or non-regular file is a fatal path escape.
func recordingManifest(dir string) ([]domain.AssetRef, error) {
	manifest := []domain.AssetRef{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.Mode().IsRegular() && !info.IsDir()) {
			return fail("SOURCE_PATH_ESCAPE", "browser recording contains a symlink or non-regular file. No target data was changed.")
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return fail("SOURCE_PATH_ESCAPE", "browser recording path leaves its directory. No target data was changed.")
		}
		file, err := os.Open(path)
		if err != nil {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "browser recording file cannot be read. No target data was changed.")
		}
		hash := sha256.New()
		size, copyErr := io.Copy(hash, file)
		file.Close()
		if copyErr != nil {
			return fail("SOURCE_SCHEMA_UNSUPPORTED", "browser recording file cannot be read. No target data was changed.")
		}
		manifest = append(manifest, domain.AssetRef{
			RelativePath: filepath.ToSlash(rel), Size: size, SHA256: hex.EncodeToString(hash.Sum(nil)),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(manifest, func(i, j int) bool { return manifest[i].RelativePath < manifest[j].RelativePath })
	return manifest, nil
}
